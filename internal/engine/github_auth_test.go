package engine

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"scriptpanel/internal/testutil"
)

func TestPrivateGitHubSourcesUseAuthenticatedSnapshot(t *testing.T) {
	const secret = "fixture-private-token"
	for _, tc := range []struct {
		source, ref string
		infer       bool
	}{
		{"https://github.com/RulesRepo", "", true},
		{"https://github.com/RulesRepo?ref=release%2Fnext&path=rules", "release/next", true},
		{"https://github.com/team/RulesRepo", "", false},
		{"https://github.com/team/RulesRepo/tree/release/next/rules", "release/next", false},
		{"https://github.com/team/RulesRepo/blob/release/next/rules/a.yml", "release/next", false},
		{"https://github.com/team/RulesRepo/blob/release%2Fnext/rules/a.yml", "release/next", false},
		{"https://raw.githubusercontent.com/team/RulesRepo/refs/heads/release/next/rules/a.yml", "refs/heads/release/next", false},
		{"https://raw.githubusercontent.com/team/RulesRepo/refs/tags/v2/rules/a.yml", "refs/tags/v2", false},
	} {
		t.Run(tc.source, func(t *testing.T) {
			single := strings.Contains(tc.source, "raw.githubusercontent.com") || strings.Contains(tc.source, "/blob/")
			userCalls := 0
			archivePath := "/repos/team/RulesRepo/tarball"
			if tc.ref != "" {
				archivePath += "/" + tc.ref
			}
			client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme != "https" || strings.Contains(req.URL.String(), secret) {
					t.Fatal("不安全的请求")
				}
				if req.URL.Host != "api.github.com" {
					if req.Header.Get("Authorization") != "" {
						t.Fatal("公开探测携带凭据")
					}
					return mockResponse(404, ""), nil
				}
				if req.Header.Get("Authorization") != "Bearer "+secret {
					t.Fatal("缺少私库凭据")
				}
				switch {
				case req.URL.Path == "/user":
					userCalls++
					return mockResponse(200, `{"login":"team"}`), nil
				case !single && req.URL.Path == archivePath:
					return mockResponse(200, testutil.GitHubArchive(testutil.ArchiveFile{Name: "rules/a.yml", Body: "id: private\nfunctions: []"})), nil
				case single && req.URL.Path == "/repos/team/RulesRepo/contents/rules/a.yml" && req.URL.Query().Get("ref") == tc.ref:
					if req.Header.Get("Accept") != "application/vnd.github.raw+json" {
						t.Fatal("缺少原始规则表示")
					}
					return mockResponse(200, "id: private\nfunctions: []"), nil
				case strings.HasPrefix(req.URL.Path, "/repos/team/RulesRepo/"):
					return mockResponse(404, ""), nil
				}
				return nil, fmt.Errorf("unexpected route %s", req.URL.Path)
			})}
			r, err := (&githubFS{ctx: context.Background(), client: client, token: secret}).load(tc.source)
			if err != nil || len(r) != 1 || r[0].ID != "private" || tc.infer != (userCalls == 1) {
				t.Fatalf("loaded=%v infer requests=%d err=%v", r, userCalls, err)
			}
			precise, err := url.Parse(r[0].Source)
			if err != nil || precise.Host != "github.com" || precise.Path != "/team/RulesRepo" ||
				precise.Query().Get("path") != "rules/a.yml" || precise.Query().Get("ref") != tc.ref ||
				strings.Contains(r[0].Source, secret) || !IsSingleRuleSource(r[0].Source) {
				t.Fatalf("规则来源没有保留可重新加载的单文件定位：%q，%v", r[0].Source, err)
			}
		})
	}
}

func TestPrivateArchiveRedirectStripsCredentials(t *testing.T) {
	const token = "synthetic-archive-token"
	const repo = "owner/project"
	const signedURL = "https://codeload.github.com/Owner/Project/legacy.tar.gz/main?token=synthetic-download-signature"
	var calls []string
	mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.Host)
		switch req.URL.String() {
		case "https://codeload.github.com/" + repo + "/tar.gz/main":
			if req.Header.Get("Authorization") != "" {
				t.Fatal("匿名请求携带令牌")
			}
			return mockResponse(404, ""), nil
		case "https://api.github.com/repos/" + repo + "/tarball/main":
			if req.Header.Get("Authorization") != "Bearer "+token {
				t.Fatal("私库归档请求缺少令牌")
			}
			r := mockResponse(302, "")
			r.Header.Set("Location", signedURL)
			return r, nil
		case signedURL:
			if req.Header.Get("Authorization") != "" || req.Header.Get("Referer") != "" {
				t.Fatal("跨域重定向保留了授权或来源标头")
			}
			return mockResponse(200, testutil.GitHubArchive(testutil.ArchiveFile{Name: "a.yml", Body: "id: signed\nfunctions: []"})), nil
		default:
			t.Fatalf("意外请求 %s", req.URL)
			return nil, nil
		}
	})
	rules, err := (GitHubAccess{Token: token}).LoadSource(context.Background(), repo+"@main")
	if err != nil || len(rules) != 1 || rules[0].ID != "signed" || len(calls) != 3 {
		t.Fatalf("请求 %v，结果 %v，错误 %v", calls, rules, err)
	}
}

