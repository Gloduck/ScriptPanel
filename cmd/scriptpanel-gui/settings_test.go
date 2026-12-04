package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

func TestSettingsDialogSaveAndCancel(t *testing.T) {
	base := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
		t.Setenv(key, base)
	}
	userConfig, err := settings.PreferencesPath()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(userConfig, base+string(filepath.Separator)) {
		t.Fatalf("用户配置目录未隔离：%q", userConfig)
	}
	if err := os.MkdirAll(filepath.Dir(userConfig), 0700); err != nil {
		t.Fatal(err)
	}
	const initialConfig = `{"lang":"en","githubToken":"initial-test-token"}`
	if err := os.WriteFile(userConfig, []byte(initialConfig), 0600); err != nil {
		t.Fatal(err)
	}
	settingsDir := filepath.Join(base, "software")
	executable := filepath.Join(settingsDir, "scriptpanel-gui")
	preferenceFile := filepath.Join(settingsDir, "scriptpanel.json")
	cfg, err := settings.LoadForExecutable(executable)
	if err != nil {
		t.Fatal(err)
	}
	logBefore := desktopLog
	desktopLog = logging.New(io.Discard, "", 0)
	t.Cleanup(func() { desktopLog = logBefore })

	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("Settings")
	defer w.Close()
	d := &desktop{window: w, lang: "en", cfg: cfg}
	w.SetContent(d.content())
	w.Resize(fyne.NewSize(720, 440))
	w.Show()
	button := func(root fyne.CanvasObject, name string) *widget.Button {
		t.Helper()
		return requirePickerControl(t, root, func(b *widget.Button) bool { return b.Text == name })
	}
	open := button(w.Content(), "Settings")
	test.Tap(open)
	panel := w.Canvas().Overlays().Top()
	local := requirePickerControl(t, panel, func(e *widget.Entry) bool { return !e.Password && !e.MultiLine })
	test.Tap(button(panel, "Browse…"))
	picker := w.Canvas().Overlays().Top()
	location := pickerPathEntry(t, picker)
	location.SetText(base)
	location.OnSubmitted(base)
	test.Tap(button(picker, "Select this folder"))
	if w.Canvas().Overlays().Top() != panel || local.Text != base {
		t.Fatal("选择目录后未返回设置并带入路径")
	}
	test.Tap(button(panel, "Cancel"))
	if _, err := os.Stat(preferenceFile); !os.IsNotExist(err) || d.cfg.RuleDirectory != "" {
		t.Fatal("取消修改了设置")
	}

	test.Tap(open)
	panel = w.Canvas().Overlays().Top()
	level := requirePickerControl(t, panel, func(s *widget.Select) bool { return slices.Contains(s.Options, "info") })
	if !slices.Equal(level.Options, []string{"debug", "info", "warn", "error", "off"}) || level.Selected != "info" {
		t.Fatalf("日志等级 %v，缺省值 %q", level.Options, level.Selected)
	}
	level.SetSelected("warn")
	proxy := requirePickerControl(t, panel, func(s *widget.Select) bool { return slices.Contains(s.Options, "Main IPv4 (gh-proxy.org)") })
	nodes := []string{"Main IPv4 (gh-proxy.org)", "Optimized IPv4 (v4.gh-proxy.org)", "Optimized IPv4/IPv6 (v6.gh-proxy.org)", "Self-hosted IPv4 (cdn.gh-proxy.org)"}
	if len(proxy.Options) != len(nodes)+1 || proxy.Selected == "" || slices.Contains(nodes, proxy.Selected) {
		t.Fatalf("代理选项或默认值有误：%v，%q", proxy.Options, proxy.Selected)
	}
	for _, node := range nodes {
		if !slices.Contains(proxy.Options, node) {
			t.Fatalf("缺少加速节点 %q", node)
		}
	}
	off := proxy.Selected
	proxy.SetSelected(nodes[0])
	private := requirePickerControl(t, panel, func(c *widget.Check) bool { return true })
	if private.Checked {
		t.Fatal("私有仓库代理不应默认开启")
	}
	private.SetChecked(true)
	proxy.SetSelected(nodes[1])
	if !private.Checked || private.Disabled() {
		t.Fatal("切换节点后应保留私有仓库代理设置")
	}
	proxy.SetSelected(off)
	if private.Checked || !private.Disabled() {
		t.Fatal("关闭代理应取消并禁用私有仓库代理")
	}
	proxy.SetSelected("Self-hosted IPv4 (cdn.gh-proxy.org)")
	if private.Checked || private.Disabled() {
		t.Fatal("重新选择节点后应允许重新授权私有仓库代理")
	}
	private.SetChecked(true)
	token := requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.Password })
	if token.Text != "initial-test-token" {
		t.Fatal("已存令牌未在密码框中回显")
	}
	token.SetText("new-test-token")
	repo := requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.PlaceHolder == d.tr("github.repository_hint") })
	if repo.MultiLine {
		t.Fatal("默认仓库应使用单行输入框")
	}
	repo.SetText("not a repository")
	save := button(panel, "Save")
	test.Tap(save)
	requirePickerControl(t, panel, func(l *widget.Label) bool { return strings.Contains(l.Text, "valid GitHub repository") })
	if w.Canvas().Overlays().Top() != panel || d.cfg.GitHubToken != "initial-test-token" {
		t.Fatal("无效仓库不应提交设置或关闭窗口")
	}

	repo.SetText("org/saved")
	requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.PlaceHolder == "Path to a folder or a rule file" }).SetText(base)
	if err := os.WriteFile(settingsDir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	test.Tap(save)
	if w.Canvas().Overlays().Top() != panel || token.Text != "new-test-token" || d.cfg.GitHubToken != "initial-test-token" {
		t.Fatal("保存失败时应保留未提交的内容")
	}
	if err := os.Remove(settingsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(settingsDir, 0700); err != nil {
		t.Fatal(err)
	}
	test.Tap(save)
	cfg, err = settings.LoadForExecutable(executable)
	if data, err := os.ReadFile(userConfig); err != nil || string(data) != initialConfig {
		t.Fatalf("保存修改了用户配置：%q, %v", data, err)
	}
	if err != nil || w.Canvas().Overlays().Top() != nil || !cfg.GitHubProxyPrivate || !d.cfg.GitHubProxyPrivate || cfg.GitHubProxy != "cdn.gh-proxy.org" || d.cfg.GitHubProxy != cfg.GitHubProxy || cfg.LogLevel != "warn" || cfg.Lang != "en" || cfg.GitHubToken != "new-test-token" || d.cfg.GitHubToken != cfg.GitHubToken || desktopLog.Enabled(logging.Info) || !desktopLog.Enabled(logging.Warn) {
		t.Fatalf("设置没有保存或生效，错误 %v", err)
	}
	if len(d.sourceButtons.Objects) != 2 || len(d.rules) != 0 || d.cancelSource != nil {
		t.Fatal("保存两个来源应仅显示按钮，等用户点击后再加载")
	}
	// 已有默认目录时，仅修改日志等级也应保留当前手动打开的规则。
	d.applyRules([]engine.Rule{{ID: "manual"}})
	p := d.cfg.Preferences
	p.LogLevel = "off"
	if err := d.applyPreferences(p); err != nil || len(d.rules) != 1 || d.rules[0].ID != "manual" || d.cancelSource != nil {
		t.Fatal("修改日志等级覆盖了手动打开的规则")
	}
}

func TestSettingsSavesGitHubRepositoryInEmptyConfig(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "scriptpanel.json")
	if err := os.WriteFile(configFile, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := settings.LoadForExecutable(filepath.Join(dir, "scriptpanel-gui"))
	if err != nil {
		t.Fatal(err)
	}
	logBefore := desktopLog
	desktopLog = logging.New(io.Discard, "", 0)
	t.Cleanup(func() { desktopLog = logBefore })
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("Settings")
	defer w.Close()
	d := &desktop{window: w, lang: "en", cfg: cfg}
	w.SetContent(d.content())
	test.Tap(requirePickerControl(t, w.Content(), func(b *widget.Button) bool { return b.Text == "Settings" }))
	panel := w.Canvas().Overlays().Top()
	repo := requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.PlaceHolder == d.tr("github.repository_hint") })
	repo.SetText("org/saved@feature/Menu")
	test.Tap(requirePickerControl(t, panel, func(b *widget.Button) bool { return b.Text == "Save" }))
	if w.Canvas().Overlays().Top() != nil || d.cfg.GitHubRepository != "org/saved@feature/Menu" {
		t.Fatal("设置窗口未保存 GitHub 仓库")
	}
	data, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["githubRepository"]) != `"org/saved@feature/Menu"` || fields["repository"] != nil {
		t.Fatalf("保存后的 GitHub 仓库键有误：%s", data)
	}
}

