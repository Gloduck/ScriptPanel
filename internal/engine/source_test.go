package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSourcesKeepsAvailableRulesAndFirstDefinition(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"first", "missing", "second"} {
		path := filepath.Join(dir, name+".yaml")
		if name != "missing" {
			if err := os.WriteFile(path, []byte("id: same\ntitle: "+name+"\nfunctions: []"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		paths = append(paths, path)
	}
	got := LoadSources(context.Background(), paths, "")
	if got.Loaded != 2 || len(got.Issues) != 2 || len(got.Rules) != 1 || got.Rules[0].Title != "first" {
		t.Fatalf("多来源合并结果有误: %+v", got)
	}
}

func TestSourceResolutionPrefersLocalPaths(t *testing.T) {
	base := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(base); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Error(err)
		}
	})
	local := filepath.Join(base, "owner", "project")
	if err := os.MkdirAll(local, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ source, want string }{
		{"owner/project", local},
		{"owner", filepath.Dir(local)},
		{"my-rules", "https://github.com/my-rules"},
		{"org/tools", "https://github.com/org/tools"},
		{"org/tools?ref=main&path=entries/a.yml", "https://github.com/org/tools?ref=main&path=entries/a.yml"},
		{"./org/tools", "./org/tools"},
		{"org/rules.yaml", "https://github.com/org/rules.yaml"},
		{"./files/missing.yaml", "./files/missing.yaml"},
		{"https://github.com/owner/project", "https://github.com/owner/project"},
	} {
		if got := ResolveSource(tc.source); got != tc.want {
			t.Errorf("ResolveSource(%q) = %q, want %q", tc.source, got, tc.want)
		}
	}
}

func TestGitHubInputAcceptsBareAndQualifiedNames(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{" My.rules ", "https://github.com/My.rules"},
		{"octocat/release-tools", "https://github.com/octocat/release-tools"},
		{"https://github.com/o/r/blob/main/demo.yml", "https://github.com/o/r/blob/main/demo.yml"},
		{"o/r?ref=main&path=rules", "https://github.com/o/r?ref=main&path=rules"},
	} {
		got, err := GitHubSource(tc.value)
		if err != nil || got != tc.want {
			t.Errorf("GitHubSource(%q) = %q, %v", tc.value, got, err)
		}
	}
	for _, value := range []string{"", "../tools", "./tools", "/local/tools", "owner/repo/extra", "a\\b", "https://example.org/o/r"} {
		if _, err := GitHubSource(value); err == nil {
			t.Errorf("GitHubSource accepted %q", value)
		}
	}
}
