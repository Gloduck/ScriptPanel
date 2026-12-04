package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// LoadSource 在初始化时选择文件系统。两种来源共用 YAML 解析和 ID 校验。
func LoadSource(ctx context.Context, source string) ([]Rule, error) {
	return LoadSourceWithToken(ctx, source, "")
}

// LoadSourceWithToken 仅把凭据用于当前 GitHub 加载。普通文件访问不读取认证环境变量。
func LoadSourceWithToken(ctx context.Context, source, token string) ([]Rule, error) {
	return (GitHubAccess{Token: token}).LoadSource(ctx, source)
}

type GitHubAccess struct {
	Token        string
	Proxy        string
	ProxyPrivate bool
}

func GitHubProxyHosts() []string {
	return []string{"gh-proxy.org", "v4.gh-proxy.org", "v6.gh-proxy.org", "cdn.gh-proxy.org"}
}

// NormalizeGitHubProxy 接受节点域名或 HTTPS 根地址，配置统一保存域名。
func NormalizeGitHubProxy(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "", nil
	}
	host := strings.TrimSuffix(strings.TrimPrefix(value, "https://"), "/")
	if !slices.Contains(GitHubProxyHosts(), host) {
		return "", errors.New("githubProxy 需要填写支持的 GitHub 代理节点，或留空以直连")
	}
	return host, nil
}

func (access GitHubAccess) LoadSource(ctx context.Context, source string) ([]Rule, error) {
	source, err := resolveSource(source)
	if err != nil {
		return nil, &diagnosticError{cause: err, key: "sources.github.invalid"}
	}
	if !strings.Contains(source, "://") {
		return loadRules(ctx, LocalFileSystem{ctx: ctx}, source)
	}
	if _, err := parseRepoURL(source); err != nil {
		return nil, &diagnosticError{cause: err, key: "sources.github.invalid"}
	}
	proxy, err := NormalizeGitHubProxy(access.Proxy)
	if err != nil {
		return nil, err
	}
	token := gitHubToken(access.Token)
	github := &githubFS{ctx: ctx, token: token, proxy: proxy, client: &http.Client{Timeout: 30 * time.Second}}
	// 有令牌但未授权私有代理时，先直连确认仓库是否公开。
	if token != "" && !access.ProxyPrivate {
		github.publicProxy, github.proxy = proxy, ""
	}
	rules, err := loadRules(ctx, github, source)
	if err == nil {
		return rules, nil
	}
	// 错误可能带有匿名请求的响应正文、YAML 内容或远程文件名。
	diagnostic := &diagnosticError{key: "sources.github.loadFailed"}
	var status *githubStatus
	switch {
	case errors.As(err, &status):
		diagnostic.key, diagnostic.args = "sources.github.httpStatus", []any{status.code}
	case errors.Is(err, context.DeadlineExceeded):
		diagnostic.key = "sources.github.timeout"
	case errors.Is(err, context.Canceled):
		diagnostic.key = "sources.github.cancelled"
	}
	if token != "" && strings.Contains(err.Error(), token) {
		message := strings.ReplaceAll(err.Error(), token, "[已隐藏]")
		if IsGitHubAuthError(err) {
			err = fmt.Errorf("%w：%s", errGitHubAuth, message)
		} else {
			err = errors.New(message)
		}
	}
	diagnostic.cause = err
	return nil, diagnostic
}

func gitHubToken(explicit string) string {
	if token := strings.TrimSpace(explicit); token != "" {
		return token
	}
	if token := strings.TrimSpace(os.Getenv("GH_TOKEN")); token != "" {
		return token
	}
	return strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
}

type repositorySource struct {
	owner, repo, kind, ref, subpath, rawURL string
	// GitHub 页面中的分支名和路径共用斜杠，必须用仓库中的实际引用消歧。
	refAndPath []string
}

