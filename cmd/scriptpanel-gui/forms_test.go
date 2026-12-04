package main

import (
	"context"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
)

func TestSubmitFormKeepsInputsAfterValidationFailure(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	d := &desktop{window: w, lang: "zh"}
	w.SetContent(d.content())
	w.Resize(fyne.NewSize(880, 620))
	fields := []engine.Field{
		{Key: "build", Title: "构建", Kind: "select", Options: []engine.Choice{{Label: "发行版", Value: 7}, {Label: "发行版", Value: 42}}, Required: true},
		{Key: "limit", Title: "限额", Kind: "number", Required: true},
		{Key: "active", Title: "设为当前版本", Kind: "bool", Value: false},
	}
	output := make(chan map[string]any, 1)
	d.showForm(context.Background(), "JDK 配置", fields, output)
	group := func(i int) *fyne.Container { return d.fields.Objects[i].(*fyne.Container) }
	choices := group(0).Objects[1].(*widget.Select)
	number := group(1).Objects[1].(*widget.Entry)
	confirm := group(3).Objects[1].(*widget.Button)
	choices.SetSelectedIndex(1)
	number.SetText("无效")
	test.Tap(confirm)
	if len(output) != 0 || d.status.Text == "JDK 配置" {
		t.Fatal("非法输入应保留表单并提示字段错误")
	}
	number.SetText("0")
	test.Tap(confirm)
	select {
	case v := <-output:
		if v["build"] != 42 || v["limit"] != float64(0) || v["active"] != false {
			t.Fatalf("提交值错误：%#v", v)
		}
	default:
		t.Fatal("表单未提交")
	}
}

func TestResultPageShowsOnlyRuleMessage(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	d := &desktop{window: w, lang: "zh"}
	w.SetContent(d.content())
	for _, message := range []string{"", "请检查安装路径"} {
		d.showResult(engine.RunResult{
			Status: "failed", Message: message,
			Diagnostics: []string{"private tool diagnostic"}, RollbackErrors: []string{"private rollback diagnostic"},
		})
		if d.status.Text != message || d.outcome.Text != d.tr("state.failed") {
			t.Fatalf("结果标题 %q，正文 %q", d.outcome.Text, d.status.Text)
		}
	}
}

func TestFormValidationUsesInterfaceLanguage(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	d := &desktop{window: w, lang: "zh", uiLocale: "en"}
	w.SetContent(d.content())
	response := make(chan map[string]any, 1)
	d.showForm(context.Background(), "作者定义的表单", []engine.Field{{Key: "demo", Title: "作者定义的字段", Kind: "input", Required: true}}, response)
	requirePickerControl(t, d.fields, func(l *widget.Label) bool { return strings.Contains(l.Text, "作者定义的字段") })
	test.Tap(requirePickerControl(t, d.fields, func(b *widget.Button) bool { return b.Text == "Submit" }))
	if !strings.Contains(strings.ToLower(d.status.Text), "required") || len(response) != 0 {
		t.Fatalf("界面校验错误 %q", d.status.Text)
	}
}

