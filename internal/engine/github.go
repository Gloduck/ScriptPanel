package engine

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scriptpanel/internal/i18n"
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
		return "", errors.New("githubProxy must be a supported GitHub proxy host or empty for direct access")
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
	// HTTP 错误带有安全的请求摘要，其余加载错误可能带有 YAML 内容或远程文件名。
	diagnostic := &diagnosticError{key: "sources.github.loadFailed"}
	var requestError *githubRequestError
	switch {
	case errors.As(err, &requestError):
		// 只向调用者交付安全的请求错误及原栈，避免外层包装的路径进入 Error()。
		var traced *tracedError
		if errors.As(err, &traced) {
			return nil, &tracedError{error: requestError, pcs: traced.pcs}
		}
		return nil, requestError
	case IsGitHubAuthError(err):
		diagnostic.key = "sources.github.ownerRequired"
	case errors.Is(err, context.DeadlineExceeded):
		diagnostic.key = "sources.github.timeout"
	case errors.Is(err, context.Canceled):
		diagnostic.key = "sources.github.cancelled"
	}
	if token != "" && strings.Contains(err.Error(), token) {
		message := strings.ReplaceAll(err.Error(), token, "[redacted]")
		if IsGitHubAuthError(err) {
			err = fmt.Errorf("%w: %s", errGitHubAuth, message)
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
		return r, errors.New("invalid GitHub URL")
	}
	raw := strings.EqualFold(u.Host, "raw.githubusercontent.com")
	if u.Scheme != "https" || u.User != nil || (!raw && !strings.EqualFold(u.Host, "github.com")) {
		return r, fmt.Errorf("rule source must be a local path or a GitHub HTTPS URL")
	}
	escaped := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	parts := make([]string, len(escaped))
	for i, s := range escaped {
		parts[i], err = url.PathUnescape(s)
		if err != nil {
			return r, err
		}
		if i < 2 && strings.Contains(parts[i], "/") {
			return r, fmt.Errorf("invalid GitHub repository name")
		}
	}
	if len(parts) == 1 && !raw {
		r.repo = strings.TrimSuffix(parts[0], ".git")
	} else if len(parts) >= 2 {
		r.owner, r.repo = parts[0], strings.TrimSuffix(parts[1], ".git")
		if !validRepoComponent(r.owner) {
			return r, errors.New("invalid GitHub user or organization name")
		}
	}
	if !validRepoComponent(r.repo) {
		return r, errors.New("invalid GitHub repository name")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return r, err
	}
	if hasTokenParameter(query) {
		return r, errors.New("GitHub URLs cannot contain credentials; use the token setting or environment variable")
	}
	if !raw && len(parts) <= 2 {
		r.ref, r.subpath = query.Get("ref"), strings.Trim(query.Get("path"), "/")
		if query.Get("type") == "blob" {
			if r.subpath == "" {
				return r, errors.New("GitHub file URL is missing its path")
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
				return r, fmt.Errorf("expected a GitHub repository, tree or blob URL")
			}
			r.refAndPath = parts[3:]
		}
		if len(r.refAndPath) == 0 {
			return r, fmt.Errorf("GitHub URL is missing a branch, tag or commit")
		}
		if query.Has("path") || query.Has("ref") {
			return r, fmt.Errorf("ref and path query parameters require a repository root URL")
		}
	}
	if r.subpath != "" && (!fs.ValidPath(r.subpath) || r.subpath == ".") {
		return r, fmt.Errorf("invalid repository-relative path")
	}
	// 原始地址使用用户给定的 ref/路径边界，包括 refs/heads 和编码的斜杠。
	for _, part := range r.refAndPath {
		if part == "." || !fs.ValidPath(part) {
			return r, fmt.Errorf("invalid GitHub URL path")
		}
	}
	if r.kind == "blob" && len(r.refAndPath) != 0 {
		segments := strings.Split(strings.Join(r.refAndPath, "/"), "/")
		if len(segments) >= 2 && segments[0] == "refs" && (segments[1] == "heads" || segments[1] == "tags") {
			segments = segments[2:]
		}
		if len(segments) < 2 {
			return r, fmt.Errorf("GitHub file URL is missing its ref or file path")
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

var errGitHubAuth = errors.New("GitHub authentication required")

// IsGitHubAuthError 也识别匿名访问私有仓库时 GitHub 可能返回的 404。
func IsGitHubAuthError(err error) bool { return errors.Is(err, errGitHubAuth) }

// 只记录固定的 API 路径模板，仓库、引用、文件名和查询参数可能包含私密信息。
const (
	githubUserTarget    = "api.github.com/user"
	githubRepoTarget    = "api.github.com/repos/{owner}/{repo}"
	githubCommitsTarget = githubRepoTarget + "/commits"
	githubTreeTarget    = githubRepoTarget + "/git/trees/{sha}"
	githubBlobTarget    = githubRepoTarget + "/git/blobs/{sha}"
	githubRawTarget     = "raw.githubusercontent.com/{owner}/{repo}/{ref}/{path}"
)

type githubRequestError struct {
	target, proxy, reason string
	code                  int
	cause                 error
	reset, retryAt        time.Time
	rawHint               bool
}

func (e *githubRequestError) Error() string { return e.LocalizedText("en") }
func (e *githubRequestError) Unwrap() error { return e.cause }
func (e *githubRequestError) LocalizedText(locale string) string {
	route := i18n.Text(locale, "sources.github.direct")
	if e.proxy != "" {
		route = fmt.Sprintf(i18n.Text(locale, "sources.github.viaProxy"), e.proxy)
	}
	result := fmt.Sprintf("GET %s (%s)", e.target, route)
	if e.code != 0 {
		result += fmt.Sprintf(" — HTTP %d", e.code)
	}
	if e.reason != "" {
		result += " — " + i18n.Text(locale, e.reason)
	} else if reason := http.StatusText(e.code); reason != "" {
		result += " " + reason
	}
	if !e.reset.IsZero() {
		result += " " + fmt.Sprintf(i18n.Text(locale, "sources.github.quotaReset"), e.reset.UTC().Format(time.RFC3339))
	}
	if !e.retryAt.IsZero() {
		result += " " + fmt.Sprintf(i18n.Text(locale, "sources.github.retryAt"), e.retryAt.UTC().Format(time.RFC3339))
	}
	if e.rawHint {
		result += " " + i18n.Text(locale, "sources.github.rawHint")
	}
	return result
}

func (g *githubFS) responseError(target, reason string, err error) *githubRequestError {
	failure := &githubRequestError{target: target, proxy: g.proxy, reason: reason}
	var networkError net.Error
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(err, context.Canceled):
		failure.reason, failure.cause = "sources.github.cancelled", context.Canceled
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) && networkError.Timeout():
		failure.reason, failure.cause = "sources.github.timeout", context.DeadlineExceeded
	case errors.As(err, &dns):
		failure.reason = "sources.github.dns"
	case errors.As(err, &cert):
		failure.reason = "sources.github.tls"
	// Windows 套接字返回 WSAECONNREFUSED，与 syscall.ECONNREFUSED 的值不同。
	case errors.Is(err, syscall.ECONNREFUSED) || runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061)):
		failure.reason = "sources.github.connectionRefused"
	}
	return failure
}