func TestOpenSourcesUseConfiguredLocalFolderAndRepository(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("GitHub")
	defer w.Close()
	local := t.TempDir()
	d := &desktop{window: w, lang: "en", browseDir: t.TempDir(), cfg: settings.Config{Preferences: settings.Preferences{
		GitHubToken: "saved-test-token", RuleDirectory: local, GitHubRepository: "org/two@v1.0",
	}}}
	w.SetContent(d.content())
	w.Resize(fyne.NewSize(680, 440))
	w.Show()
	if d.sourceCtx != nil || len(d.rules) != 0 || len(d.sourceButtons.Objects) != 2 {
		t.Fatal("首页应显示两个待选来源")
	}
	test.Tap(requirePickerControl(t, w.Content(), func(b *widget.Button) bool { return b.Text == "Open folder" }))
	picker := w.Canvas().Overlays().Top()
	if pickerPathEntry(t, picker).Text != local {
		t.Fatal("打开目录应定位到设置中的本地路径")
	}
	test.Tap(requirePickerControl(t, picker, func(b *widget.Button) bool { return b.Text == "Cancel" }))
	github := requirePickerControl(t, w.Content(), func(b *widget.Button) bool { return b.Text == "GitHub" })
	if github.Icon == nil || github.Size().Width < github.MinSize().Width {
		t.Fatal("GitHub 按钮应完整显示图标和名称")
	}
	if d.title.Size().Width < fyne.MeasureText(d.title.Text, theme.Size(d.title.SizeName), d.title.TextStyle).Width {
		t.Fatal("窄窗口中工具栏不应挤掉 ScriptPanel 标题")
	}
	test.Tap(github)
	panel := w.Canvas().Overlays().Top()
	repository := requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.PlaceHolder == d.tr("github.repository_hint") })
	token := requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.Password })
	if token.Text != d.cfg.GitHubToken {
		t.Fatal("手动打开仓库时未使用配置的令牌")
	}
	if repository.Text != "org/two@v1.0" {
		t.Fatalf("未填入默认仓库 %q", repository.Text)
	}
	repository.SetText("manual-repo")
	token.SetText("temporary-test-token")
	test.Tap(requirePickerControl(t, panel, func(b *widget.Button) bool { return b.Text == "Cancel" }))
	if d.cfg.GitHubToken != "saved-test-token" || token.Text != "" || d.cancelSource != nil {
		t.Fatal("取消手动打开时仍启动了加载或修改了已存令牌")
	}
}