func parseRepoURL(source string) (repositorySource, error) {
	var r repositorySource
	u, err := url.Parse(source)
	if err != nil {
		return r, errors.New("GitHub 链接格式无效")
	}
	raw := strings.EqualFold(u.Host, "raw.githubusercontent.com")
	if u.Scheme != "https" || u.User != nil || (!raw && !strings.EqualFold(u.Host, "github.com")) {
		return r, fmt.Errorf("规则来源需要本地路径或 GitHub HTTPS 链接")
	}
	escaped := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	parts := make([]string, len(escaped))
	for i, s := range escaped {
		parts[i], err = url.PathUnescape(s)
		if err != nil {
			return r, err
		}
		if i < 2 && strings.Contains(parts[i], "/") {
			return r, fmt.Errorf("GitHub 仓库名称无效")
		}
	}
	if len(parts) == 1 && !raw {
		r.repo = strings.TrimSuffix(parts[0], ".git")
	} else if len(parts) >= 2 {
		r.owner, r.repo = parts[0], strings.TrimSuffix(parts[1], ".git")
		if !validRepoComponent(r.owner) {
			return r, errors.New("GitHub 用户或组织名称无效")
		}
	}
	if !validRepoComponent(r.repo) {
		return r, errors.New("GitHub 仓库名称无效")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return r, err
	}
	if hasTokenParameter(query) {
		return r, errors.New("GitHub 链接不能携带访问凭据，请通过 Token 设置或环境变量传入")
	}
	if !raw && len(parts) <= 2 {
		r.ref, r.subpath = query.Get("ref"), strings.Trim(query.Get("path"), "/")
		if query.Get("type") == "blob" {
			if r.subpath == "" {
				return r, errors.New("GitHub 文件链接缺少文件路径")
			}
			r.kind = "blob"
		}
	} else {
		if raw {
			r.kind = "blob"
			r.refAndPath = parts[2:]
		} else {
			r.kind = parts[2]
			if r.kind != "tree" && r.kind != "blob" {
				return r, fmt.Errorf("需要 GitHub 仓库、tree 目录或 blob 文件链接")
			}
			r.refAndPath = parts[3:]
		}
		if len(r.refAndPath) == 0 {
			return r, fmt.Errorf("GitHub 链接缺少分支、标签或提交")
		}
		if query.Has("path") || query.Has("ref") {
			return r, fmt.Errorf("ref、path 查询参数只用于仓库根链接")
		}
	}
	if r.subpath != "" && (!fs.ValidPath(r.subpath) || r.subpath == ".") {
		return r, fmt.Errorf("仓库相对路径无效")
	}
	// 原始地址使用用户给定的 ref/路径边界，包括 refs/heads 和编码的斜杠。
	for _, part := range r.refAndPath {
		if part == "." || !fs.ValidPath(part) {
			return r, fmt.Errorf("GitHub 链接路径无效")
		}
	}
	if r.kind == "blob" && len(r.refAndPath) != 0 {
		segments := strings.Split(strings.Join(r.refAndPath, "/"), "/")
		if len(segments) >= 2 && segments[0] == "refs" && (segments[1] == "heads" || segments[1] == "tags") {
			segments = segments[2:]
		}
		if len(segments) < 2 {
			return r, fmt.Errorf("GitHub 文件链接缺少分支或文件路径")
		}
		start := 3
		if raw {
			start = 2
		}
		r.rawURL = "https://raw.githubusercontent.com/" + url.PathEscape(r.owner) + "/" + url.PathEscape(r.repo) + "/" + strings.Join(escaped[start:], "/")
	}

	return r, nil
}

func hasTokenParameter(query url.Values) bool {
	for key := range query {
		switch strings.ToLower(key) {
		case "token", "access_token", "github_token", "gh_token", "authorization":
			return true
		}
	}
	return false
}

func containsCredential(u *url.URL, token string) bool {
	if u.User != nil || hasTokenParameter(u.Query()) {
		return true
	}
	if token == "" {
		return false
	}
	decoded, _ := url.QueryUnescape(u.RawQuery)
	return strings.Contains(u.Path, token) || strings.Contains(decoded, token)
}
func validRepoComponent(s string) bool {
	return s != "" && s != "." && fs.ValidPath(s) && !strings.ContainsAny(s, "/\\")
}

type githubFS struct {
	ctx         context.Context
	token       string
	proxy       string
	publicProxy string
	client      *http.Client
	base        string
	blobs       map[string]string
	rawURL      string
	repoURL     string
	ref         string
	readable    bool
}

// 将枚举出的单个文件重新交给同一加载器。查询参数区分含斜杠的引用与文件路径。
func (g *githubFS) fileSource(name string) string {
	if g.rawURL != "" {
		return g.rawURL
	}
	query := url.Values{"type": {"blob"}, "path": {name}}
	if g.ref != "" {
		query.Set("ref", g.ref)
	}
	return g.repoURL + "?" + query.Encode()
}

var errGitHubAuth = errors.New("需要 GitHub 授权")

// IsGitHubAuthError 也识别匿名访问私有仓库时 GitHub 可能返回的 404。
func IsGitHubAuthError(err error) bool { return errors.Is(err, errGitHubAuth) }