func (g *githubFS) httpError(res *http.Response, target string) *githubRequestError {
	failure := &githubRequestError{code: res.StatusCode, target: target, proxy: g.proxy}
	switch res.StatusCode {
	case http.StatusUnauthorized:
		failure.reason, failure.cause = "sources.github.unauthorized", errGitHubAuth
	case http.StatusForbidden, http.StatusTooManyRequests:
		// 响应正文只用于识别限流，错误和日志均使用内置文案。
		var details struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&details)
		retry := res.Header.Get("Retry-After")
		if res.StatusCode == http.StatusTooManyRequests || res.Header.Get("X-RateLimit-Remaining") == "0" || retry != "" || strings.Contains(strings.ToLower(details.Message), "rate limit") {
			failure.reason = "sources.github.rateLimited"
			failure.rawHint = g.token == "" && target != githubRawTarget
			if reset, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset > 0 {
				failure.reset = time.Unix(reset, 0)
			}
			if seconds, err := strconv.ParseUint(retry, 10, 32); err == nil {
				failure.retryAt = time.Now().Add(time.Duration(seconds) * time.Second)
			} else if date, err := http.ParseTime(retry); err == nil {
				failure.retryAt = date
			}
		} else {
			failure.reason, failure.cause = "sources.github.forbidden", errGitHubAuth
			if target == githubUserTarget {
				failure.reason = "sources.github.userForbidden"
			}
		}
	case http.StatusNotFound:
		failure.reason = "sources.github.notFound"
		if g.token == "" && !g.readable {
			failure.cause = errGitHubAuth
		}
	default:
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			failure.reason = "sources.github.redirect"
		}
	}
	return failure
}

