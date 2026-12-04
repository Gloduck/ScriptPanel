package settings

import (
	"encoding/json"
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

func TestConfigSelectionDoesNotMerge(t *testing.T) {
	user := privateTestPath(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "scriptpanel")
	sidecar := filepath.Join(dir, "scriptpanel.json")
	t.Setenv("LANG", "en")
	if err := os.MkdirAll(filepath.Dir(user), 0700); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, user, `{"ruleDirectory":"./user","lang":"fr","logLevel":"warn","githubRepository":"org/user"}`)
	writeTestConfig(t, filepath.Join(filepath.Dir(user), "settings.json"), "{")
	read := func() Config {
		t.Helper()
		cfg, err := LoadForExecutable(exe)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if cfg := read(); cfg.Lang != "fr" || cfg.LogLevel != "warn" ||
		!slices.Equal(cfg.Sources(), []string{filepath.Join(filepath.Dir(user), "user"), "https://github.com/org/user"}) {
		t.Fatalf("缺少软件配置时得到 %+v", cfg)
	}
	writeTestConfig(t, sidecar, `{"ruleDirectory":"./bundled"}`)
	if cfg := read(); cfg.Lang != "en" || cfg.LogLevel != "info" ||
		!slices.Equal(cfg.Sources(), []string{filepath.Join(dir, "bundled")}) {
		t.Fatalf("软件配置混入用户字段：%+v", cfg)
	}
	writeTestConfig(t, sidecar, "{")
	if _, err := LoadForExecutable(exe); err == nil || !strings.Contains(err.Error(), sidecar) {
		t.Fatalf("损坏的软件配置应失败，返回 %v", err)
	}
	explicit := filepath.Join(t.TempDir(), "chosen.json")
	writeTestConfig(t, explicit, `{"lang":"ja"}`)
	if cfg, err := LoadFrom(explicit); err != nil || cfg.Lang != "ja" || len(cfg.Sources()) != 0 {
		t.Fatalf("显式配置受到默认配置影响：%+v, %v", cfg, err)
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, user, "{")
	if _, err := LoadForExecutable(exe); err == nil || !strings.Contains(err.Error(), user) {
		t.Fatalf("损坏的用户配置应失败，返回 %v", err)
	}
	if err := os.Remove(user); err != nil {
		t.Fatal(err)
	}
	if cfg := read(); cfg.Lang != "en" || cfg.LogLevel != "info" || len(cfg.Sources()) != 0 {
		t.Fatalf("缺少新配置时得到 %+v", cfg)
	}
}

func TestSavePreferencesTargetsSoftwareConfig(t *testing.T) {
	user := privateTestPath(t)
	software := t.TempDir()
	exe := filepath.Join(software, "scriptpanel")
	sidecar := filepath.Join(software, "scriptpanel.json")
	const initial = `{"lang":"fr","ruleDirectory":"./rules","githubToken":"before"}`
	if err := os.MkdirAll(filepath.Dir(user), 0700); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, user, initial)
	cfg, err := LoadForExecutable(exe)
	if err != nil {
		t.Fatal(err)
	}
	prefs := cfg.Preferences
	prefs.LogLevel = " WARN "
	prefs.GitHubRepository = " owner/repo "
	prefs.GitHubToken = "synthetic-personal-token"
	saved, err := cfg.SavePreferences(prefs)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Lang != "fr" || saved.LogLevel != "warn" || saved.GitHubToken != prefs.GitHubToken ||
		saved.RuleDirectory != filepath.Join(filepath.Dir(user), "rules") || saved.GitHubRepository != "owner/repo" {
		t.Fatalf("保存后有效设置有误：%+v", saved)
	}
	loaded, err := LoadForExecutable(exe)
	if err != nil || loaded.Lang != saved.Lang || loaded.Preferences != saved.Preferences {
		t.Fatalf("重新加载结果与保存结果不一致：%+v, %v", loaded, err)
	}
	if data, err := os.ReadFile(user); err != nil || string(data) != initial {
		t.Fatalf("用户配置未保留：%q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(sidecar)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("软件旁配置未以 0600 权限保存：%v, %v", info, err)
		}
	}
	old, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(old, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["githubRepository"]) != `"owner/repo"` || fields["repository"] != nil {
		t.Fatalf("软件旁配置的 GitHub 仓库键有误：%s", old)
	}
	for _, invalid := range []Preferences{
		{LogLevel: prefs.GitHubToken},
		{GitHubRepository: "https://user:" + prefs.GitHubToken + "@github.com/o/r"},
	} {
		_, err := saved.SavePreferences(invalid)
		if err == nil || strings.Contains(err.Error(), prefs.GitHubToken) {
			t.Fatal("非法设置未被安全拒绝")
		}
	}
	if current, err := os.ReadFile(sidecar); err != nil || string(current) != string(old) {
		t.Fatal("保存失败后原软件配置有变化")
	}
}