type githubStatus struct {
	code    int
	message string
	auth    bool
}

func (e *githubStatus) Error() string { return fmt.Sprintf("GitHub HTTP %d: %s", e.code, e.message) }
func (e *githubStatus) Unwrap() error {
	if e.auth {
		return errGitHubAuth
	}
	return nil
}
func (g *githubFS) get(endpoint, accept string) (*http.Response, error) {
	upstream, err := url.Parse(endpoint)
	if err != nil || upstream.Scheme != "https" || upstream.User != nil || hasTokenParameter(upstream.Query()) ||
		(upstream.Host != "api.github.com" && upstream.Host != "raw.githubusercontent.com") {
		return nil, errors.New("GitHub 请求来源无效")
	}
	if g.proxy != "" {
		endpoint = "https://" + g.proxy + "/" + endpoint
	}
	req, err := http.NewRequestWithContext(g.ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("GitHub 请求地址无效")
	}
	req.Header.Set("Accept", accept)
	if g.token != "" && upstream.Host == "api.github.com" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	// net/http 默认可能将认证头转发给同域的子域名。仅跟随同一 HTTPS 来源的跳转。
	client := *g.client
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || next.URL.Scheme != "https" || containsCredential(next.URL, g.token) || !strings.EqualFold(next.URL.Host, req.URL.Host) {
			return http.ErrUseLastResponse
		}
		// 同一代理节点还服务于其他上游，跳转必须保留原始 GitHub 来源。
		if g.proxy != "" && !strings.HasPrefix(next.URL.EscapedPath(), "/https://"+upstream.Host+"/") {
			return http.ErrUseLastResponse
		}
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		if g.ctx.Err() != nil {
			return nil, g.ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("GitHub 请求超时: %w", context.DeadlineExceeded)
		}
		return nil, errors.New("无法连接 GitHub，请检查网络、代理或 TLS 设置")
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		var details struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&details)
		rateLimited := res.StatusCode == 429 || res.StatusCode == 403 && (res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != "" || strings.Contains(strings.ToLower(details.Message), "rate limit"))
		if g.token != "" || details.Message == "" {
			details.Message = http.StatusText(res.StatusCode)
		}
		switch res.StatusCode {
		case http.StatusUnauthorized:
			details.Message = "认证失败，请检查 GitHub Token 是否正确、是否已过期"
		case http.StatusForbidden:
			details.Message = "访问被拒绝，请检查 GitHub Token 对该仓库的 Contents 读取权限"
			if upstream.Host == "api.github.com" && upstream.Path == "/user" {
				details.Message = "无法读取当前用户，请检查 GitHub Token 的类型和授权"
			}
		case http.StatusNotFound:
			details.Message = "仓库、引用或路径不存在，或当前没有访问权限"
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			details.Message = "GitHub 重定向被拒绝"
		}
		if upstream.Host == "api.github.com" && rateLimited {
			details.Message = "GitHub API 请求已限流。"
			if g.token == "" {
				details.Message += "可使用 blob 或 raw 单文件链接。"
			}
			if reset, e := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); e == nil {
				details.Message += " 配额重置时间 " + time.Unix(reset, 0).UTC().Format(time.RFC3339)
			}
		}
		auth := res.StatusCode == 401 || res.StatusCode == 403 && !rateLimited ||
			res.StatusCode == 404 && g.token == "" && !g.readable
		return nil, &githubStatus{code: res.StatusCode, message: details.Message, auth: auth}
	}
	return res, nil
}
func (g *githubFS) getJSON(endpoint string, result any) (http.Header, error) {
	res, err := g.get(endpoint, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return res.Header, json.NewDecoder(res.Body).Decode(result)
}

// 只请求某个 ref 的最新一条提交。没有 ref 时 GitHub 使用仓库默认分支。
// 文件枚举与下载随后均使用不可变的 Git 对象 SHA，以免混合两个提交。
func (g *githubFS) root(ref string) (string, error) {
	q := url.Values{"per_page": {"1"}}
	if ref != "" {
		q.Set("sha", ref)
	}
	var commits []struct {
		Commit struct{ Tree struct{ SHA string } }
	}
	_, err := g.getJSON(g.base+"/commits?"+q.Encode(), &commits)
	if err != nil {
		return "", err
	}
	if len(commits) == 0 && ref != "" {
		return "", &githubStatus{code: 404, message: "该引用没有提交"}
	}
	if len(commits) == 0 || commits[0].Commit.Tree.SHA == "" {
		return "", errors.New("仓库没有可读取的提交")
	}
	g.ref, g.readable = ref, true
	return commits[0].Commit.Tree.SHA, nil
}
func (g *githubFS) resolve(r repositorySource) (tree, subpath string, err error) {
	if len(r.refAndPath) == 0 {
		tree, err = g.root(r.ref)
		return tree, r.subpath, err
	}
	parts := r.refAndPath
	prefix := ""
	if len(parts) > 2 && parts[0] == "refs" && (parts[1] == "heads" || parts[1] == "tags") {
		prefix = "refs/" + parts[1] + "/"
		parts = parts[2:]
	}
	end := len(parts)
	if r.kind == "blob" {
		end--
	}
	var last error
	for i := 1; i <= end; i++ {
		ref := prefix + strings.Join(parts[:i], "/")
		tree, err := g.root(ref)
		if err == nil {
			return tree, strings.Join(parts[i:], "/"), nil
		}
		var status *githubStatus
		if !errors.As(err, &status) || (status.code != 404 && status.code != 422) {
			return "", "", err
		}
		last = err
	}
	if last != nil {
		return "", "", fmt.Errorf("找不到链接中的引用: %w", last)
	}
	return "", "", fmt.Errorf("GitHub 文件链接缺少路径")
}

type gitEntry struct{ Path, Mode, Type, SHA string }

func (e gitEntry) regular() bool {
	return e.Type == "blob" && (e.Mode == "100644" || e.Mode == "100755")
}
func (g *githubFS) tree(sha string, recursive bool) ([]gitEntry, bool, error) {
	endpoint := g.base + "/git/trees/" + url.PathEscape(sha)
	if recursive {
		endpoint += "?recursive=1"
	}
	var all []gitEntry
	truncated := false
	visited := map[string]bool{}
	for endpoint != "" {
		if visited[endpoint] {
			return nil, false, fmt.Errorf("GitHub 分页链接循环")
		}
		visited[endpoint] = true
		var page struct {
			Tree      []gitEntry
			Truncated bool
		}
		h, err := g.getJSON(endpoint, &page)
		if err != nil {
			return nil, false, err
		}
		if page.Tree == nil {
			return nil, false, fmt.Errorf("GitHub 未返回 Git tree 条目")
		}
		all = append(all, page.Tree...)
		truncated = truncated || page.Truncated
		endpoint, err = nextTreePage(endpoint, h)
		if err != nil {
			return nil, false, err
		}
		if endpoint != "" && g.token != "" {
			next, _ := url.Parse(endpoint)
			// 仓库路径由本地构造且分页不允许更改；其余参数来自响应，不应回传凭据。
			decoded, _ := url.QueryUnescape(next.RawQuery)
			if strings.Contains(decoded, g.token) {
				return nil, false, errors.New("GitHub 分页链接不能携带认证凭据")
			}
		}
	}
	return all, truncated, nil
}
func nextTreePage(current string, h http.Header) (string, error) {
	base, err := url.Parse(current)
	if err != nil {
		return "", err
	}
	for _, line := range h.Values("Link") {
		for _, part := range strings.Split(line, ",") {
			target, params, ok := strings.Cut(strings.TrimSpace(part), ">")
			if !ok || !strings.HasPrefix(target, "<") {
				continue
			}
			for _, attribute := range strings.Split(params, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(attribute), "=")
				if !ok || !strings.EqualFold(k, "rel") || !slices.Contains(strings.Fields(strings.Trim(v, "\"")), "next") {
					continue
				}
				next, err := base.Parse(target[1:])
				if err != nil {
					return "", err
				}
				if next.Scheme != base.Scheme || next.Host != base.Host || next.User != nil || next.Path != base.Path {
					return "", fmt.Errorf("GitHub 分页指向其他资源")
				}
				return next.String(), nil
			}
		}
	}
	return "", nil
}
func (g *githubFS) children(sha string) ([]gitEntry, error) {
	items, truncated, err := g.tree(sha, false)
	if err == nil && truncated {
		err = fmt.Errorf("GitHub 未完整返回单层目录 %s", sha)
	}
	return items, err
}
func (g *githubFS) collect(sha, prefix string) error {
	entries, truncated, err := g.tree(sha, true)
	if err != nil {
		return err
	}
	if truncated {
		// GitHub 截断递归响应时丢弃不完整列表，由完整的各层目录重新枚举。
		entries, err = g.children(sha)
		if err != nil {
			return err
		}
	}
	for _, e := range entries {
		name := path.Join(prefix, e.Path)
		if truncated && e.Type == "tree" {
			if err := g.collect(e.SHA, name); err != nil {
				return err
			}
		} else if e.regular() {
			ext := strings.ToLower(path.Ext(name))
			if ext == ".yaml" || ext == ".yml" {
				g.blobs[name] = e.SHA
			}
		}
	}
	return nil
}
func (g *githubFS) RuleFiles(source string) ([]string, error) {
	r, err := parseRepoURL(source)
	if err != nil {
		return nil, err
	}
	if r.owner == "" {
		if g.token == "" {
			return nil, fmt.Errorf("%w：仅填写仓库名时需要 GitHub Token 获取用户名，也可填写 owner/repo", errGitHubAuth)
		}
		var user struct{ Login string }
		if _, err := g.getJSON("https://api.github.com/user", &user); err != nil {
			return nil, fmt.Errorf("无法获取当前 GitHub 用户: %w", err)
		}
		if !validRepoComponent(user.Login) {
			return nil, errors.New("GitHub 未返回有效用户名")
		}
		r.owner = user.Login
	}
	g.rawURL, g.ref, g.readable = "", "", false
	repoPath := url.PathEscape(r.owner) + "/" + url.PathEscape(r.repo)
	g.repoURL = "https://github.com/" + repoPath
	g.base = "https://api.github.com/repos/" + repoPath
	if g.publicProxy != "" {
		var repo struct {
			Private    *bool
			Visibility string
		}
		_, err := g.getJSON(g.base, &repo)
		// 仅明确公开的仓库可交给匿名代理。组织内部仓库及无法确认时继续直连。
		if err == nil && (repo.Private == nil || !*repo.Private) &&
			(repo.Visibility == "public" || repo.Visibility == "" && repo.Private != nil) {
			g.proxy, g.token = g.publicProxy, ""
		}
	}
	if g.token == "" {
		g.rawURL = r.rawURL
	}
	if g.rawURL != "" {
		return []string{g.rawURL}, nil
	}
	sha, subpath, err := g.resolve(r)
	if err != nil {
		return nil, err
	}
	target := gitEntry{Type: "tree", SHA: sha}
	if subpath != "" {
		for _, part := range strings.Split(subpath, "/") {
			if target.Type != "tree" {
				return nil, fmt.Errorf("GitHub 路径不是目录 %s", subpath)
			}
			children, err := g.children(target.SHA)
			if err != nil {
				return nil, err
			}
			i := slices.IndexFunc(children, func(e gitEntry) bool { return e.Path == part })
			if i < 0 {
				return nil, fmt.Errorf("GitHub 路径不存在 %s", subpath)
			}
			target = children[i]
		}
	}
	g.blobs = map[string]string{}
	switch {
	case target.Type == "tree" && r.kind != "blob":
		if err := g.collect(target.SHA, subpath); err != nil {
			return nil, err
		}
	case target.regular() && r.kind != "tree":
		g.blobs[subpath] = target.SHA
	default:
		return nil, fmt.Errorf("GitHub 链接类型与目标不匹配 %s", subpath)
	}
	files := make([]string, 0, len(g.blobs))
	for name := range g.blobs {
		files = append(files, name)
	}
	slices.Sort(files)
	return files, nil
}
func (g *githubFS) ReadFile(name string) ([]byte, error) {
	endpoint, accept := g.rawURL, "*/*"
	if endpoint == "" {
		sha, ok := g.blobs[name]
		if !ok {
			return nil, fmt.Errorf("未列出的 GitHub 文件 %s", name)
		}
		endpoint = g.base + "/git/blobs/" + url.PathEscape(sha)
		if g.proxy != "" {
			// 部分代理会忽略 raw Accept，显式读取 Git Blob 的 JSON 表示。
			var blob struct{ Encoding, Content string }
			if _, err := g.getJSON(endpoint, &blob); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			if blob.Encoding != "base64" {
				return nil, errors.New("GitHub 文件编码无效")
			}
			return base64.StdEncoding.DecodeString(blob.Content)
		}
		accept = "application/vnd.github.raw+json"
	} else if name != endpoint {
		return nil, fmt.Errorf("未列出的 GitHub 文件 %s", name)
	}
	res, err := g.get(endpoint, accept)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	defer res.Body.Close()
	return io.ReadAll(res.Body)
}
