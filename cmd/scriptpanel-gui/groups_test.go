package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/settings"
)

func TestSourceReplacementAndGroupedActions(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	local := t.TempDir()
	d := &desktop{window: w, lang: "zh", selected: -1, cfg: settings.Config{
		Preferences: settings.Preferences{RuleDirectory: local, GitHubRepository: "org/rules"},
	}}
	w.SetContent(d.content())

	old, stopOld := context.WithCancel(context.Background())
	current, stop := context.WithCancel(context.Background())
	defer stopOld()
	defer stop()
	d.sourceCtx, d.cancelSource = current, stop
	rules := []engine.Rule{{
		ID: "tools", Title: "演示", Functions: []engine.Function{
			{ID: "one", Title: "一", Group: "安装"},
			{ID: "other", Title: "其他"},
			{ID: "two", Title: "二", Group: "安装"},
		},
	}}
	d.finishLoad(old, "", engine.SourceLoad{})
	if d.sourceCtx != current || len(d.rules) != 0 {
		t.Fatal("旧请求更改了当前加载状态")
	}
	d.finishLoad(current, local, engine.SourceLoad{Rules: rules, Loaded: 1})
	if d.sourceCtx != nil || d.cancelSource != nil || d.selected != 0 {
		t.Fatal("规则未载入")
	}
	if len(d.groups.Objects) != 2 {
		t.Fatal("分组数量错误")
	}
	if d.sourceButtons.Objects[0].(*widget.Button).Importance != widget.HighImportance || d.sourceButtons.Objects[1].(*widget.Button).Importance == widget.HighImportance {
		t.Fatal("左侧应高亮已加载的本地来源")
	}
	for i, want := range [][]string{{"安装", "一", "二"}, {"默认组", "其他"}} {
		group := d.groups.Objects[i].(*fyne.Container)
		got := []string{group.Objects[0].(*widget.Label).Text}
		for _, obj := range group.Objects[1].(*fyne.Container).Objects {
			got = append(got, obj.(*widget.Button).Text)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("第 %d 组绘制为 %v", i, got)
		}
	}

	d.setProgress(1536, 3072)
	if !d.progress.Visible() || d.progress.Value != 0.5 || d.downloaded.Text != "已下载 1.5 KiB / 3.0 KiB" {
		t.Fatal("已知总长没有显示百分比和下载量")
	}
	d.setProgress(42, -1)
	if d.progress.Visible() || d.downloaded.Text != "已下载 42 B" {
		t.Fatal("未知总长应只显示下载量")
	}

	next, cancelNext := context.WithCancel(context.Background())
	d.sourceCtx, d.cancelSource = next, cancelNext
	d.cancelOperation()
	d.finishLoad(next, "", engine.SourceLoad{})
	if next.Err() != context.Canceled || len(d.rules) != 1 || !d.groups.Visible() {
		t.Fatal("取消后应保留原有规则")
	}

	var logged bytes.Buffer
	previous := desktopLog.Writer()
	desktopLog.SetOutput(&logged)
	defer desktopLog.SetOutput(previous)
	retry, cancelRetry := context.WithCancel(context.Background())
	d.sourceCtx, d.cancelSource = retry, cancelRetry
	d.finishLoad(retry, "", engine.SourceLoad{Issues: []error{errors.New("remote connection reset")}})
	if !strings.Contains(logged.String(), "remote connection reset") || strings.Contains(d.sourceStatus.Text, "remote connection reset") || !d.groups.Visible() {
		t.Fatalf("加载错误正文=%q，日志=%q", d.sourceStatus.Text, logged.String())
	}
	remote, stopRemote := context.WithCancel(context.Background())
	d.sourceCtx, d.cancelSource = remote, stopRemote
	d.finishLoad(remote, "https://github.com/org/rules", engine.SourceLoad{Loaded: 1, Rules: []engine.Rule{{ID: "remote-only"}}})
	if len(d.rules) != 1 || d.rules[0].ID != "remote-only" || d.sourceButtons.Objects[1].(*widget.Button).Importance != widget.HighImportance {
		t.Fatal("切换成功后应只列出 GitHub 规则，高亮仓库按钮")
	}
}

func TestRunResultsStayOnPageUntilBack(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	d := &desktop{window: w, lang: "zh", selected: -1}
	w.SetContent(d.content())
	d.applyRules([]engine.Rule{
		{ID: "one", Title: "工具一"},
		{ID: "two", Title: "工具二", Functions: []engine.Function{{ID: "status", Title: "查看状态"}}},
	})
	d.toolList.Select(1)
	group := d.groups.Objects[0].(*fyne.Container)
	launcher := group.Objects[1].(*fyne.Container).Objects[0].(*widget.Button)
	for _, tc := range []struct{ state, label, output string }{
		{"success", "已完成", "服务正在运行\n版本 1.2"},
		{"failed", "失败", "缺少可执行文件"},
		{"failed", "失败", ""},
		{"cancelled", "已取消", ""},
	} {
		t.Run(tc.state, func(t *testing.T) {
			_, cancel := context.WithCancel(context.Background())
			d.cancel = cancel
			d.showRun("查看状态", launcher)
			d.returnToCatalogue()
			if !d.runPage.Visible() || d.catalogue.Visible() || d.back.Visible() || !d.stop.Visible() {
				t.Fatal("运行期间只应显示功能页与取消按钮")
			}
			d.fields.Add(widget.NewEntry())
			d.setProgress(25, 100)
			d.cancel = nil
			cancel()
			result := engine.RunResult{Status: tc.state, Message: tc.output}
			if tc.state == "failed" {
				result.Diagnostics = []string{"底层请求错误", "底层回滚错误"}
				result.RollbackErrors = []string{"底层回滚错误"}
			}
			d.showResult(result)
			d.load("另一个来源")
			d.toolList.Select(0)
			if !d.runPage.Visible() || d.catalogue.Visible() || d.sources.Visible() || !d.back.Visible() || d.stop.Visible() {
				t.Fatal("显示结果时应保留功能页和返回按钮")
			}
			if d.selected != 1 || d.sourceCtx != nil || d.status.Text != tc.output || d.outcome.Text != tc.label {
				t.Fatal("结果页丢失输出或切换了规则")
			}
			if d.status.Visible() != (tc.output != "") {
				t.Fatalf("结果正文可见性错误：%q", tc.output)
			}
			if d.progress.Visible() || len(d.fields.Objects) != 0 || w.Canvas().Focused() != d.back {
				t.Fatal("表单和下载进度应收起，焦点应移到返回按钮")
			}
			test.Tap(d.back)
			if !d.catalogue.Visible() || d.runPage.Visible() || !d.sources.Visible() || w.Canvas().Focused() != launcher {
				t.Fatal("返回后应落在原来的功能按钮")
			}
		})
	}
}