func TestSaveLogLevelPreservesSoftwareConfigFields(t *testing.T) {
	privateTestPath(t)
	t.Setenv("LANG", "fr")
	root := t.TempDir()
	exe := filepath.Join(root, "scriptpanel")
	path := filepath.Join(root, "scriptpanel.json")
	writeTestConfig(t, path, `{"ruleDirectory":"./rules","future":{"enabled":true}}`)
	cfg, err := LoadForExecutable(exe)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Lang != "fr" || cfg.RuleDirectory != filepath.Join(root, "rules") {
		t.Fatalf("保存前的有效配置有误：语言 %q，目录 %q", cfg.Lang, cfg.RuleDirectory)
	}
	prefs := cfg.Preferences
	prefs.LogLevel = "warn"
	if _, err := cfg.SavePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]json.RawMessage
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	var future struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(saved["future"], &future); err != nil || !future.Enabled ||
		string(saved["ruleDirectory"]) != `"./rules"` || string(saved["logLevel"]) != `"warn"` {
		t.Fatalf("保存日志等级改动了相对路径或扩展字段：%s，错误 %v", data, err)
	}
	if _, persisted := saved["lang"]; persisted {
		t.Fatalf("环境推导的语言被写入配置：%s", data)
	}
	t.Setenv("LANG", "zh")
	if got, err := LoadForExecutable(exe); err != nil || got.Lang != "zh" {
		t.Fatalf("修改 LANG 后语言应随环境改变：%q，错误 %v", got.Lang, err)
	}
}

func TestSaveGitHubRepositoryRemovesLegacyKey(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "scriptpanel")
	path := filepath.Join(root, "scriptpanel.json")
	writeTestConfig(t, path, `{"repository":"org/old","RePoSiToRy":"org/older","future":{"enabled":true}}`)
	cfg, err := LoadForExecutable(exe)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHubRepository != "" {
		t.Fatalf("旧键不应提供 GitHub 仓库：%q", cfg.GitHubRepository)
	}
	prefs := cfg.Preferences
	prefs.GitHubRepository = "org/current"
	if _, err := cfg.SavePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]json.RawMessage
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	var future struct {
		Enabled bool `json:"enabled"`
	}
	for key := range saved {
		if strings.EqualFold(key, "repository") {
			t.Fatalf("保存后仍有旧仓库键 %q：%s", key, data)
		}
	}
	if err := json.Unmarshal(saved["future"], &future); err != nil || !future.Enabled ||
		string(saved["githubRepository"]) != `"org/current"` {
		t.Fatalf("新仓库键或无关字段有误：%s，错误 %v", data, err)
	}
}

func TestSidecarPathOutsideMacBundle(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "ScriptPanel.app")
	inside := filepath.Join(app, "Contents", "MacOS", "scriptpanel-gui")
	if got, want := sidecarPath(inside, "darwin"), filepath.Join(root, "scriptpanel.json"); got != want {
		t.Fatalf("macOS 应用包配置位置 = %q，期望 %q", got, want)
	}
	standalone := filepath.Join(root, "bin", "scriptpanel")
	if got, want := sidecarPath(standalone, "darwin"), filepath.Join(filepath.Dir(standalone), "scriptpanel.json"); got != want {
		t.Fatalf("macOS 单独程序配置位置 = %q，期望 %q", got, want)
	}
	if got, want := sidecarPath(inside, "linux"), filepath.Join(filepath.Dir(inside), "scriptpanel.json"); got != want {
		t.Fatalf("其他平台应按程序目录取配置：%q，期望 %q", got, want)
	}
}

func TestLegacySourceFieldsCannotOverrideCurrentSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scriptpanel.json")
	writeTestConfig(t, path, `{"rules":"./obsolete","repositories":["org/old","org/another"]}`)
	cfg, err := LoadFrom(path)
	if err != nil || len(cfg.Sources()) != 0 {
		t.Fatalf("仅设置旧字段时来源为 %v，错误 %v", cfg.Sources(), err)
	}
	writeTestConfig(t, path, `{"rules":"./obsolete","repositories":["org/old"],"repository":"org/old","ruleDirectory":"./local","githubRepository":"org/current"}`)
	cfg, err = LoadFrom(path)
	want := []string{filepath.Join(filepath.Dir(path), "local"), "https://github.com/org/current"}
	if err != nil || !slices.Equal(cfg.Sources(), want) {
		t.Fatalf("旧字段覆盖了配置的规则来源：%q, %v", cfg.Sources(), err)
	}
}

func writeTestConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubProxyPreference(t *testing.T) {
	privateTestPath(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "scriptpanel")
	path := filepath.Join(dir, "scriptpanel.json")
	for _, input := range []string{"https://v4.gh-proxy.org/", "v4.gh-proxy.org"} {
		if err := os.WriteFile(path, []byte(`{"githubProxy":"`+input+`","extra":true}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadForExecutable(exe)
		if err != nil || cfg.GitHubProxy != "v4.gh-proxy.org" {
			t.Fatalf("加载代理 %q：%q，%v", input, cfg.GitHubProxy, err)
		}
		p := cfg.Preferences
		p.GitHubProxy = "https://unlisted.example"
		if _, err := cfg.SavePreferences(p); err == nil {
			t.Fatal("保存了未列出的代理")
		}
		p.GitHubProxy = ""
		if _, err := cfg.SavePreferences(p); err != nil {
			t.Fatal(err)
		}
		cfg, err = LoadForExecutable(exe)
		if err != nil || cfg.GitHubProxy != "" {
			t.Fatalf("未保存直连设置 %v", err)
		}
		data, err := os.ReadFile(path)
		var fields map[string]json.RawMessage
		if err != nil || json.Unmarshal(data, &fields) != nil || string(fields["extra"]) != "true" {
			t.Fatal("代理保存覆盖了其他配置")
		}
	}
}
