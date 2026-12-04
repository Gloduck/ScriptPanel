package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
)

func TestOneRuleUsesSingleWindowOnlyWhenSelected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "one rule.yaml")
	const rule = "id: one\ntitle: Chosen rule\nfunctions:\n- {id: check, title: Check system, steps: []}\n"
	if err := os.WriteFile(path, []byte(rule), 0600); err != nil {
		t.Fatal(err)
	}
	result := engine.LoadSources(context.Background(), []string{path}, "")
	if result.Loaded != 1 || len(result.Issues) != 0 {
		t.Fatalf("夹具加载失败：%+v", result)
	}
	for _, tc := range []struct {
		name   string
		single bool
	}{{"full panel", false}, {"single window", true}} {
		t.Run(tc.name, func(t *testing.T) {
			a := test.NewApp()
			defer a.Quit()
			w := a.NewWindow("ScriptPanel")
			defer w.Close()
			d := &desktop{window: w, lang: "en", selected: -1, singleFile: tc.single}
			w.SetContent(d.content())
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			d.sourceCtx, d.cancelSource = ctx, stop
			d.finishLoad(ctx, path, result)
			if d.selected != 0 || len(d.rules) != 1 || len(d.groups.Objects) != 1 {
				t.Fatal("单文件的功能没有显示")
			}
			_, split := d.catalogue.(*container.Split)
			if split == tc.single || d.sources.Visible() == tc.single {
				t.Fatal("来源操作和目录侧栏的可见性不符合启动模式")
			}
			wantTitle := "ScriptPanel"
			if tc.single {
				wantTitle = "Chosen rule"
			}
			if w.Title() != wantTitle {
				t.Fatalf("窗口标题为 %q，期望 %q", w.Title(), wantTitle)
			}
			shortcutsVisible := func() bool {
				_, found := pickerControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Shortcuts" })
				return found
			}
			if shortcutsVisible() != !tc.single {
				t.Fatal("只有完整面板的规则页应显示快捷方式按钮")
			}
			button := requirePickerControl(t, d.groups, func(b *widget.Button) bool { return b.Text == "Check system" })
			d.showRun("Check system", button)
			if shortcutsVisible() {
				t.Fatal("执行页不应显示快捷方式按钮")
			}
			d.returnToCatalogue()
			if !d.catalogue.Visible() || d.runPage.Visible() || shortcutsVisible() != !tc.single || d.sources.Visible() != !tc.single {
				t.Fatal("返回后应恢复对应启动模式的工具栏")
			}
		})
	}
}

func TestSingleWindowRejectsDirectoryAndMultipleRules(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	d := &desktop{window: w, lang: "en", selected: -1, singleFile: true}
	w.SetContent(d.content())
	dir := t.TempDir()
	d.openStartupSource(dir)
	if d.sourceCtx != nil || !strings.Contains(d.sourceStatus.Text, "--single-window") {
		t.Fatalf("目录启动未被拒绝：%q", d.sourceStatus.Text)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d.sourceCtx, d.cancelSource = ctx, stop
	d.finishLoad(ctx, filepath.Join(dir, "ambiguous.yaml"), engine.SourceLoad{
		Loaded: 1, Rules: []engine.Rule{{ID: "one"}, {ID: "two"}},
	})
	if len(d.rules) != 0 || len(d.groups.Objects) != 0 || !strings.Contains(d.sourceStatus.Text, "one YAML") {
		t.Fatalf("单窗口加载了多规则或没有提示：%q", d.sourceStatus.Text)
	}
	failed, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.sourceCtx, d.cancelSource = failed, cancel
	d.finishLoad(failed, "fixture.yaml", engine.SourceLoad{Issues: []error{errors.New("fixture failure")}})
	if _, found := pickerControl(w.Content(), func(b *widget.Button) bool { return b.Text == "Shortcuts" }); found || !strings.Contains(d.sourceStatus.Text, "full panel") {
		t.Fatal("文件加载失败时应提示去完整面板更新路径")
	}
}