func TestGitHubBareRepositoryRequiresToken(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	_, err := LoadSourceWithToken(context.Background(), "inferred-rules-repo", "")
	if err == nil || !strings.Contains(err.Error(), "owner/repo") {
		t.Fatalf("missing token error %v", err)
	}
}
func TestGitHubTokenPriority(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "fallback")
	t.Setenv("GH_TOKEN", "preferred")
	if gitHubToken(" configured ") != "configured" || gitHubToken("") != "preferred" {
		t.Fatal("wrong configured or GH_TOKEN precedence")
	}
	t.Setenv("GH_TOKEN", "")
	if gitHubToken("") != "fallback" {
		t.Fatal("missing GITHUB_TOKEN fallback")
	}
}
func TestGitHubCredentialsStayOnAPIOrigin(t *testing.T) {
	const secret = "synthetic-redirect-token"
	for _, location := range []string{"https://raw.githubusercontent.com/o/r/secret", "https://other.api.github.com/secret", "http://api.github.com/wrong-scheme", "https://user:password@api.github.com/private", "https://api.github.com/other?ref=" + secret, "https://api.github.com/new?access_token=opaque", "https://example.org/private?access_token=" + secret} {
		t.Run(strings.Split(location, "?")[0], func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					t.Fatal("redirect escaped API origin")
				}
				res := mockResponse(302, "")
				res.Header.Set("Location", location)
				return res, nil
			})}
			g := githubFS{ctx: context.Background(), client: client, token: secret}
			_, err := g.get("https://api.github.com/user", "application/json", githubUserTarget)
			if err == nil || calls != 1 || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "password") {
				t.Fatalf("unsafe redirect error: %v", err)
			}
		})
	}
	calls := 0
	client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Authorization") != "Bearer "+secret {
			t.Fatal("same-origin redirect lost authentication")
		}
		if calls == 1 {
			res := mockResponse(301, "")
			res.Header.Set("Location", "/new")
			return res, nil
		}
		return mockResponse(200, ""), nil
	})}
	g := githubFS{ctx: context.Background(), client: client, token: secret}
	res, err := g.get("https://api.github.com/old", "application/json", githubUserTarget)
	if err != nil || calls != 2 {
		t.Fatalf("same origin redirect: %v", err)
	}
	res.Body.Close()
}
func TestGitHubAuthenticationErrorsDoNotExposeCredentials(t *testing.T) {
	const secret = "synthetic-error-token"
	for _, failTransport := range []bool{false, true} {
		client := &http.Client{Transport: githubTransport(func(*http.Request) (*http.Response, error) {
			if failTransport {
				return nil, fmt.Errorf("transport error: Bearer %s", secret)
			}
			return mockResponse(401, `{"message":"rejected token `+secret+`"}`), nil
		})}
		g := githubFS{ctx: context.Background(), client: client, token: secret}
		_, err := g.load("https://github.com/R")
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("unsafe error: %v", err)
		}
	}
	for _, source := range []string{"https://github.com/o/r?access_token=" + secret, "https://u:" + secret + "@github.com/o/r", "https://u:" + secret + "@github.com/o/r%xx"} {
		if _, err := parseRepoURL(source); err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("unsafe URL error: %v", err)
		}
	}
}

func TestGitHubStatusHints(t *testing.T) {
	for code, want := range map[int]string{401: "token", 403: "Contents", 404: "access", 429: "rate limit"} {
		g := githubFS{ctx: context.Background(), token: "fixture_status_secret", client: &http.Client{Transport: githubTransport(func(*http.Request) (*http.Response, error) {
			return mockResponse(code, `{"message":"untrusted message"}`), nil
		})}}
		_, err := g.get("https://api.github.com/repos/team/repo/tarball", "application/json", githubTarballTarget)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "untrusted") {
			t.Fatalf("%d: %v", code, err)
		}
	}
}