func TestSettingsChangesLanguageWithoutLosingSelection(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	for _, key := range []string{"LANG", "LC_ALL", "LC_MESSAGES"} {
		t.Setenv(key, "en_US.UTF-8")
	}
	path := filepath.Join(dir, "scriptpanel.json")
	if err := os.WriteFile(path, []byte(`{"lang":"en","uiLanguage":"en","keep":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "scriptpanel-gui")
	cfg, err := settings.LoadForExecutable(exe)
	if err != nil {
		t.Fatal(err)
	}
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	d := &desktop{window: w, cfg: cfg, lang: cfg.Lang, uiLocale: cfg.UILocale, selected: -1}
	w.SetContent(d.content())
	w.Resize(fyne.NewSize(760, 540))
	w.Show()
	tr := map[string]any{"en": "Inspect", "zh": "检查"}
	d.applyRules([]engine.Rule{{ID: "other"}, {ID: "chosen", Description: tr, Functions: []engine.Function{{ID: "f", Title: tr}}}})
	d.toolList.Select(1)
	button := func(root fyne.CanvasObject, text string) *widget.Button {
		t.Helper()
		return requirePickerControl(t, root, func(b *widget.Button) bool { return b.Text == text })
	}
	change := func(open, choice, action string) {
		t.Helper()
		test.Tap(button(w.Content(), open))
		panel := w.Canvas().Overlays().Top()
		language := requirePickerControl(t, panel, func(s *widget.Select) bool {
			return slices.Contains(s.Options, "English") && slices.Contains(s.Options, "简体中文")
		})
		language.SetSelected(choice)
		test.Tap(button(panel, action))
	}
	change("Settings", "简体中文", "Cancel")
	if d.lang != "en" || d.description.Text != "Inspect" {
		t.Fatalf("取消改变了界面语言 %q", d.lang)
	}
	// 显式启动参数在本次窗口优先，用户仍可保存下次启动的偏好。
	d.langOverride = "en"
	change("Settings", "简体中文", "Save")
	button(w.Content(), "Settings")
	if d.cfg.UILanguage != "zh" || d.uiLocale != "en" {
		t.Fatalf("启动参数或已保存偏好失效：%q / %q", d.uiLocale, d.cfg.UILanguage)
	}
	d.langOverride = ""
	change("Settings", "简体中文", "Save")
	if len(d.rules) != 2 || d.selected != 1 || d.description.Text != "Inspect" {
		t.Fatalf("保存后规则选择或语言有误：选中 %d，描述 %q", d.selected, d.description.Text)
	}
	button(d.groups, "Inspect")
	requirePickerControl(t, d.groups, func(l *widget.Label) bool { return l.Text == "默认组" })
	loaded, err := settings.LoadForExecutable(exe)
	if err != nil || loaded.UILanguage != "zh" || loaded.Lang != "en" {
		t.Fatalf("已保存的语言未在重新加载时生效 %q，%v", loaded.Lang, err)
	}
	change("设置", "跟随系统", "保存")
	if i18n.Resolve("") == "zh" {
		button(w.Content(), "设置")
	} else {
		button(w.Content(), "Settings")
	}
	if d.selected != 1 || d.description.Text != "Inspect" {
		t.Fatalf("恢复跟随系统时选择或语言有误：%d，%q", d.selected, d.description.Text)
	}
	data, err := os.ReadFile(path)
	var raw map[string]any
	if err != nil || json.Unmarshal(data, &raw) != nil || raw["keep"] != true || raw["lang"] != "en" || raw["uiLanguage"] != "" {
		t.Fatalf("跟随系统设置未正确保存 %s，%v", data, err)
	}
}
