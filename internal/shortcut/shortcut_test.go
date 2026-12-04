package shortcut

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func fixturePNG(t *testing.T) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 32, 32))
	im.SetRGBA(1, 1, color.RGBA{B: 255, A: 255})
	var data bytes.Buffer
	if err := png.Encode(&data, im); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func fixtureManager(t *testing.T) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	m := &Manager{
		DataDir:         filepath.Join(root, "data"),
		Executable:      filepath.Join(root, "fake scriptpanel-gui.exe"),
		ApplicationsDir: filepath.Join(root, "applications"),
		DesktopDir:      filepath.Join(root, "desktop"),
	}
	for _, dir := range []string{m.DataDir, m.ApplicationsDir, m.DesktopDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(m.Executable, []byte("fake executable"), 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "selected rule.yaml")
	if err := os.WriteFile(source, []byte("id: selected\nfunctions: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return m, source
}

func TestShortcutSaveListAndRemove(t *testing.T) {
	m, source := fixtureManager(t)
	entry, err := m.Save(Entry{Name: "Selected rule", Source: source, RuleID: "selected", Location: Applications}, fixturePNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if entry.ID != entry.Path || entry.Path == "" || filepath.Dir(entry.Path) != m.ApplicationsDir {
		t.Fatalf("快捷方式未保存在隔离的应用目录：%+v", entry)
	}
	if _, err := os.Stat(entry.Path); err != nil {
		t.Fatal(err)
	}
	entries, err := m.List()
	if err != nil || len(entries) != 1 || entries[0].ID != entry.ID || entries[0].Source != source || entries[0].Name != entry.Name {
		t.Fatalf("列出的快捷方式：%+v，%v", entries, err)
	}
	links, err := nativeLinks(m.ApplicationsDir, true)
	if err != nil || len(links) != 1 || !slices.Equal(links[0].Args, []string{"--single-window", "--rules", source}) {
		t.Fatalf("原生入口未使用真实来源及单窗口参数：%+v，%v", links, err)
	}
	if err := m.Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(entry.Path); !os.IsNotExist(err) {
		t.Fatalf("删除后快捷方式仍存在：%v", err)
	}
	entries, err = m.List()
	if err != nil || len(entries) != 0 {
		t.Fatalf("删除后仍列出快捷方式：%+v，%v", entries, err)
	}
}

func TestNewRuleCannotReplaceMainShortcut(t *testing.T) {
	m, source := fixtureManager(t)
	main, err := m.Save(Entry{Kind: Main, Name: "ScriptPanel", Location: Desktop}, fixturePNG(t))
	if err != nil {
		t.Fatal(err)
	}
	file := main.Path
	if runtime.GOOS == "darwin" {
		file = filepath.Join(main.Path, "Contents", "Info.plist")
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	rule := Entry{Kind: Rule, Name: main.Name, Source: source, Location: Desktop}
	if _, err := m.Save(rule, fixturePNG(t)); err == nil {
		t.Fatal("不应覆盖同名的主程序快捷方式")
	}
	rule.Name = "Independent rule"
	rule.ID = main.ID
	if _, err := m.Save(rule, fixturePNG(t)); err == nil {
		t.Fatal("不应把现有主程序快捷方式改成规则或移除原入口")
	}
	rule.ID = ""
	created, err := m.Save(rule, fixturePNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(created.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, before) {
		t.Fatalf("新增或删除规则改变了原主程序入口：%v", err)
	}
	if got, err := m.Lookup(main.ID); err != nil || got.Kind != Main || got.Source != "" || len(got.original.Args) != 0 {
		t.Fatalf("不带参数的主程序入口失效：%+v, %v", got, err)
	}
}

func TestHandmadeEntryArgumentsSurviveEditing(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		args         []string
		kind, source string
	}{
		{[]string{"--lang", "en"}, Main, ""},
		{[]string{"--rules", root, "--lang", "zh"}, Main, ""},
		{[]string{"--rules", "https://github.com/owner/repo"}, Main, ""},
		{[]string{"--rules=owner/repo?path=one.yaml", "--lang", "en"}, Rule, "owner/repo?path=one.yaml"},
		{[]string{"--rules", "absent.yaml"}, Rule, filepath.Join(root, "absent.yaml")},
		{[]string{"--single-window", "--lang", "en"}, Rule, ""},
	} {
		link := nativeLink{WorkDir: root, Args: tc.args}
		kind, source := launchKind(link)
		if kind != tc.kind || source != tc.source {
			t.Errorf("参数 %q 的来源为 %q (%s)，期望 %q (%s)", tc.args, source, kind, tc.source, tc.kind)
		}
		old := Entry{ID: "one", Kind: kind, Source: source, original: link}
		if args := launchArgs(old, old); !slices.Equal(args, tc.args) {
			t.Errorf("未改动来源时，原参数 %q 变为 %q", tc.args, args)
		}
	}
	old := Entry{ID: "one", Kind: Rule, Source: "old.yaml", original: nativeLink{Args: []string{"--lang", "en", "-rules=old.yaml"}}}
	if args := launchArgs(old, Entry{Kind: Rule, Source: "new.yaml"}); !slices.Equal(args, []string{"--lang", "en", "-rules=new.yaml"}) {
		t.Errorf("修改手建入口的规则时应保留原有全窗口模式：%q", args)
	}
}

func TestShortcutListAndRemoveRespectExternalChanges(t *testing.T) {
	m, source := fixtureManager(t)
	save := func(name string) Entry {
		t.Helper()
		entry, err := m.Save(Entry{Name: name, Source: source, RuleID: "selected", Location: Desktop}, fixturePNG(t))
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(entry.Path) != m.DesktopDir {
			t.Fatalf("快捷方式不在隔离桌面：%+v", entry)
		}
		return entry
	}
	deleted := save("Manual deletion")
	if err := os.RemoveAll(deleted.Path); err != nil {
		t.Fatal(err)
	}
	if entries, err := m.List(); err != nil || len(entries) != 0 {
		t.Fatalf("仍列出已手动删除的入口：%+v，%v", entries, err)
	}
	replaced := save("External replacement")
	if err := os.RemoveAll(replaced.Path); err != nil {
		t.Fatal(err)
	}
	const external = "unmanaged existing file"
	if err := os.WriteFile(replaced.Path, []byte(external), 0600); err != nil {
		t.Fatal(err)
	}
	_ = m.Remove(replaced.ID)
	if got, err := os.ReadFile(replaced.Path); err != nil || string(got) != external {
		t.Fatalf("删除设置修改了不归本软件管理的文件：%q，%v", got, err)
	}
}

func TestLoadIconHTTPSInlineSVGAndICO(t *testing.T) {
	pngData := fixturePNG(t)
	// ICO 头和一个嵌入 PNG 的 32×32 条目。
	ico := make([]byte, 22)
	ico[2], ico[4], ico[6], ico[7], ico[10], ico[12] = 1, 1, 32, 32, 1, 32
	binary.LittleEndian.PutUint32(ico[14:18], uint32(len(pngData)))
	binary.LittleEndian.PutUint32(ico[18:22], 22)
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32"><rect width="32" height="32" fill="#00f"/></svg>`
	images := map[string][]byte{"/fixture.svg": []byte(svg), "/fixture.ico": append(ico, pngData...)}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if value := r.Header.Get("Authorization"); value != "" {
			t.Error("图标请求携带了授权头")
		}
		body, exists := images[r.URL.Path]
		if !exists {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = old })
	t.Setenv("GH_TOKEN", "fixture-token-should-not-be-used")

	for name, spec := range map[string]string{
		"https-svg": srv.URL + "/fixture.svg",
		"https-ico": srv.URL + "/fixture.ico",
		"inline":    svg,
	} {
		t.Run(name, func(t *testing.T) {
			data, err := LoadIcon(context.Background(), spec)
			if err != nil {
				t.Fatal(err)
			}
			config, err := png.DecodeConfig(bytes.NewReader(data))
			if err != nil || config.Width <= 0 || config.Width != config.Height {
				t.Fatalf("无法从图标加载方形 PNG：%+v，%v", config, err)
			}
		})
	}
}

func TestShortcutListsManuallyCreatedLinuxEntries(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("使用 Linux 原生 .desktop 格式")
	}
	m, source := fixtureManager(t)
	write := func(name, executable, args string) string {
		t.Helper()
		path := filepath.Join(m.DesktopDir, name+".desktop")
		data := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nExec=%q %s --rules %q\n", name, executable, args, source)
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	one := write("manual-single", m.Executable, "--single-window")
	two := write("manual-full", m.Executable, "")
	foreign := write("foreign", filepath.Join(filepath.Dir(m.Executable), "another-app"), "--single-window")
	entries, err := m.List()
	if err != nil || len(entries) != 2 {
		t.Fatalf("扫描结果包含外部程序或漏掉手工入口：%+v，%v", entries, err)
	}
	found := map[string]bool{}
	for _, entry := range entries {
		if entry.ID != entry.Path || entry.Source != source {
			t.Fatalf("错误的原生快捷方式：%+v", entry)
		}
		found[entry.Path] = true
	}
	if !found[one] || !found[two] {
		t.Fatalf("找不到 --single-window 或全窗入口：%+v", entries)
	}
	if err := m.Remove(one); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(one); !os.IsNotExist(err) {
		t.Fatal("手工入口未删除")
	}
	_ = m.Remove(foreign)
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("外部程序的快捷方式被移除")
	}
}
