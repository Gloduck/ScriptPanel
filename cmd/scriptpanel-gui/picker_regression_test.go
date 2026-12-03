package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
)

// 仅遍历控件公开的内容，不依赖主题内部的渲染器、按钮序号或屏幕坐标。
func pickerControl[T fyne.CanvasObject](root fyne.CanvasObject, matches func(T) bool) (T, bool) {
	var zero T
	if root == nil || !root.Visible() {
		return zero, false
	}
	if control, ok := root.(T); ok && matches(control) {
		return control, true
	}
	switch v := root.(type) {
	case *fyne.Container:
		for _, child := range v.Objects {
			if control, ok := pickerControl(child, matches); ok {
				return control, true
			}
		}
	case *widget.PopUp:
		return pickerControl(v.Content, matches)
	case *widget.Form:
		for _, item := range v.Items {
			if control, ok := pickerControl(item.Widget, matches); ok {
				return control, true
			}
		}
	case *container.Scroll:
		return pickerControl(v.Content, matches)
	}
	return zero, false
}

func requirePickerControl[T fyne.CanvasObject](t *testing.T, root fyne.CanvasObject, matches func(T) bool) T {
	t.Helper()
	result, found := pickerControl(root, matches)
	if !found {
		t.Fatalf("未找到目标控件 %T", result)
	}
	return result
}

type pickerFixture struct {
	d     *desktop
	field editor
	open  *widget.Button
}

func newPickerFixture(t *testing.T, f engine.Field) pickerFixture {
	t.Helper()
	a := test.NewApp()
	w := a.NewWindow("ScriptPanel")
	d := &desktop{window: w, lang: "en"}
	w.SetContent(d.content())
	d.showRun("File selection", nil)
	ed := d.fileEditor(f)
	d.fields.Add(ed.control)
	w.Resize(fyne.NewSize(880, 620))
	w.Show()
	button := requirePickerControl(t, ed.control, func(b *widget.Button) bool { return b.Text == "Browse…" })
	t.Cleanup(func() { w.Close(); a.Quit() })
	return pickerFixture{d, ed, button}
}

func (f pickerFixture) show(t *testing.T) fyne.CanvasObject {
	t.Helper()
	c := f.d.window.Canvas()
	c.Focus(f.open)
	test.Tap(f.open)
	overlay := c.Overlays().Top()
	if overlay == nil {
		t.Fatal("文件浏览器未打开")
	}
	return overlay
}

func (f pickerFixture) checkClosed(t *testing.T, want any) {
	t.Helper()
	c := f.d.window.Canvas()
	if c.Overlays().Top() != nil {
		t.Fatal("文件浏览器仍然遮挡表单")
	}
	got, err := f.field.read()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("提交值 %#v, %v；期望 %#v", got, err, want)
	}
	if c.Focused() != f.open {
		t.Fatalf("焦点未回到选择按钮，当前为 %T", c.Focused())
	}
}

func pickerPathEntry(t *testing.T, root fyne.CanvasObject) *widget.Entry {
	t.Helper()
	return requirePickerControl(t, root, func(e *widget.Entry) bool { return e.OnSubmitted != nil })
}

func TestPickerCancellationPreservesMissingInitialPath(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "missing", "archive.zip")
	f := newPickerFixture(t, engine.Field{Key: "artifact", Title: "Artifact", Kind: "file", Mode: "file", Value: original, Extensions: []string{".zip"}})
	dialog := f.show(t)
	path := pickerPathEntry(t, dialog)
	if filepath.Clean(path.Text) != root {
		t.Fatalf("当前目录 %q，期望 %q", path.Text, root)
	}
	// 到一个现存目录浏览后取消，原本尚不存在的初值也应保留。
	child := filepath.Join(root, "folder")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatal(err)
	}
	path.SetText(child)
	path.OnSubmitted(child)
	if filepath.Clean(path.Text) != child {
		t.Fatalf("未切换到 %q", child)
	}
	cancel := requirePickerControl(t, dialog, func(b *widget.Button) bool { return b.Text == "Cancel" })
	test.Tap(cancel)
	f.checkClosed(t, original)
}

func enterPickerPath(t *testing.T, dialog fyne.CanvasObject, dir string) {
	t.Helper()
	entry := pickerPathEntry(t, dialog)
	entry.SetText(dir)
	entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
}

func pickButton(t *testing.T, dialog fyne.CanvasObject, text string) *widget.Button {
	t.Helper()
	return requirePickerControl(t, dialog, func(b *widget.Button) bool { return b.Text == text })
}