func (g *githubFS) get(endpoint, accept, target string) (response *http.Response, err error) {
	defer func() { err = TraceError(err) }()
	upstream, err := url.Parse(endpoint)
	if err != nil || upstream.Scheme != "https" || upstream.User != nil || hasTokenParameter(upstream.Query()) ||
		(upstream.Host != "api.github.com" && upstream.Host != "raw.githubusercontent.com") {
		return nil, errors.New("invalid GitHub request origin")
	}
	if g.proxy != "" {
		endpoint = "https://" + g.proxy + "/" + endpoint
	}
	req, err := http.NewRequestWithContext(g.ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid GitHub request URL")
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
			err = g.ctx.Err()
		}
		return nil, g.responseError(target, "sources.github.network", err)
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, g.httpError(res, target)
	}
	return res, nil
}
func (g *githubFS) getJSON(endpoint, target string, result any) (http.Header, error) {
	res, err := g.get(endpoint, "application/vnd.github+json", target)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(result); err != nil {
		return nil, TraceError(g.responseError(target, "sources.github.invalidResponse", err))
	}
	return res.Header, nil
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
	_, err := g.getJSON(g.base+"/commits?"+q.Encode(), githubCommitsTarget, &commits)
	if err != nil {
		return "", err
	}
	if len(commits) == 0 && ref != "" {
		return "", &githubRequestError{target: githubCommitsTarget, proxy: g.proxy, reason: "sources.github.emptyRef"}
	}
	if len(commits) == 0 || commits[0].Commit.Tree.SHA == "" {
		return "", errors.New("repository has no readable commits")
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
		var status *githubRequestError
		if !errors.As(err, &status) || (status.code != 404 && status.code != 422 && status.reason != "sources.github.emptyRef") {
			return "", "", err
		}
		last = err
	}
	if last != nil {
		return "", "", fmt.Errorf("could not resolve the ref in the URL: %w", last)
	}
	return "", "", fmt.Errorf("GitHub file URL is missing its path")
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
			return nil, false, fmt.Errorf("GitHub pagination loop detected")
		}
		visited[endpoint] = true
		var page struct {
			Tree      []gitEntry
			Truncated bool
		}
		h, err := g.getJSON(endpoint, githubTreeTarget, &page)
		if err != nil {
			return nil, false, err
		}
		if page.Tree == nil {
			return nil, false, fmt.Errorf("GitHub response is missing Git tree entries")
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
				return nil, false, errors.New("GitHub pagination links cannot contain credentials")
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
					return "", fmt.Errorf("GitHub pagination link points to another resource")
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
		err = fmt.Errorf("GitHub returned an incomplete listing for directory %s", sha)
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
			return nil, fmt.Errorf("%w: provide a GitHub token to look up the owner, or specify owner/repo", errGitHubAuth)
		}
		var user struct{ Login string }
		if _, err := g.getJSON("https://api.github.com/user", githubUserTarget, &user); err != nil {
			return nil, fmt.Errorf("could not retrieve the current GitHub user: %w", err)
		}
		if !validRepoComponent(user.Login) {
			return nil, errors.New("GitHub did not return a valid username")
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
		_, err := g.getJSON(g.base, githubRepoTarget, &repo)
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
				return nil, fmt.Errorf("GitHub path is not a directory: %s", subpath)
			}
			children, err := g.children(target.SHA)
			if err != nil {
				return nil, err
			}
			i := slices.IndexFunc(children, func(e gitEntry) bool { return e.Path == part })
			if i < 0 {
				return nil, fmt.Errorf("GitHub path not found: %s", subpath)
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
		return nil, fmt.Errorf("GitHub URL type does not match the target: %s", subpath)
	}
	files := make([]string, 0, len(g.blobs))
	for name := range g.blobs {
		files = append(files, name)
	}
	slices.Sort(files)
	return files, nil
}
func (g *githubFS) ReadFile(name string) ([]byte, error) {
	endpoint, accept, target := g.rawURL, "*/*", githubRawTarget
	if endpoint == "" {
		sha, ok := g.blobs[name]
		if !ok {
			return nil, fmt.Errorf("GitHub file was not listed: %s", name)
		}
		endpoint, target = g.base+"/git/blobs/"+url.PathEscape(sha), githubBlobTarget
		if g.proxy != "" {
			// 部分代理会忽略 raw Accept，显式读取 Git Blob 的 JSON 表示。
			var blob struct{ Encoding, Content string }
			if _, err := g.getJSON(endpoint, target, &blob); err != nil {
				return nil, err
			}
			if blob.Encoding != "base64" {
				return nil, errors.New("invalid GitHub file encoding")
			}
			return base64.StdEncoding.DecodeString(blob.Content)
		}
		accept = "application/vnd.github.raw+json"
	} else if name != endpoint {
		return nil, fmt.Errorf("GitHub file was not listed: %s", name)
	}
	res, err := g.get(endpoint, accept, target)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, TraceError(g.responseError(target, "sources.github.readResponse", err))
	}
	return data, nil
}
