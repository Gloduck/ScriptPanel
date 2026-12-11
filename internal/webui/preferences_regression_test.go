package webui

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

func TestPartialSettingsPreserveCommandLineOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "selected.json")
	if err := os.WriteFile(path, []byte(`{"web":{"password":"qa-password"},"lang":"ja","uiLanguage":"zh-CN","logLevel":"warn"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := settings.LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟本次 web 命令传入的规则语言、界面语言和日志等级。
	cfg.Lang, cfg.UILocale, cfg.LogLevel = "en-US", "en", "debug"
	logger := logging.New(io.Discard, "", 0)
	if err := logger.SetLevel(cfg.LogLevel); err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, []string{path + ".yaml"}, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	login := request(t, s, "POST", "/api/login", `{"username":"admin","password":"qa-password"}`, "", nil, 200)
	cookie := login.Result().Cookies()[0]

	request(t, s, "POST", "/api/settings", `{"githubRepository":"owner/new@v2"}`, "", cookie, 200)
	saved := request(t, s, "POST", "/api/settings", `{"ruleDirectory":"local"}`, "", cookie, 200)
	var prefs struct {
		UILanguage, ResolvedUILanguage, Locale, LogLevel string
	}
	if err := json.Unmarshal(saved.Body.Bytes(), &prefs); err != nil {
		t.Fatal(err)
	}
	if prefs.UILanguage != "zh-CN" || prefs.ResolvedUILanguage != "zh" || prefs.Locale != "en" || prefs.LogLevel != "debug" || !logger.Enabled(logging.Debug) {
		t.Fatalf("部分保存覆盖了启动参数或区域语言偏好：%+v", prefs)
	}
	stored, err := settings.LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GitHubRepository != "owner/new@v2" || stored.RuleDirectory != filepath.Join(filepath.Dir(path), "local") ||
		stored.Lang != "ja" || stored.UILanguage != "zh-CN" || stored.LogLevel != "warn" {
		t.Fatal("不相关的编辑丢失，或本次启动参数被写入了配置文件")
	}

	request(t, s, "POST", "/api/settings", `{"uiLanguage":"zh","logLevel":"error"}`, "", cookie, 200)
	live := s.space.Load()
	if live.cfg.Lang != "en-US" || live.cfg.UILocale != "zh" || logger.Enabled(logging.Warn) || !logger.Enabled(logging.Error) ||
		len(live.sources) != 1 || live.sources[0].Label != path+".yaml" {
		t.Fatal("显式修改设置后，界面语言、日志等级或本次命令指定的来源不正确")
	}
}
