package engine

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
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
			userCalls := 0
			client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme != "https" || req.URL.Host != "api.github.com" || req.Header.Get("Authorization") != "Bearer "+secret || strings.Contains(req.URL.String(), secret) {
					t.Fatal("unexpected credential destination or authentication header")
				}
				switch req.URL.Path {
				case "/user":
					userCalls++
					return mockResponse(200, `{"login":"team"}`, ""), nil
				case "/repos/team/RulesRepo/commits":
					ref := req.URL.Query().Get("sha")
					if ref != tc.ref {
						return mockResponse(404, `{"message":"unknown ref"}`, ""), nil
					}
					return mockResponse(200, `[{"commit":{"tree":{"sha":"root"}}}]`, ""), nil
				case "/repos/team/RulesRepo/git/trees/root":
					if req.URL.Query().Has("recursive") {
						return mockTree([]gitEntry{{"rules/a.yml", "100644", "blob", "a"}}, false, ""), nil
					}
					return mockTree([]gitEntry{{"rules", "040000", "tree", "folder"}}, false, ""), nil
				case "/repos/team/RulesRepo/git/trees/folder":
					return mockTree([]gitEntry{{"a.yml", "100644", "blob", "a"}}, false, ""), nil
				case "/repos/team/RulesRepo/git/blobs/a":
					if req.Header.Get("Accept") != "application/vnd.github.raw+json" {
						t.Fatal("wrong content type")
					}
					return mockResponse(200, "id: private\nfunctions: []", ""), nil
				}
				return nil, fmt.Errorf("unexpected route %s", req.URL.Path)
			})}
			r, err := LoadRules(&githubFS{ctx: context.Background(), client: client, token: secret}, tc.source)
			if err != nil || len(r) != 1 || r[0].ID != "private" || tc.infer != (userCalls == 1) {
				t.Fatalf("loaded=%v infer requests=%d err=%v", r, userCalls, err)
			}
		})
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
				res := mockResponse(302, "", "")
				res.Header.Set("Location", location)
				return res, nil
			})}
			g := githubFS{ctx: context.Background(), client: client, token: secret}
			_, err := g.get("https://api.github.com/user", "application/json")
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
			res := mockResponse(301, "", "")
			res.Header.Set("Location", "/new")
			return res, nil
		}
		return mockResponse(200, "", ""), nil
	})}
	g := githubFS{ctx: context.Background(), client: client, token: secret}
	res, err := g.get("https://api.github.com/old", "application/json")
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
			return mockResponse(401, `{"message":"rejected token `+secret+`"}`, ""), nil
		})}
		g := githubFS{ctx: context.Background(), client: client, token: secret}
		_, err := g.RuleFiles("https://github.com/R")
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
	for code, want := range map[int]string{401: "Token", 403: "Contents", 404: "访问权限", 429: "限流"} {
		g := githubFS{ctx: context.Background(), token: "fixture_status_secret", client: &http.Client{Transport: githubTransport(func(*http.Request) (*http.Response, error) {
			return mockResponse(code, `{"message":"untrusted message"}`, ""), nil
		})}}
		_, err := g.get("https://api.github.com/repos/team/repo/commits", "application/json")
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "untrusted") {
			t.Fatalf("%d: %v", code, err)
		}
	}
}
