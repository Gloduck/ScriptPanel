package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func privateTestPath(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("AppData", root)
	case "darwin", "ios":
		t.Setenv("HOME", root)
	default:
		t.Setenv("XDG_CONFIG_HOME", root)
	}
	path, err := PreferencesPath()
	if err != nil || !filepath.IsAbs(path) || !strings.HasPrefix(path, root+string(filepath.Separator)) {
		t.Fatalf("个人配置未隔离: %q, %v", path, err)
	}
	return path
}

func TestPreferencesMergeAndExplicitConfigIsolation(t *testing.T) {
	path := privateTestPath(t)
	sidecar := filepath.Join(t.TempDir(), "scriptpanel.json")
	data := `{"ruleDirectory":"./bundled","lang":"fr","logLevel":"debug","repository":"org/tools"}`
	if err := os.WriteFile(sidecar, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	base := filepath.Dir(sidecar)
	readMerged := func() Config {
		t.Helper()
		cfg, err := loadFiles(true, sidecar, path)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	defaults := []string{filepath.Join(base, "bundled"), "https://github.com/org/tools"}
	if cfg := readMerged(); cfg.Lang != "fr" || cfg.LogLevel != "debug" || !slices.Equal(cfg.Sources(), defaults) {
		t.Fatal("发行配置的语言、日志等级或规则来源丢失")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"logLevel":"warn"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if cfg := readMerged(); cfg.LogLevel != "warn" || !slices.Equal(cfg.Sources(), defaults) {
		t.Fatal("缺省的个人字段未沿用发行配置")
	}
	p := Preferences{
		LogLevel: " ERROR ", RuleDirectory: "personal", GitHubToken: "test-prefs-only",
		Repository: " org/other?path=rules ",
	}
	if err := SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(filepath.Dir(path), "personal"), "https://github.com/org/other?path=rules"}
	if cfg := readMerged(); cfg.GitHubToken != p.GitHubToken || cfg.LogLevel != "error" || cfg.Lang != "fr" || !slices.Equal(cfg.Sources(), want) {
		t.Fatal("合并后的来源、令牌或语言不符合预期")
	}
	explicit, err := LoadFrom(sidecar)
	if err != nil || explicit.GitHubToken != "" || !slices.Equal(explicit.Sources(), defaults) {
		t.Fatal("显式配置受到个人偏好影响")
	}
	if err := SavePreferences(Preferences{}); err != nil {
		t.Fatal(err)
	}
	if cfg := readMerged(); cfg.LogLevel != "info" || cfg.GitHubToken != "" || len(cfg.Sources()) != 0 {
		t.Fatal("清空目录、仓库和令牌后仍沿用了旧配置")
	}
	if unchanged, err := os.ReadFile(sidecar); err != nil || string(unchanged) != data {
		t.Fatal("保存个人偏好修改了发行配置")
	}
}

func TestPrivatePreferencesWritesAndValidation(t *testing.T) {
	path := privateTestPath(t)
	p := Preferences{GitHubToken: "synthetic-personal-token", Repository: "owner/repo"}
	if err := SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{filepath.Dir(path): 0700, path: 0600} {
			info, err := os.Stat(name)
			if err != nil || info.Mode().Perm() != want {
				t.Fatalf("个人设置未以 %o 权限保存", want)
			}
		}
	}
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(old), `"repositories"`) || !strings.Contains(string(old), `"repository": "owner/repo"`) {
		t.Fatal("保存的配置应只包含单个仓库字段")
	}
	for _, invalid := range []Preferences{
		{LogLevel: p.GitHubToken},
		{Repository: "https://user:" + p.GitHubToken + "@github.com/o/r"},
	} {
		err := SavePreferences(invalid)
		if err == nil || strings.Contains(err.Error(), p.GitHubToken) {
			t.Fatal("非法设置未被安全拒绝")
		}
	}
	current, err := os.ReadFile(path)
	if err != nil || string(current) != string(old) {
		t.Fatal("保存失败后原始偏好有变化")
	}
}

func TestPreferencesDirectoryRelativeToDeclaringFile(t *testing.T) {
	path := privateTestPath(t)
	sidecar := filepath.Join(t.TempDir(), "scriptpanel.json")
	if err := os.WriteFile(sidecar, []byte(`{"ruleDirectory":"bundled"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadFiles(true, sidecar, path)
	if err != nil || cfg.RuleDirectory != filepath.Join(filepath.Dir(sidecar), "bundled") || cfg.LogLevel != "info" {
		t.Fatal("发行配置目录解析或默认日志等级错误")
	}
}

func TestLegacySourceFieldsCannotOverrideCurrentSources(t *testing.T) {
	sidecar := filepath.Join(t.TempDir(), "scriptpanel.json")
	path := privateTestPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"rules":"./obsolete","repositories":["org/old","org/another"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFrom(path)
	if err != nil || len(cfg.Sources()) != 0 {
		t.Fatalf("仅设置旧字段时来源为 %v，错误 %v", cfg.Sources(), err)
	}
	if err := os.WriteFile(sidecar, []byte(`{"ruleDirectory":"./local","repository":"org/current"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadFiles(true, sidecar, path)
	want := []string{filepath.Join(filepath.Dir(sidecar), "local"), "https://github.com/org/current"}
	if err != nil || !slices.Equal(cfg.Sources(), want) {
		t.Fatalf("旧字段覆盖了配置的规则来源：%q, %v", cfg.Sources(), err)
	}
}
