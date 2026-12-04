package engine

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
	if err := os.WriteFile("project@v1.yml", nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ source, want string }{
		{"owner/project", local},
		{"project@v1.yml", filepath.Join(base, "project@v1.yml")},
		{"project@v2.yml", "https://github.com/project?ref=v2.yml"},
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
		{"o/r@Feature/菜单+100%#1&x", "https://github.com/o/r?ref=Feature%2F%E8%8F%9C%E5%8D%95%2B100%25%231%26x"},
		{"r@v1.2.0", "https://github.com/r?ref=v1.2.0"},
		{"o/r@feature@home?path=rules%2Fdemo.yml", "https://github.com/o/r?path=rules%2Fdemo.yml&ref=feature%40home"},
		{"o/r?ref=feature%2Ftest", "https://github.com/o/r?ref=feature%2Ftest"},
		{"https://github.com/o/r/tree/main@work", "https://github.com/o/r/tree/main@work"},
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
	for _, value := range []string{"r@", "o/r@bad ref", "o/r@a//b", "o/r@v1?ref=main", "o/r@v1?GH_TOKEN=test-secret", "o/r@?token=test-secret"} {
		if _, err := GitHubSource(value); err == nil {
			t.Errorf("GitHubSource accepted %q", value)
		}
		_, err := LoadSource(context.Background(), value)
		if err == nil || strings.Contains(DiagnosticText(err), "test-secret") {
			t.Errorf("无效 GitHub 简写未返回脱敏错误：%v", err)
		}
	}
}

func TestExplicitLocalYAMLSourceLoadsOnlySelectedFile(t *testing.T) {
	dir := t.TempDir()
	selected := filepath.Join(dir, "chosen.yml")
	if err := os.WriteFile(selected, []byte("id: chosen\nfunctions: []"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.yaml"), []byte("!invalid rule"), 0600); err != nil {
		t.Fatal(err)
	}
	result := LoadSources(context.Background(), []string{selected}, "")
	if result.Loaded != 1 || len(result.Issues) != 0 || len(result.Rules) != 1 || result.Rules[0].ID != "chosen" || result.Rules[0].Source != selected || !IsSingleRuleSource(selected) || IsSingleRuleSource(dir) {
		t.Fatalf("单文件来源读取了其他文件或未载入：%+v", result)
	}
}

func TestSingleRuleSourceRecognizesRemoteFileLocators(t *testing.T) {
	for _, tc := range []struct {
		source string
		single bool
	}{
		{"https://github.com/o/r/blob/main/rules/tool.yaml", true},
		{"https://raw.githubusercontent.com/o/r/main/rules/tool.yml", true},
		{"https://github.com/o/r?ref=feature%2Fmenu&path=rules%2Ftool.yaml", true},
		{"https://github.com/o/r/tree/main/rules", false},
		{"https://github.com/o/r/blob/main/README.md", false},
		{"https://raw.githubusercontent.com/o/r/main/README.md", false},
		{"https://github.com/o/r?path=rules", false},
		{"https://github.com/o/r", false},
	} {
		if got := IsSingleRuleSource(tc.source); got != tc.single {
			t.Errorf("IsSingleRuleSource(%q) = %t，期望 %t", tc.source, got, tc.single)
		}
	}
}

func TestRuleIconIsOptionalString(t *testing.T) {
	for _, tc := range []struct {
		field, want string
		good        bool
	}{
		{"", "", true},
		{"icon: ''\n", "", true},
		{"icon: https://example.org/icon.png\n", "https://example.org/icon.png", true},
		{"icon: '<svg/>'\n", "<svg/>", true},
		{"icon: null\n", "", false},
		{"icon: 42\n", "", false},
		{"icon: {path: icon.png}\n", "", false},
	} {
		rule, err := ParseRule([]byte("id: icon\nfunctions: []\n" + tc.field))
		if (err == nil) != tc.good || (tc.good && rule.Icon != tc.want) {
			t.Errorf("图标字段 %q：读取得到 %q，错误 %v", tc.field, rule.Icon, err)
		}
	}
}

func TestResolveSingleRuleSourcePinsRemoteYAMLKind(t *testing.T) {
	const source = "acme/repo@feature/a?path=dir.yaml"
	resolved, ok := ResolveSingleRuleSource(source)
	uri, err := url.Parse(resolved)
	if !ok || err != nil || uri.Host != "github.com" || uri.Path != "/acme/repo" ||
		uri.Query().Get("ref") != "feature/a" || uri.Query().Get("path") != "dir.yaml" ||
		uri.Query().Get("type") != "blob" {
		t.Fatalf("单文件解析没有固定条目类型：%q，%t，%v", resolved, ok, err)
	}
}
