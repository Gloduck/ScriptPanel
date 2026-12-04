package main

import (
	"path/filepath"
	"slices"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/shortcut"
)

func TestShortcutEditorSeparatesApplicationAndRuleTargets(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	window := app.NewWindow("ScriptPanel")
	defer window.Close()
	d := &desktop{window: window, lang: "en", selected: -1}
	window.SetContent(d.content())
	window.Resize(fyne.NewSize(880, 620))
	window.Show()

	const mainLabel = "ScriptPanel application"
	openEditor := func(entry shortcut.Entry) fyne.CanvasObject {
		d.editShortcut(&shortcut.Manager{}, entry, func(string) {})
		return window.Canvas().Overlays().Top()
	}
	hasMainOption := func(s *widget.Select) bool { return slices.Contains(s.Options, mainLabel) }
	closeEditor := func(panel fyne.CanvasObject) {
		test.Tap(requirePickerControl(t, panel, func(b *widget.Button) bool { return b.Text == "Cancel" }))
	}

	panel := openEditor(shortcut.Entry{})
	if target := requirePickerControl(t, panel, hasMainOption); target.Selected != mainLabel {
		t.Fatal("未加载规则时应能直接添加主程序快捷方式")
	}
	closeEditor(panel)

	d.rules = []engine.Rule{{ID: "java", Title: "Java", Source: filepath.Join(t.TempDir(), "java.yaml")}}
	d.selected = 0
	panel = openEditor(shortcut.Entry{})
	target := requirePickerControl(t, panel, hasMainOption)
	if target.Selected != "Java (java)" {
		t.Fatal("已打开的规则应作为新快捷方式的默认目标")
	}
	name := requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.Text == "Java" })
	target.SetSelected(mainLabel)
	if name.Text != "ScriptPanel" {
		t.Fatal("切换到主程序应使用主程序名称")
	}
	closeEditor(panel)

	panel = openEditor(shortcut.Entry{ID: "manual", Name: "Personal shortcut", Kind: shortcut.Main, Location: shortcut.Desktop})
	requirePickerControl(t, panel, func(l *widget.Label) bool { return l.Text == mainLabel })
	if _, found := pickerControl(panel, func(s *widget.Select) bool { return slices.Contains(s.Options, "Java (java)") }); found {
		t.Fatal("编辑已有主程序入口时不能将它转换为规则入口")
	}
	if _, found := pickerControl(panel, func(e *widget.Entry) bool { return e.PlaceHolder == "Local YAML path or GitHub file URL" }); found {
		t.Fatal("编辑主程序入口不需要规则来源")
	}
	closeEditor(panel)
}
