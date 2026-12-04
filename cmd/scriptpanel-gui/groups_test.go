package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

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

func TestSwitchSourceHidesOldActionsWhileLoading(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	local := t.TempDir()
	source := "https://raw.githubusercontent.com/org/repo/main/remote.yaml"
	d := &desktop{window: w, lang: "en", selected: -1, cfg: settings.Config{Preferences: settings.Preferences{RuleDirectory: local, GitHubRepository: source}}}
	w.SetContent(d.content())
	d.applyRules([]engine.Rule{{ID: "first"}, {ID: "local", Description: "Local description", Functions: []engine.Function{{ID: "old", Title: "Local action"}}}})
	d.toolList.Select(1)
	d.showSourceButtons(local)
	driver := authTestDriver{Driver: a.Driver(), callbacks: make(chan func(), 8)}
	fyne.SetCurrentApp(authTestApp{App: a, driver: driver})
	defer fyne.SetCurrentApp(a)
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	replies := make(chan int, 3)
	http.DefaultTransport = tokenRetryTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != source {
			return nil, errors.New("unexpected mock request")
		}
		var code int
		select {
		case code = <-replies:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		body := "id: remote\ndescription: Remote description\nfunctions: [{id: new, title: Remote action, steps: []}]"
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	next := func() func() {
		t.Helper()
		select {
		case callback := <-driver.callbacks:
			return callback
		case <-time.After(4 * time.Second):
			t.Fatal("未收到测试源加载结果")
			return nil
		}
	}
	selectGitHub := func() {
		t.Helper()
		test.Tap(requirePickerControl(t, d.sourceButtons, func(b *widget.Button) bool { return b.Text == d.tr("main.github_source") }))
	}
	if d.description.Text != "Local description" {
		t.Fatal("初始本地描述未呈现")
	}
	requirePickerControl(t, d.groups, func(b *widget.Button) bool { return b.Text == "Local action" })
	selectGitHub()
	if !d.stopLoading.Visible() || d.sourceStatus.Text != d.tr("main.loading") {
		t.Error("切换后未显示加载状态")
	}
	if len(d.rules) != 0 || d.selected != -1 || d.activeSource != source {
		t.Errorf("等待时的工具数 %d、选中项 %d、来源 %q", len(d.rules), d.selected, d.activeSource)
	}
	if d.description.Visible() && d.description.Text == "Local description" {
		t.Error("加载 GitHub 时仍显示本地工具描述")
	}
	if _, ok := pickerControl(d.groups, func(b *widget.Button) bool { return b.Text == "Local action" }); ok {
		t.Error("加载 GitHub 时仍显示本地操作")
	}
	replies <- 500
	stale := next()
	test.Tap(d.stopLoading)
	if d.activeSource != local || len(d.rules) != 2 || d.selected != 1 || d.description.Text != "Local description" {
		t.Fatalf("取消后没有恢复原本地工具，来源 %q，描述 %q", d.activeSource, d.description.Text)
	}
	requirePickerControl(t, d.groups, func(b *widget.Button) bool { return b.Text == "Local action" })
	selectGitHub()
	replies <- 200
	current := next()
	current()
	stale()
	if d.sourceCtx != nil || d.stopLoading.Visible() || !d.description.Visible() || d.description.Text != "Remote description" || d.sourceStatus.Text == d.tr("main.load_failed") {
		t.Fatalf("迟到的错误覆盖了已加载的 GitHub 工具，描述 %q，状态 %q", d.description.Text, d.sourceStatus.Text)
	}
	requirePickerControl(t, d.groups, func(b *widget.Button) bool { return b.Text == "Remote action" })
	selectGitHub()
	replies <- 500
	next()()
	if d.stopLoading.Visible() || d.sourceStatus.Text != d.tr("main.load_failed") || len(d.rules) != 0 || d.selected != -1 || d.description.Text != "" || len(d.groups.Objects) != 0 || d.activeSource != source {
		t.Errorf("加载失败后状态错误 %q，工具数量 %d，描述 %q", d.sourceStatus.Text, len(d.rules), d.description.Text)
	}
}
