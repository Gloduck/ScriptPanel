package engine

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scriptpanel/internal/testutil"
)

type githubTransport func(*http.Request) (*http.Response, error)

func (f githubTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func mockResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestGitHubRepositoryDownloadsOneFreshArchivePerLoad(t *testing.T) {
	const source = "https://github.com/owner/project"
	calls := 0
	mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != "https://codeload.github.com/owner/project/tar.gz/HEAD" || req.Header.Get("Authorization") != "" {
			t.Fatalf("意外请求 %v", req)
		}
		calls++
		files := []testutil.ArchiveFile{{Name: "ignore.txt", Body: "not YAML"}, {Name: "linked.yml", Type: tar.TypeSymlink}}
		for i := 0; i < 1100; i++ {
			id := fmt.Sprintf("version%d-item%04d", calls, i)
			files = append(files, testutil.ArchiveFile{Name: fmt.Sprintf("rules/%04d.YML", i), Body: "id: " + id + "\nfunctions: []"})
		}
		return mockResponse(200, testutil.GitHubArchive(files...)), nil
	})
	for iteration := 1; iteration <= 2; iteration++ {
		rules, err := (GitHubAccess{}).LoadSource(context.Background(), source)
		if err != nil || calls != iteration || len(rules) != 1100 {
			t.Fatalf("加载 %d：规则 %d 项，请求 %d 次，错误 %v", iteration, len(rules), calls, err)
		}
		for i, rule := range rules {
			want := fmt.Sprintf("version%d-item%04d", iteration, i)
			if rule.ID != want {
				t.Fatalf("规则 %d = %q，期望 %q", i, rule.ID, want)
			}
		}
	}
}

func TestGitHubDirectoryArchivePreservesSource(t *testing.T) {
	for _, tc := range []struct{ source, ref string }{
		{"https://github.com/o/r.git?ref=feature%2Fforms&path=rules", "feature/forms"},
		{"o/r@v2.1?path=rules", "v2.1"},
		{"https://github.com/o/r/tree/main/rules", "main"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			calls := 0
			mockProxyTransport(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != "https://codeload.github.com/o/r/tar.gz/"+tc.ref {
					return nil, fmt.Errorf("意外请求 %s", req.URL)
				}
				calls++
				return mockResponse(200, testutil.GitHubArchive(testutil.ArchiveFile{Name: "rules/nested/a.yml", Body: "id: kept\nfunctions: []"}, testutil.ArchiveFile{Name: "rules-extra/b.yml", Body: "broken!"})), nil
			})
			rules, err := (GitHubAccess{}).LoadSource(context.Background(), tc.source)
			if err != nil || len(rules) != 1 || calls != 1 || rules[0].ID != "kept" {
				t.Fatalf("rules=%v calls=%d err=%v", rules, calls, err)
			}
			u, err := url.Parse(rules[0].Source)
			if err != nil || u.Query().Get("ref") != tc.ref || u.Query().Get("path") != "rules/nested/a.yml" || !IsSingleRuleSource(u.String()) {
				t.Fatalf("单文件来源 %v (%v)", u, err)
			}
		})
	}
}

func TestGitHubInvalidArchiveFails(t *testing.T) {
	full := testutil.GitHubArchive(testutil.ArchiveFile{Name: "valid.yml", Body: "id: partial\nfunctions: []"})
	badCRC := []byte(full)
	badCRC[len(badCRC)-8] ^= 0xff
	for _, body := range []string{"invalid", full[:len(full)/2], string(badCRC)} {
		mockProxyTransport(t, func(*http.Request) (*http.Response, error) { return mockResponse(200, body), nil })
		rules, err := (GitHubAccess{}).LoadSource(context.Background(), "o/r")
		if err == nil || len(rules) != 0 {
			t.Fatalf("接受了损坏的归档：%v %v", rules, err)
		}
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
		"https://github.com/o/r?path=folder%2Fa.yaml&type=blob":                      "/o/r/HEAD/folder/a.yaml",
		"o/r@v1?path=folder%2Fa.YML":                                                 "/o/r/v1/folder/a.YML",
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
				return mockResponse(200, "id: direct\nfunctions: []"), nil
			})}
			rules, err := (&githubFS{ctx: context.Background(), client: client}).load(ResolveSource(source))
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
	_, err := (&githubFS{ctx: ctx, client: client}).load("https://github.com/o/r/blob/main/file")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestGitHubAPIRateLimitMessage(t *testing.T) {
	client := &http.Client{Transport: githubTransport(func(req *http.Request) (*http.Response, error) {
		r := mockResponse(403, `{"message":"API rate limit exceeded"}`)
		r.Header.Set("X-RateLimit-Reset", "1700000000")
		return r, nil
	})}
	_, err := (&githubFS{ctx: context.Background(), client: client}).load("https://github.com/o/r")
	if err == nil || !strings.Contains(err.Error(), "rate limit") || !strings.Contains(err.Error(), "2023-11-14T22:13:20Z") {
		t.Fatal(err)
	}
}
