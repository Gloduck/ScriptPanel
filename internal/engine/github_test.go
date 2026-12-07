package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type githubTransport func(*http.Request) (*http.Response, error)

func (f githubTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func mockResponse(code int, body string, link string) *http.Response {
	h := http.Header{}
	if link != "" {
		h.Set("Link", link)
	}
	return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}
func mockTree(entries []gitEntry, truncated bool, next string) *http.Response {
	b, _ := json.Marshal(map[string]any{"tree": entries, "truncated": truncated})
	return mockResponse(200, string(b), next)
}
func TestGitHubLoadsConsistentSnapshotAcrossTruncatedAndPagedTrees(t *testing.T) {
	const repo = "https://github.com/owner/project"
	count := map[string]int{}
	client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return nil, fmt.Errorf("unexpected host %s", req.URL.Host)
		}
		key := req.URL.RequestURI()
		count[key]++
		switch key {
		case "/repos/owner/project/commits?per_page=1":
			return mockResponse(200, `[{"commit":{"tree":{"sha":"snapshot"}}}]`, ""), nil
		case "/repos/owner/project/git/trees/snapshot?recursive=1":
			return mockTree([]gitEntry{{"incomplete.yaml", "100644", "blob", "ignored"}}, true, ""), nil
		case "/repos/owner/project/git/trees/snapshot":
			return mockTree([]gitEntry{{"dirs", "040000", "tree", "subtree"}}, false, `<?page=2>; rel="next"`), nil
		case "/repos/owner/project/git/trees/snapshot?page=2":
			return mockTree([]gitEntry{{"a.yaml", "100755", "blob", "a"}, {"link.yaml", "120000", "blob", "link"}}, false, ""), nil
		case "/repos/owner/project/git/trees/subtree?recursive=1":
			return mockTree([]gitEntry{{"B.YML", "100644", "blob", "b"}, {"readme", "100644", "blob", "not-yaml"}}, false, ""), nil
		case "/repos/owner/project/git/blobs/a", "/repos/owner/project/git/blobs/b":
			if req.Header.Get("Accept") != "application/vnd.github.raw+json" {
				return nil, errors.New("wrong blob representation")
			}
			id := key[len(key)-1:]
			return mockResponse(200, "id: "+id+"\nfunctions: [{id: demo, group: SDK, steps: []}]\n", ""), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", key)
		}
	})}
	rules, err := LoadRules(&githubFS{ctx: context.Background(), client: client}, repo)
	if err != nil || len(rules) != 2 || rules[0].ID != "a" || rules[1].ID != "b" || rules[1].Functions[0].Group != "SDK" {
		t.Fatalf("rules=%+v err=%v", rules, err)
	}
	for req, n := range count {
		if n != 1 {
			t.Errorf("request repeated %d times: %s", n, req)
		}
	}
}
func TestGitHubDirectoryAndRepositoryQuery(t *testing.T) {
	sources := []string{
		"https://github.com/o/r.git?ref=feature%2Fforms&path=rules/a.yml",
		"https://github.com/o/r/tree/feature/forms/rules",
		"o/r@feature/forms?path=rules%2Fa.yml",
	}
	for _, source := range sources {
		t.Run(source, func(t *testing.T) {
			client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/repos/o/r/commits":
					switch req.URL.Query().Get("sha") {
					case "feature":
						return mockResponse(404, `{"message":"unknown revision"}`, ""), nil
					case "feature/forms":
						return mockResponse(200, `[{"commit":{"tree":{"sha":"root"}}}]`, ""), nil
					}
				case "/repos/o/r/git/trees/root":
					return mockTree([]gitEntry{{"rules", "040000", "tree", "dir"}}, false, ""), nil
				case "/repos/o/r/git/trees/dir":
					return mockTree([]gitEntry{{"a.yml", "100644", "blob", "object"}}, false, ""), nil
				}
				return nil, fmt.Errorf("unexpected %v", req.URL)
			})}
			github := &githubFS{ctx: context.Background(), client: client}
			names, err := github.RuleFiles(ResolveSource(source))
			if err != nil || !reflect.DeepEqual(names, []string{"rules/a.yml"}) {
				t.Fatalf("%v %v", names, err)
			}
			ruleSource := github.fileSource(names[0])
			if shortcut, ok := ResolveSingleRuleSource(ruleSource); !ok || shortcut != "https://github.com/o/r?path=rules%2Fa.yml&ref=feature%2Fforms&type=blob" {
				t.Fatalf("快捷方式未保留分支和规则路径：%s", shortcut)
			}
		})
	}
}
func TestIncompleteGitHubEnumerationFails(t *testing.T) {
	for _, mode := range []string{"truncated", "cycle", "foreign"} {
		t.Run(mode, func(t *testing.T) {
			g := githubFS{ctx: context.Background(), base: "https://api.github.com/repos/o/r", client: &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
				link := ""
				truncated := mode == "truncated"
				if mode == "cycle" {
					link = "<" + req.URL.String() + `>; rel="next"`
				}
				if mode == "foreign" {
					link = `<https://example.org/unrelated>; rel="next"`
				}
				return mockTree([]gitEntry{}, truncated, link), nil
			})}}
			if err := g.collect("sha", ""); err == nil {
				t.Fatal("accepted incomplete tree")
			}
		})
	}
}
func TestSourceLoadsLocalAndValidatesGroup(t *testing.T) {
	p := filepath.Join(t.TempDir(), "arbitrary.extension")
	for _, bad := range []string{"''", "'   '", "[]", "false", "null"} {
		err := os.WriteFile(p, []byte("id: example\nfunctions: [{id: demo, group: "+bad+", steps: []}]"), 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = LoadSource(context.Background(), p); err == nil || !strings.Contains(err.Error(), "group") {
			t.Fatalf("group %s: %v", bad, err)
		}
	}
	if err := os.WriteFile(p, []byte("id: local\nfunctions: [{id: plain, steps: []}]"), 0600); err != nil {
		t.Fatal(err)
	}
	rules, err := LoadSource(context.Background(), p)
	if err != nil || len(rules) != 1 || rules[0].Functions[0].Group != "" {
		t.Fatalf("local: %v %v", rules, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = LoadSource(ctx, "https://github.com/o/r"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestGitHubSingleFileUsesOneRawRequest(t *testing.T) {
	cases := map[string]string{
		"https://github.com/o/r/blob/main/rule.yml?raw=true#L1":                      "/o/r/main/rule.yml",
		"https://github.com/o/r/blob/feature/forms/rules/a.yml":                      "/o/r/feature/forms/rules/a.yml",
		"https://github.com/o/r/blob/feature%2Fforms/test%20rules/a.yml":             "/o/r/feature%2Fforms/test%20rules/a.yml",
		"https://raw.githubusercontent.com/o/r/refs/heads/feature/forms/rules/a.yml": "/o/r/refs/heads/feature/forms/rules/a.yml",
		"https://raw.githubusercontent.com/o/r/refs/tags/v1/rule.yml":                "/o/r/refs/tags/v1/rule.yml",
		"https://raw.githubusercontent.com/o/r/abcd1234/rule.yml":                    "/o/r/abcd1234/rule.yml",
	}
	for source, want := range cases {
		t.Run(source, func(t *testing.T) {
			count := 0
			client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
				count++
				if req.Method != "GET" || req.URL.Host != "raw.githubusercontent.com" || req.URL.RequestURI() != want {
					return nil, fmt.Errorf("wrong request: %s %s", req.Method, req.URL)
				}
				return mockResponse(200, "id: direct\nfunctions: []", ""), nil
			})}
			rules, err := LoadRules(&githubFS{ctx: context.Background(), client: client}, source)
			if err != nil || count != 1 || len(rules) != 1 || rules[0].ID != "direct" {
				t.Fatalf("rules=%v count=%d err=%v", rules, count, err)
			}
		})
	}
}
func TestGitHubRawSourceValidationAndCancellation(t *testing.T) {
	for _, bad := range []string{"https://raw.githubusercontent.com.evil.example/o/r/main/x", "https://raw.githubusercontent.com/o/r/refs/heads/main", "https://github.com/o/r/blob/main", "https://github.com/o/r/blob/main/%2e%2e/rule", "https://github.com/o%2Fr/blob/main/path", "http://github.com/o/r/blob/main/file", "https://user@github.com/o/r/blob/main/file"} {
		if _, err := parseRepoURL(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
		cancel()
		<-req.Context().Done()
		return nil, req.Context().Err()
	})}
	_, err := loadRules(ctx, &githubFS{ctx: ctx, client: client}, "https://github.com/o/r/blob/main/file")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestGitHubAPIRateLimitMessage(t *testing.T) {
	client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
		r := mockResponse(403, `{"message":"API rate limit exceeded"}`, "")
		r.Header.Set("X-RateLimit-Reset", "1700000000")
		return r, nil
	})}
	_, err := LoadRules(&githubFS{ctx: context.Background(), client: client}, "https://github.com/o/r")
	if err == nil || !strings.Contains(err.Error(), "rate limit") || !strings.Contains(err.Error(), "2023-11-14T22:13:20Z") {
		t.Fatal(err)
	}
}