func TestPickerKeepsSelectedFilesAcrossFolders(t *testing.T) {
	root := t.TempDir()
	makeArchive := func(folder, name string) string {
		t.Helper()
		dir := filepath.Join(root, folder)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, name)
		for _, p := range []string{file, filepath.Join(dir, "skip.txt")} {
			if err := os.WriteFile(p, []byte("selection fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return file
	}
	first := makeArchive("first", "FIRST.ZIP")
	second := makeArchive("second", "second.TaR.Gz")
	field := engine.Field{Key: "archives", Title: "Archives", Kind: "file", Mode: "file", Multiple: true, Required: true, Value: []any{first}, Extensions: []string{".zip", ".tar.gz"}}
	f := newPickerFixture(t, field)
	dialog := f.show(t)
	enterPickerPath(t, dialog, filepath.Dir(second))
	list := requirePickerControl(t, dialog, func(l *widget.List) bool { return true })
	if n := list.Length(); n != 1 {
		t.Fatalf("应只显示匹配后缀的文件，显示了 %d 项", n)
	}
	list.Select(0)
	test.Tap(pickButton(t, dialog, "Select files"))
	f.checkClosed(t, []any{first, second})
	got, err := f.field.read()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Submit([]engine.Field{field}, map[string]any{field.Key: got}); err != nil {
		t.Fatal(err)
	}
}

func TestPickerSingleDirectorySelectsCurrentLocation(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "next")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatal(err)
	}
	field := engine.Field{Key: "directory", Title: "Directory", Kind: "file", Mode: "directory", Required: true, Value: root}
	f := newPickerFixture(t, field)
	dialog := f.show(t)
	list := requirePickerControl(t, dialog, func(l *widget.List) bool { return true })
	if n := list.Length(); n != 1 {
		t.Fatalf("目录中应有一个子目录，显示了 %d 项", n)
	}
	list.Select(0)
	if loc := pickerPathEntry(t, dialog).Text; filepath.Clean(loc) != child {
		t.Fatalf("点击目录行后位置为 %q，期望 %q", loc, child)
	}
	test.Tap(pickButton(t, dialog, "Select this folder"))
	f.checkClosed(t, child)
}

func TestPickerWorkflowCancellationClosesNestedDialog(t *testing.T) {
	root := t.TempDir()
	f := newPickerFixture(t, engine.Field{Key: "folder", Title: "Location", Kind: "file", Mode: "directory", Value: root})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.d.cancel = cancel
	outer := f.show(t)
	test.Tap(pickButton(t, outer, "New folder"))
	if top := f.d.window.Canvas().Overlays().Top(); top == nil || top == outer {
		t.Fatal("未打开新建目录的对话框")
	}
	f.d.cancelOperation()
	if ctx.Err() != context.Canceled || f.d.window.Canvas().Overlays().Top() != nil {
		t.Fatal("取消工作流应立即关闭所有文件选择器弹窗")
	}
	if len(f.d.fields.Objects) != 0 {
		t.Fatal("回滚期间仍能打开已取消的表单字段")
	}
	value, err := f.field.read()
	if err != nil || value != root {
		t.Fatalf("取消后修改了表单值 %#v, %v", value, err)
	}
}

func TestPickerCanCreateAndSubmitDirectory(t *testing.T) {
	root := t.TempDir()
	f := newPickerFixture(t, engine.Field{Key: "folder", Title: "Location", Kind: "file", Mode: "directory", Value: root})
	browser := f.show(t)
	test.Tap(pickButton(t, browser, "New folder"))
	form := f.d.window.Canvas().Overlays().Top()
	if form == nil || form == browser {
		t.Fatal("未打开新建目录对话框")
	}
	input := requirePickerControl(t, form, func(e *widget.Entry) bool { return true })
	input.SetText("new folder")
	test.Tap(pickButton(t, form, "Create"))
	folder := filepath.Join(root, "new folder")
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		t.Fatalf("未生成所选目录 %q: %v", folder, err)
	}
	if top := f.d.window.Canvas().Overlays().Top(); top != browser {
		t.Fatal("创建目录后未回到文件浏览器")
	}
	enterPickerPath(t, browser, folder)
	test.Tap(pickButton(t, browser, "Select this folder"))
	f.checkClosed(t, folder)
}

func TestPickerTypedPathHonoursFileFilter(t *testing.T) {
	root := t.TempDir()
	initial := filepath.Join(root, "old.zip")
	valid := filepath.Join(root, "package.ZIP")
	invalid := filepath.Join(root, "package.txt")
	for _, p := range []string{initial, valid, invalid} {
		if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f := newPickerFixture(t, engine.Field{Key: "file", Title: "Package", Kind: "file", Mode: "file", Value: initial, Extensions: []string{".zip"}})
	dialog := f.show(t)
	enterPickerPath(t, dialog, invalid)
	if f.d.window.Canvas().Overlays().Top() != dialog {
		t.Fatal("直接输入不匹配后缀时不应提交选择")
	}
	requirePickerControl(t, dialog, func(l *widget.Label) bool { return l.Text == "This file does not match the field" })
	enterPickerPath(t, dialog, valid)
	test.Tap(pickButton(t, dialog, "Select file"))
	f.checkClosed(t, valid)
}

func TestPickerMultipleDirectoriesCanBeReviewedAndRemoved(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "one")
	second := filepath.Join(root, "two")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	field := engine.Field{Key: "folders", Title: "Folders", Kind: "file", Mode: "directory", Multiple: true, Required: true, Value: []any{first}}
	f := newPickerFixture(t, field)
	browser := f.show(t)
	enterPickerPath(t, browser, second)
	test.Tap(pickButton(t, browser, "Add this folder"))
	test.Tap(pickButton(t, browser, "Selected · 2"))
	list := requirePickerControl(t, browser, func(l *widget.List) bool { return true })
	if got := list.Length(); got != 2 {
		t.Fatalf("选择摘要仅显示 %d 项，期望两项", got)
	}
	test.Tap(pickButton(t, browser, "Back to files"))
	enterPickerPath(t, browser, first)
	test.Tap(pickButton(t, browser, "Remove this folder"))
	test.Tap(pickButton(t, browser, "Select folders"))
	f.checkClosed(t, []any{second})
}
