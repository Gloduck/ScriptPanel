package shortcut

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWindowsLinksReadGeneratedAndHandmadeEntries(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "中文 子目录")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	target, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(root, "规则 入口.lnk")
	expectedArgs := []string{"--single-window", "--rules", `相对目录\周报 & 汇总.yaml`}
	link := nativeLink{Target: target, Args: expectedArgs, WorkDir: sub, RuleID: "检查", Icon: filepath.Join(root, "每日,汇总.ico")}
	if err := writeNative(own, link, nil); err != nil {
		t.Fatal(err)
	}
	// 手建的链接只包含标准 Windows 快捷方式字段，没有 ScriptPanel 标识。
	const handmade = `
$link = $shell.CreateShortcut($data.Path)
$link.TargetPath = $data.Target
$link.WorkingDirectory = $data.WorkDir
$link.Arguments = '--rules "本地 文件.yml" --single-window'
$link.Description = '普通手动快捷方式'
$link.IconLocation = $data.Icon
$link.Save()
`
	resource := filepath.Join(os.Getenv("SystemRoot"), "System32", "shell32.dll") + ",24"
	if _, err := runLinkScript(handmade, shellLink{Path: filepath.Join(sub, "manual.lnk"), Target: target, WorkDir: root, Icon: resource}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "broken.lnk"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	flat, err := nativeLinks(root, false)
	if err != nil || len(flat) != 1 {
		t.Fatalf("桌面扫描: %v, %v", flat, err)
	}
	got := flat[0]
	if got.Path != own || got.Name != "规则 入口" || !got.Managed || got.RuleID != link.RuleID ||
		!strings.EqualFold(got.Target, target) || !strings.EqualFold(got.WorkDir, sub) || !strings.EqualFold(got.Icon, link.Icon) ||
		!slices.Equal(got.Args, expectedArgs) {
		t.Fatalf("生成的快捷方式字段不符: %+v", got)
	}
	all, err := nativeLinks(root, true)
	if err != nil || len(all) != 2 {
		t.Fatalf("菜单递归扫描: %v, %v", all, err)
	}
	for _, got := range all {
		if got.Name == "manual" && !got.Managed && got.RuleID == "" && strings.EqualFold(got.WorkDir, root) &&
			slices.Equal(got.Args, []string{"--rules", "本地 文件.yml", "--single-window"}) {
			if !strings.EqualFold(got.Icon, resource) {
				t.Fatalf("手工图标资源索引丢失: %q", got.Icon)
			}
			edited := filepath.Join(sub, "updated.lnk")
			if err := writeNative(edited, got, nil); err != nil {
				t.Fatal(err)
			}
			after, err := nativeLinks(sub, false)
			if err != nil || !slices.ContainsFunc(after, func(entry nativeLink) bool {
				return entry.Path == edited && strings.EqualFold(entry.Icon, resource)
			}) {
				t.Fatalf("编辑后图标资源索引丢失: %v, %v", after, err)
			}
			return
		}
	}
	t.Fatal("未识别手动建立的快捷方式")
}

func TestHandmadeWindowsMainLinksSurviveRuleCreation(t *testing.T) {
	m, source := fixtureManager(t)
	work := filepath.Dir(source)
	custom := filepath.Join(m.DesktopDir, "手工主入口.lnk")
	plain := filepath.Join(m.DesktopDir, "默认图标.lnk")
	resource := filepath.Join(os.Getenv("SystemRoot"), "System32", "shell32.dll") + ",24"
	const makeManual = `
foreach ($item in $data) {
	$link = $shell.CreateShortcut($item.Path)
	$link.TargetPath = $item.Target
	$link.WorkingDirectory = $item.WorkDir
	$link.Arguments = '--lang "en"'
	$link.Description = 'Original description'
	$link.WindowStyle = 7
	if ($item.Icon) { $link.IconLocation = $item.Icon }
	$link.Save()
}
`
	if _, err := runLinkScript(makeManual, []shellLink{{Path: custom, Target: m.Executable, WorkDir: work, Icon: resource}, {Path: plain, Target: m.Executable, WorkDir: work}}); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	customBefore, plainBefore := read(custom), read(plain)
	rule, err := m.Save(Entry{Kind: Rule, Name: "规则工具", Source: source, Location: Desktop}, fixturePNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(rule.ID); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read(custom), customBefore) || !bytes.Equal(read(plain), plainBefore) {
		t.Fatal("添加或删除规则修改了手建主程序 .lnk 的内容")
	}
	entry, err := m.Lookup(custom)
	if err != nil || entry.Kind != Main {
		t.Fatalf("手建主程序未识别：%+v，%v", entry, err)
	}
	entry.Name = "已改名"
	moved, err := m.Save(entry, nil)
	if err != nil || !bytes.Equal(read(moved.Path), customBefore) {
		t.Fatalf("仅改名应保留原 .lnk 的全部属性，包括图标索引和窗口状态：%v", err)
	}
}

func TestWindowsLinkErrorsRetainNativeCode(t *testing.T) {
	_, err := runLinkScript(`throw [System.UnauthorizedAccessException]::new('private fixture')`, struct{}{})
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "0x80070005") || strings.Contains(err.Error(), "private fixture") {
		t.Fatalf("未能安全报告访问拒绝 HRESULT：%v", err)
	}
}

func TestWindowsNativeIconUsesPNGEntry(t *testing.T) {
	data := fixturePNG(t)
	ext, ico, err := nativeIcon(data)
	if err != nil || ext != ".ico" || len(ico) != len(data)+22 {
		t.Fatalf("ICO 输出大小或类型不符: %q, %d, %v", ext, len(ico), err)
	}
	if binary.LittleEndian.Uint16(ico[2:]) != 1 || binary.LittleEndian.Uint16(ico[4:]) != 1 ||
		ico[6] != 32 || ico[7] != 32 || binary.LittleEndian.Uint32(ico[18:]) != 22 || !bytes.Equal(ico[22:], data) {
		t.Fatal("ICO 目录或图像内容不符")
	}
}
