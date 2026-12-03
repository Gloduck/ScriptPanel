package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigSourcesRelativeToConfigDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scriptpanel.json")
	t.Setenv("LANG", "en")
	for _, tc := range []struct{ data, source, lang string }{
		{`{"ruleDirectory":"规则/java","lang":"zh"}`, filepath.Join(filepath.Dir(path), "规则", "java"), "zh"},
		{`{"githubRepository":"https://github.com/example/tools"}`, "https://github.com/example/tools", "en"},
		{`{"githubRepository":"example/tools"}`, "https://github.com/example/tools", "en"},
		{`{"githubRepository":"my-rules"}`, "https://github.com/my-rules", "en"},
		{`{"ruleDirectory":"tools/local"}`, filepath.Join(filepath.Dir(path), "tools", "local"), "en"},
		{`{"ruleDirectory":"./tools/missing"}`, filepath.Join(filepath.Dir(path), "tools", "missing"), "en"},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadFrom(path)
		sources := got.Sources()
		if err != nil || len(sources) != 1 || sources[0] != tc.source || got.Lang != tc.lang {
			t.Fatalf("LoadFrom() = %+v, %v", got, err)
		}
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFrom(path); err == nil {
		t.Fatal("损坏的配置未报告错误")
	}
}

func TestNoImplicitRuleSource(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "测试规则"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "scriptpanel.json")
	for _, data := range []string{"{}", `{"ruleDirectory":"","githubRepository":""}`, `{"rules":"legacy-scripts"}`, `{"repository":"org/old"}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadFrom(path)
		if sources := cfg.Sources(); err != nil || len(sources) != 0 {
			t.Fatalf("配置 %q 应从空规则列表启动，实际为 %q, %v", data, sources, err)
		}
	}
}
