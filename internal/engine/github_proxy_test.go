package engine

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func mockProxyTransport(t *testing.T, handler githubTransport) {
	t.Helper()
	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	http.DefaultTransport = handler
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
}

func TestGitHubProxyRawSources(t *testing.T) {
	for _, host := range []string{"gh-proxy.org", "v4.gh-proxy.org", "v6.gh-proxy.org", "cdn.gh-proxy.org"} {
		t.Run(host, func(t *testing.T) {
			const source = "https://github.com/team/project/blob/feature%2Fforms/some%20rules/a.yml"
			const upstream = "https://raw.githubusercontent.com/team/project/feature%2Fforms/some%20rules/a.yml"
			calls := 0
			mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodGet || req.URL.String() != "https://"+host+"/"+upstream || req.Header.Get("Authorization") != "" {
					return nil, fmt.Errorf("非预期的代理请求 %s", req.URL)
				}
				return mockResponse(200, "id: raw\nfunctions: []", ""), nil
			})
			rules, err := (GitHubAccess{Proxy: host}).LoadSource(context.Background(), source)
			if err != nil || calls != 1 || len(rules) != 1 || rules[0].ID != "raw" || strings.Contains(rules[0].Source, host) {
				t.Fatalf("加载结果 %v，请求 %d 次，错误 %v", rules, calls, err)
			}
		})
	}
}

func TestGitHubProxySnapshotPagination(t *testing.T) {
	const host = "v6.gh-proxy.org"
	const api = "https://api.github.com/repos/team/project"
	mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
		base := "https://" + host + "/" + api
		path, ok := strings.CutPrefix(req.URL.String(), base)
		if !ok || req.Header.Get("Authorization") != "" {
			return nil, fmt.Errorf("来源错误 %s", req.URL)
		}
		switch path {
		case "/commits?per_page=1&sha=feature%2Fforms":
			return mockResponse(200, `[{"commit":{"tree":{"sha":"root"}}}]`, ""), nil
		case "/git/trees/root?recursive=1":
			return mockTree([]gitEntry{}, true, ""), nil
		case "/git/trees/root":
			return mockTree([]gitEntry{}, false, "<"+api+"/git/trees/root?page=2>; rel=\"next\""), nil
		case "/git/trees/root?page=2":
			return mockTree([]gitEntry{{"demo.yml", "100644", "blob", "item"}}, false, ""), nil
		case "/git/blobs/item":
			if req.Header.Get("Accept") == "application/vnd.github.raw+json" {
				return nil, fmt.Errorf("代理需要 JSON blob")
			}
			body := base64.StdEncoding.EncodeToString([]byte("id: demo\nfunctions: []"))
			return mockResponse(200, fmt.Sprintf(`{"encoding":"base64","content":%q}`, body), ""), nil
		}
		return nil, fmt.Errorf("意外的上游请求 %s", path)
	})
	result := (GitHubAccess{Proxy: host}).LoadSources(context.Background(), []string{"https://github.com/team/project?ref=feature%2Fforms"})
	if result.Loaded != 1 || len(result.Rules) != 1 || result.Rules[0].ID != "demo" || len(result.Issues) != 0 {
		t.Fatalf("加载结果 %+v", result)
	}
	u, err := url.Parse(result.Rules[0].Source)
	if err != nil || u.Host != "github.com" || u.Query().Get("ref") != "feature/forms" || u.Query().Get("path") != "demo.yml" {
		t.Fatalf("规则来源错误 %q", result.Rules[0].Source)
	}
}

func TestGitHubProxyRejectsForeignRedirect(t *testing.T) {
	calls := 0
	mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
		calls++
		res := mockResponse(302, "", "")
		res.Header.Set("Location", "https://example.org/rule.yml")
		return res, nil
	})
	_, err := (GitHubAccess{Proxy: "gh-proxy.org"}).LoadSource(context.Background(), "https://github.com/team/project/blob/main/a.yml")
	if err == nil || calls != 1 {
		t.Fatalf("跨站重定向：请求 %d 次，错误 %v", calls, err)
	}
}

