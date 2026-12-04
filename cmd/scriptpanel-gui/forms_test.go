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