func TestLongFormTextFitsNarrowWindow(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"Chinese", strings.Repeat("请选择另存为文件的目标目录并确认内容", 8)},
		{"English", strings.Repeat("Select the destination folder and confirm its contents. ", 7)},
		{"Path", "/" + strings.Repeat("UnbrokenDirectoryName/", 18)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := test.NewApp()
			defer a.Quit()
			w := a.NewWindow("ScriptPanel")
			defer w.Close()
			d := &desktop{window: w, lang: "en", singleFile: true}
			w.SetContent(d.content())
			d.showRun("Run", nil)
			title := "1. " + tc.text
			result := make(chan map[string]any, 1)
			d.showForm(context.Background(), title, []engine.Field{
				{Key: "confirm", Title: tc.text, Kind: "bool", Required: true},
				{Key: "description", Title: "Notes", Kind: "textarea", Value: "kept"},
			}, result)
			w.Show()
			field := requirePickerControl(t, d.fields, func(l *widget.Label) bool { return l.Text == tc.text+" *" })
			entry := requirePickerControl(t, d.fields, func(e *widget.Entry) bool { return e.MultiLine })
			layout := func(width float32) (float32, float32) {
				t.Helper()
				w.Resize(fyne.NewSize(width, 320))
				d.runScroll.Refresh()
				if got := w.Content().MinSize().Width; got > width {
					t.Errorf("窗宽 %g，内容最小宽度 %g", width, got)
				}
				if field.Size().Width > d.runScroll.Size().Width+1 || d.status.Size().Width > d.runScroll.Size().Width+1 {
					t.Errorf("字段宽 %g，表单标题宽 %g，视口宽 %g", field.Size().Width, d.status.Size().Width, d.runScroll.Size().Width)
				}
				return field.Size().Height, d.status.Size().Height
			}
			wideField, wideTitle := layout(760)
			narrowField, narrowTitle := layout(360)
			if narrowField <= wideField || narrowTitle <= wideTitle {
				t.Errorf("缩窄时字段标题高度 %g → %g，表单标题高度 %g → %g", wideField, narrowField, wideTitle, narrowTitle)
			}
			tenLines := widget.NewMultiLineEntry()
			tenLines.SetMinRowsVisible(10)
			if entry.Size().Height < tenLines.MinSize().Height {
				t.Errorf("多行输入框高度 %g，小于十行 %g", entry.Size().Height, tenLines.MinSize().Height)
			}
			d.runScroll.ScrollToBottom()
			submit := requirePickerControl(t, d.fields, func(b *widget.Button) bool { return b.Text == "Submit" })
			top := a.Driver().AbsolutePositionForObject(d.runScroll).Y
			buttonY := a.Driver().AbsolutePositionForObject(submit).Y
			if d.runScroll.Offset.Y <= 0 || buttonY < top-1 || buttonY+submit.Size().Height > top+d.runScroll.Size().Height+1 {
				t.Errorf("提交按钮 y=%g 高=%g，视口 y=%g 高=%g，滚动偏移 %g", buttonY, submit.Size().Height, top, d.runScroll.Size().Height, d.runScroll.Offset.Y)
			}
			test.Tap(submit)
			select {
			case values := <-result:
				if values["description"] != "kept" || values["confirm"] != false {
					t.Fatalf("重排后表单提交值有误 %v", values)
				}
			default:
				t.Error("长表单未提交")
			}
		})
	}
}

func TestWrappedMultiSelectPreservesValuesAndInteraction(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	d := &desktop{window: w, lang: "en", singleFile: true}
	w.SetContent(d.content())
	d.showRun("Run", nil)
	label := strings.Repeat("Choose a destination folder with enough free disk space. ", 3)
	response := make(chan map[string]any, 1)
	d.showForm(context.Background(), "Options", []engine.Field{{Key: "paths", Kind: "multiSelect", Title: "Destinations", Value: []any{"second"}, Options: []engine.Choice{{Label: label, Value: "first"}, {Label: label, Value: "second"}}}}, response)
	w.Show()
	first := requirePickerControl(t, d.fields, func(r *choiceRow) bool { return r.label.Text == label+" (1)" })
	second := requirePickerControl(t, d.fields, func(r *choiceRow) bool { return r.label.Text == label+" (2)" })
	if first.check.Checked || !second.check.Checked {
		t.Fatal("同名选项的预选值不正确")
	}
	w.Resize(fyne.NewSize(760, 640))
	d.runScroll.Refresh()
	wide := first.Size().Height
	w.Resize(fyne.NewSize(360, 640))
	d.runScroll.Refresh()
	if first.Size().Height <= wide || d.fields.MinSize().Width > d.runScroll.Size().Width {
		t.Fatalf("长选项未随窄窗口换行，行高 %g → %g，表单最小宽 %g，视口宽 %g", wide, first.Size().Height, d.fields.MinSize().Width, d.runScroll.Size().Width)
	}
	// 多行选项左侧图标上方的留白也属于这一项。
	inset, _ := w.Canvas().InteractiveArea()
	corner := a.Driver().AbsolutePositionForObject(first).Add(inset).Add(fyne.NewPos(6, 2))
	test.TapCanvas(w.Canvas(), corner)
	if !first.check.Checked {
		t.Fatalf("点击多行选项左上角 %v 没有选中", corner)
	}
	first.check.TypedRune(' ')
	at := a.Driver().AbsolutePositionForObject(first.label).Add(inset).Add(fyne.NewPos(12, 12))
	test.TapCanvas(w.Canvas(), at)
	if !first.check.Checked || w.Canvas().Focused() != first.check {
		t.Fatal("点击选项文本没有切换选择并聚焦复选框")
	}
	w.Canvas().Focus(second.check)
	w.Canvas().Focused().TypedRune(' ')
	if second.check.Checked {
		t.Fatal("空格键没有取消预选项")
	}
	test.Tap(requirePickerControl(t, d.fields, func(b *widget.Button) bool { return b.Text == "Submit" }))
	select {
	case values := <-response:
		chosen, ok := values["paths"].([]any)
		if !ok || len(chosen) != 1 || chosen[0] != "first" {
			t.Fatalf("提交的真实选项值错误 %v", values)
		}
	default:
		t.Fatal("没有提交所选值")
	}
}