func TestGitHubProxyPrivateAccess(t *testing.T) {
	for _, tc := range []struct {
		name, host, source string
		allow              bool
	}{
		{"direct", "", "rules-repo", true},
		{"disabled", "gh-proxy.org", "rules-repo", false},
		{"inferred-owner", "v4.gh-proxy.org", "rules-repo", true},
		{"raw", "cdn.gh-proxy.org", "https://raw.githubusercontent.com/team/rules-repo/main/a.yml", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
				proxied := tc.host != "" && tc.allow
				base := "https://api.github.com"
				if proxied {
					base = "https://" + tc.host + "/" + base
				}
				path, ok := strings.CutPrefix(req.URL.String(), base)
				if !ok || req.Header.Get("Authorization") != "Bearer fixture-private" || strings.Contains(req.URL.String(), "fixture-private") {
					t.Fatalf("目标或身份验证错误 %s", req.URL)
				}
				switch path {
				case "/repos/team/rules-repo":
					return mockResponse(200, `{"private":true,"visibility":"private"}`, ""), nil
				case "/user":
					return mockResponse(200, `{"login":"team"}`, ""), nil
				case "/repos/team/rules-repo/commits?per_page=1", "/repos/team/rules-repo/commits?per_page=1&sha=main":
					return mockResponse(200, `[{"commit":{"tree":{"sha":"root"}}}]`, ""), nil
				case "/repos/team/rules-repo/git/trees/root", "/repos/team/rules-repo/git/trees/root?recursive=1":
					return mockTree([]gitEntry{{"a.yml", "100644", "blob", "rule"}}, false, ""), nil
				case "/repos/team/rules-repo/git/blobs/rule":
					body := "id: private\nfunctions: []"
					if proxied {
						body = fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(body)))
					}
					return mockResponse(200, body, ""), nil
				}
				return nil, fmt.Errorf("意外的请求 %s", path)
			})
			t.Setenv("GH_TOKEN", "fixture-private")
			got, err := (GitHubAccess{Proxy: tc.host, ProxyPrivate: tc.allow}).LoadSource(context.Background(), tc.source)
			if err != nil || len(got) != 1 || got[0].ID != "private" {
				t.Fatalf("%v, %v", got, err)
			}
		})
	}
}

func TestGitHubProxyPrivateRedirects(t *testing.T) {
	for _, location := range []string{"https://v6.gh-proxy.org/https://api.github.com/user", "/https://example.org/capture", "/https://raw.githubusercontent.com/team/r/main/a.yml", "/https://api.github.com.evil.example/user", "/unrelated"} {
		t.Run(location, func(t *testing.T) {
			calls := 0
			mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if calls != 1 || req.URL.String() != "https://gh-proxy.org/https://api.github.com/user" || req.Header.Get("Authorization") != "Bearer fixture-private" {
					t.Fatalf("重定向超出授权范围 %s", req.URL)
				}
				res := mockResponse(302, "", "")
				res.Header.Set("Location", location)
				return res, nil
			})
			_, err := (GitHubAccess{Proxy: "gh-proxy.org", ProxyPrivate: true, Token: "fixture-private"}).LoadSource(context.Background(), "rules-repo")
			if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture-private") {
				t.Fatalf("重定向未被正确拒绝，请求 %d 次", calls)
			}
		})
	}
}

func TestGitHubProxyPublicWithSavedToken(t *testing.T) {
	for _, metadata := range []string{`{"visibility":"public"}`, `{"private":false}`} {
		t.Run(metadata, func(t *testing.T) {
			requests := 0
			mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
				requests++
				switch req.URL.String() {
				case "https://api.github.com/repos/team/project":
					if req.Header.Get("Authorization") != "Bearer fixture-private" {
						t.Fatal("未使用 GitHub 凭据确认仓库可见性")
					}
					return mockResponse(200, metadata, ""), nil
				case "https://gh-proxy.org/https://raw.githubusercontent.com/team/project/main/a.yml":
					if req.Header.Get("Authorization") != "" {
						t.Fatal("公开规则代理请求携带了令牌")
					}
					return mockResponse(200, "id: public\nfunctions: []", ""), nil
				}
				t.Fatalf("非预期请求 %s", req.URL)
				return nil, nil
			})
			rules, err := (GitHubAccess{Token: "fixture-private", Proxy: "gh-proxy.org"}).LoadSource(context.Background(), "https://github.com/team/project/blob/main/a.yml")
			if err != nil || len(rules) != 1 || rules[0].ID != "public" || requests != 2 {
				t.Fatalf("规则 %v，请求 %d 次，错误 %v", rules, requests, err)
			}
		})
	}
}

func TestGitHubRateLimitReportsActualRoute(t *testing.T) {
	const proxy = "v4.gh-proxy.org"
	for _, tc := range []struct {
		name, metadata, route string
	}{
		{"private", `{"private":true}`, "direct"},
		{"public", `{"private":false}`, "proxy " + proxy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/repos/private-owner/private-repo" {
					return mockResponse(200, tc.metadata, ""), nil
				}
				res := mockResponse(403, `{"message":"secondary rate limit private-body"}`, "")
				res.Header.Set("X-RateLimit-Reset", "1700000000")
				res.Header.Set("Retry-After", "Tue, 14 Nov 2023 22:15:00 GMT")
				return res, nil
			})
			result := (GitHubAccess{Token: "private-token", Proxy: proxy}).LoadSources(context.Background(),
				[]string{"https://github.com/private-owner/private-repo?ref=private-ref"})
			if len(result.Issues) != 1 || IsGitHubAuthError(result.Issues[0]) {
				t.Fatalf("限流分类错误：%+v", result)
			}
			msg := DiagnosticTextForLocale(result.Issues[0], "en")
			for _, expected := range []string{"HTTP 403", githubCommitsTarget, tc.route, "rate limit", "2023-11-14T22:13:20Z", "2023-11-14T22:15:00Z"} {
				if !strings.Contains(msg, expected) {
					t.Fatalf("诊断缺少 %q：%s", expected, msg)
				}
			}
			if strings.Contains(msg, "private-") || tc.name == "private" && strings.Contains(msg, proxy) {
				t.Fatalf("诊断包含私密内容或错误的节点：%s", msg)
			}
		})
	}
}