func TestGitHubRetryDistinguishesAuthorizationFromOtherFailures(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	for _, tc := range []struct {
		name, token, zh, en string
		code                int
		rateLimited, want   bool
	}{
		{"unauthorized", "fake-token", "认证失败", "Authentication failed", 401, false, true},
		{"forbidden", "", "访问被拒绝", "Access denied", 403, false, true},
		{"possiblyPrivate", "", "不存在", "not found", 404, false, true},
		{"knownCredentialNotFound", "fake-token", "不存在", "not found", 404, false, false},
		{"rateLimitHeader", "", "限流", "rate limit", 403, true, false},
		{"tooManyRequests", "", "限流", "rate limit", 429, false, false},
		{"server", "", "HTTP 500", "HTTP 500", 500, false, false},
		{"network", "", "连接失败", "Connection failed", 0, false, false},
		{"timeout", "", "超时", "timed out", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = old })
			http.DefaultTransport = githubTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "api.github.com" && req.URL.Host != "codeload.github.com" {
					t.Fatalf("请求了非预期的来源：%s", req.URL.Host)
				}
				if tc.name == "timeout" {
					return nil, context.DeadlineExceeded
				}
				if tc.code == 0 {
					return nil, fmt.Errorf("fixture network error")
				}
				res := mockResponse(tc.code, `{"message":"fixture"}`)
				if tc.rateLimited {
					res.Header.Set("X-RateLimit-Remaining", "0")
				}
				return res, nil
			})
			got := LoadSources(context.Background(), []string{"https://github.com/team/rules"}, tc.token)
			if len(got.Issues) != 1 || got.Loaded != 0 || IsGitHubAuthError(got.Issues[0]) != tc.want {
				t.Fatalf("授权重试判断错误：%+v，期望 %t", got, tc.want)
			}
			issue := got.Issues[0]
			if errors.Is(issue, context.DeadlineExceeded) != (tc.name == "timeout") {
				t.Fatalf("超时分类错误：%v", issue)
			}
			target := githubArchiveTarget
			if tc.token != "" {
				target = githubTarballTarget
			}
			for lang, reason := range map[string]string{"en": tc.en, "zh": tc.zh} {
				msg := DiagnosticTextForLocale(issue, lang)
				if !strings.Contains(msg, reason) || !strings.Contains(msg, target) || strings.Contains(msg, "fixture") || strings.Contains(msg, "team/rules") || strings.Contains(msg, "fake-token") {
					t.Fatalf("%s 诊断未保留安全原因：%s", lang, msg)
				}
			}
		})
	}
}

func TestGitHubConnectionFailureHidesTransportDetails(t *testing.T) {
	for _, tc := range []struct {
		want string
		err  error
	}{
		{"DNS lookup failed", &net.DNSError{Name: "private-dns-host", Err: "private-dns-error"}},
		{"TLS certificate verification failed", &tls.CertificateVerificationError{Err: errors.New("private-certificate")}},
		{"Connection refused", fmt.Errorf("private-socket: %w", syscall.ECONNREFUSED)},
	} {
		t.Run(tc.want, func(t *testing.T) {
			mockProxyTransport(t, func(*http.Request) (*http.Response, error) { return nil, tc.err })
			_, err := (GitHubAccess{Proxy: "gh-proxy.org"}).LoadSource(context.Background(), "https://github.com/team/project/blob/main/private-path")
			if err == nil {
				t.Fatal("预期连接失败")
			}
			log := DiagnosticLogText(err)
			for _, want := range []string{tc.want, githubRawTarget, "proxy gh-proxy.org", "github.go:"} {
				if !strings.Contains(log, want) {
					t.Fatalf("日志缺少 %q：%s", want, log)
				}
			}
			if strings.Contains(log, "private-") {
				t.Fatalf("日志包含私密内容：%s", log)
			}
		})
	}
}

func TestGitHubLoadSourceReturnsSafeRequestWithOriginalStack(t *testing.T) {
	const secret = "private-user-token"
	mockProxyTransport(t, func(*http.Request) (*http.Response, error) {
		return mockResponse(http.StatusUnauthorized, `{"message":"private-response"}`), nil
	})
	_, err := (GitHubAccess{Token: secret}).LoadSource(context.Background(), "private-repo")
	if err == nil || !IsGitHubAuthError(err) {
		t.Fatalf("预期查询用户失败，实际 %v", err)
	}
	// /user 在加载过程中 中带有外层包装，公开错误文本与安全请求摘要应一致。
	if err.Error() != DiagnosticTextForLocale(err, "en") || !strings.HasPrefix(err.Error(), "GET "+githubUserTarget) {
		t.Fatalf("外层错误进入 Error()：%s", err)
	}
	log := DiagnosticLogText(err)
	if !strings.Contains(log, "(*githubFS).get") || strings.Contains(log+err.Error(), secret) || strings.Contains(log+err.Error(), "private-response") {
		t.Fatalf("请求栈或脱敏不正确：%s", log)
	}
}
