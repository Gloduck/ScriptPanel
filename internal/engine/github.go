package engine

import (
	"archive/tar"
	"compress/gzip"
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
	rules, err := github.load(source)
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
	if r.ref != "" && (!fs.ValidPath(r.ref) || r.ref == "." || strings.Contains(r.ref, "\\")) {
		return r, errors.New("invalid GitHub ref")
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
	repoPath    string
}

func (g *githubFS) fileSource(ref, name string) string {
	query := url.Values{"type": {"blob"}, "path": {name}}
	if ref != "" {
		query.Set("ref", ref)
	}
	return "https://github.com/" + g.repoPath + "?" + query.Encode()
}

var errGitHubAuth = errors.New("GitHub authentication required")

// IsGitHubAuthError 也识别匿名访问私有仓库时 GitHub 可能返回的 404。
func IsGitHubAuthError(err error) bool { return errors.Is(err, errGitHubAuth) }

// 只记录固定的 API 路径模板，仓库、引用、文件名和查询参数可能包含私密信息。
const (
	githubUserTarget       = "api.github.com/user"
	githubArchiveTarget    = "codeload.github.com/{owner}/{repo}/tar.gz/{ref}"
	githubWebArchiveTarget = "github.com/{owner}/{repo}/archive/{ref}.tar.gz"
	githubTarballTarget    = "api.github.com/repos/{owner}/{repo}/tarball/{ref}"
	githubContentsTarget   = "api.github.com/repos/{owner}/{repo}/contents/{path}"
	githubRawTarget        = "raw.githubusercontent.com/{owner}/{repo}/{ref}/{path}"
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
		if g.token == "" {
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
		!slices.Contains([]string{"api.github.com", "raw.githubusercontent.com", "github.com", "codeload.github.com"}, upstream.Host) {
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
	// 私库归档 API 可能返回带临时签名的下载地址，下载跳转只允许同一仓库的 codeload。
	client := *g.client
	archive := target == githubTarballTarget || target == githubWebArchiveTarget || target == githubArchiveTarget
	if archive {
		// 大仓库可持续传输超过原有请求时限，只对连接和等待响应头计时。
		transport := client.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		if tr, ok := transport.(*http.Transport); ok && tr.ResponseHeaderTimeout == 0 {
			tr = tr.Clone()
			tr.ResponseHeaderTimeout = client.Timeout
			client.Transport = tr
			defer tr.CloseIdleConnections()
		}
		client.Timeout = 0
	}
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || next.URL.Scheme != "https" || next.URL.User != nil {
			return http.ErrUseLastResponse
		}
		destination := next.URL
		if g.proxy != "" && destination.Host == g.proxy {
			nested, err := url.Parse(strings.TrimPrefix(destination.RequestURI(), "/"))
			if err != nil || nested.Scheme != "https" || nested.User != nil {
				return http.ErrUseLastResponse
			}
			destination = nested
		}
		secretInURL := g.token != "" && (strings.Contains(destination.Path, g.token) || strings.Contains(destination.Query().Encode(), url.QueryEscape(g.token)))
		if secretInURL {
			return http.ErrUseLastResponse
		}
		if archive {
			// GitHub 会将仓库名改为官方大小写。验证来源、两个仓库分量和归档路径后才允许签名跳转。
			parts := strings.SplitN(strings.TrimPrefix(destination.EscapedPath(), "/"), "/", 4)
			owner, repo, _ := strings.Cut(g.repoPath, "/")
			if destination.Host != "codeload.github.com" || !fs.ValidPath(strings.TrimPrefix(destination.Path, "/")) || len(parts) != 4 ||
				!strings.EqualFold(parts[0], owner) || !strings.EqualFold(parts[1], repo) ||
				(parts[2] != "tar.gz" && parts[2] != "legacy.tar.gz") {
				return http.ErrUseLastResponse
			}
			next.Header.Del("Authorization")
			next.Header.Del("Referer")
			return nil
		}
		if via[len(via)-1].URL.Host != req.URL.Host || next.URL.Host != req.URL.Host || destination.Host != upstream.Host || containsCredential(destination, g.token) {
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
func escapeGitHubPath(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func (g *githubFS) load(source string) ([]Rule, error) {
	if err := g.ctx.Err(); err != nil {
		return nil, err
	}
	r, err := parseRepoURL(source)
	if err != nil {
		return nil, err
	}
	if r.owner == "" {
		if g.token == "" {
			return nil, fmt.Errorf("%w: provide a GitHub token to look up the owner, or specify owner/repo", errGitHubAuth)
		}
		res, err := g.get("https://api.github.com/user", "application/vnd.github+json", githubUserTarget)
		if err != nil {
			return nil, err
		}
		var user struct{ Login string }
		err = json.NewDecoder(res.Body).Decode(&user)
		res.Body.Close()
		if err != nil || !validRepoComponent(user.Login) {
			return nil, TraceError(g.responseError(githubUserTarget, "sources.github.invalidResponse", err))
		}
		r.owner = user.Login
	}
	g.repoPath = url.PathEscape(r.owner) + "/" + url.PathEscape(r.repo)
	public := *g
	public.token = ""
	if g.publicProxy != "" {
		// 未授权私库代理时只向 GitHub 自身查询可见性，不能将待确认的仓库名交给代理。
		req, err := http.NewRequestWithContext(g.ctx, http.MethodHead, "https://github.com/"+g.repoPath, nil)
		if err != nil {
			return nil, err
		}
		client := *g.client
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		res, err := client.Do(req)
		if err == nil {
			res.Body.Close()
		}
		if g.ctx.Err() != nil {
			return nil, g.ctx.Err()
		}
		if err != nil || res.StatusCode != http.StatusOK {
			return g.loadRef(r)
		}
		public.proxy = g.publicProxy
	}
	rules, err := public.loadRef(r)
	if err != nil && g.token != "" && IsGitHubAuthError(err) {
		return g.loadRef(r)
	}
	return rules, err
}

func (g *githubFS) loadRef(r repositorySource) ([]Rule, error) {
	single := r.kind == "blob" || r.kind == "" && yamlName(r.subpath)
	if single && g.token == "" {
		endpoint := r.rawURL
		if endpoint == "" {
			ref := r.ref
			if ref == "" {
				ref = "HEAD"
			}
			endpoint = "https://raw.githubusercontent.com/" + g.repoPath + "/" + escapeGitHubPath(ref) + "/" + escapeGitHubPath(r.subpath)
		}
		source := r.rawURL
		if source == "" {
			source = g.fileSource(r.ref, r.subpath)
		}
		return g.singleFile(endpoint, githubRawTarget, source)
	}
	load := g.archive
	if single {
		load = g.contents
	}
	if len(r.refAndPath) == 0 {
		return load(r.ref, r.subpath)
	}
	// tree/blob 页面以斜杠连接 ref 和路径。仅在引用不存在时尝试更长的 ref。
	parts := r.refAndPath
	prefix := ""
	if len(parts) > 2 && parts[0] == "refs" && (parts[1] == "heads" || parts[1] == "tags") {
		prefix, parts = "refs/"+parts[1]+"/", parts[2:]
	}
	end := len(parts)
	if single {
		end--
	}
	if end == 0 {
		return nil, errors.New("GitHub file URL is missing its ref or file path")
	}
	var last error
	for i := 1; i <= end; i++ {
		rules, err := load(prefix+strings.Join(parts[:i], "/"), strings.Join(parts[i:], "/"))
		if err == nil {
			return rules, nil
		}
		var failure *githubRequestError
		if !errors.As(err, &failure) || failure.code != 404 && failure.code != 422 {
			return nil, err
		}
		last = err
	}
	return nil, last
}

func (g *githubFS) contents(ref, name string) ([]Rule, error) {
	endpoint := "https://api.github.com/repos/" + g.repoPath + "/contents/" + escapeGitHubPath(name)
	if ref != "" {
		endpoint += "?" + url.Values{"ref": {ref}}.Encode()
	}
	return g.singleFile(endpoint, githubContentsTarget, g.fileSource(ref, name))
}

func (g *githubFS) singleFile(endpoint, target, source string) ([]Rule, error) {
	accept := "*/*"
	if target == githubContentsTarget {
		accept = "application/vnd.github.raw+json"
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
	if target == githubContentsTarget && g.proxy != "" {
		// 有些代理忽略 raw Accept，返回 Contents API 的 JSON 文件对象。
		var file struct{ Type, Encoding, Content string }
		if json.Unmarshal(data, &file) == nil && file.Type == "file" && file.Encoding == "base64" {
			data, err = base64.StdEncoding.DecodeString(file.Content)
			if err != nil {
				return nil, TraceError(g.responseError(target, "sources.github.invalidResponse", err))
			}
		}
	}
	rule, err := ParseRule(data)
	if err != nil {
		return nil, TraceError(g.responseError(target, "sources.github.invalidRule", err))
	}
	if err := g.ctx.Err(); err != nil {
		return nil, err
	}
	rule.Source = source
	return []Rule{rule}, nil
}

func (g *githubFS) archive(ref, subpath string) ([]Rule, error) {
	archiveRef := escapeGitHubPath(ref)
	if archiveRef == "" {
		archiveRef = "HEAD"
	}
	endpoint, target := "https://codeload.github.com/"+g.repoPath+"/tar.gz/"+archiveRef, githubArchiveTarget
	switch {
	case g.token != "":
		endpoint, target = "https://api.github.com/repos/"+g.repoPath+"/tarball", githubTarballTarget
		if ref != "" {
			endpoint += "/" + url.PathEscape(ref)
		}
	case g.proxy != "":
		endpoint, target = "https://github.com/"+g.repoPath+"/archive/"+archiveRef+".tar.gz", githubWebArchiveTarget
	}
	res, err := g.get(endpoint, "*/*", target)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	zipped, err := gzip.NewReader(res.Body)
	if err != nil {
		return nil, TraceError(g.responseError(target, "sources.github.invalidArchive", err))
	}
	defer zipped.Close()
	reader := tar.NewReader(zipped)
	root := ""
	found := subpath == ""
	byName := make(map[string]Rule)
	for {
		if err := g.ctx.Err(); err != nil {
			return nil, err
		}
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, TraceError(g.responseError(target, "sources.github.invalidArchive", err))
		}
		// git archive 将提交信息写入全局 PAX 头；它不属于仓库目录树。
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := strings.TrimSuffix(header.Name, "/")
		dir, relative, _ := strings.Cut(name, "/")
		if root == "" {
			root = dir
		}
		if !fs.ValidPath(name) || name == "." || dir != root || relative == "" && header.Typeflag != tar.TypeDir {
			return nil, TraceError(g.responseError(target, "sources.github.invalidArchive", nil))
		}
		if subpath != "" && relative != subpath && !strings.HasPrefix(relative, subpath+"/") {
			continue
		}
		if relative == subpath && header.Typeflag != tar.TypeDir && subpath != "" {
			return nil, TraceError(g.responseError(target, "sources.github.notDirectory", nil))
		}
		found = true
		if header.Typeflag != tar.TypeReg || !yamlName(relative) {
			continue
		}
		if _, exists := byName[relative]; exists {
			return nil, TraceError(g.responseError(target, "sources.github.invalidArchive", nil))
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return nil, TraceError(g.responseError(target, "sources.github.invalidArchive", err))
		}
		rule, err := ParseRule(data)
		if err != nil {
			return nil, TraceError(g.responseError(target, "sources.github.invalidRule", err))
		}
		rule.Source = g.fileSource(ref, relative)
		byName[relative] = rule
	}
	// tar 结束块位于 gzip 校验和之前，继续读取可发现传输截断和 CRC 错误。
	if _, err := io.Copy(io.Discard, zipped); err != nil || root == "" {
		return nil, TraceError(g.responseError(target, "sources.github.invalidArchive", err))
	}
	if !found {
		return nil, TraceError(g.responseError(target, "sources.github.pathMissing", nil))
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	slices.Sort(names)
	ids := make(map[string]bool, len(names))
	rules := make([]Rule, 0, len(names))
	for _, name := range names {
		rule := byName[name]
		if ids[rule.ID] {
			return nil, TraceError(g.responseError(target, "sources.github.duplicateID", nil))
		}
		ids[rule.ID] = true
		rules = append(rules, rule)
	}
	if err := g.ctx.Err(); err != nil {
		return nil, err
	}
	return rules, nil
}
