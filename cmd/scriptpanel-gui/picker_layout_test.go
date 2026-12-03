package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
)

func TestPickerSortsDirectoriesBeforeMatchingRegularFiles(t *testing.T) {
	root := t.TempDir()
	for _, s := range []string{"zeta", "folder"} {
		if err := os.Mkdir(filepath.Join(root, s), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"A.ZIP", "b.zip", "skip.txt"} {
		if err := os.WriteFile(filepath.Join(root, s), []byte("123"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := directoryEntries(root, engine.Field{Extensions: []string{".zip"}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.entry.Name())
	}
	if want := []string{"folder", "zeta", "A.ZIP", "b.zip"}; !reflect.DeepEqual(want, names) {
		t.Fatalf("got %v, want %v", names, want)
	}
}
func TestPickerFitsCompactWindow(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("ScriptPanel")
	defer w.Close()
	w.SetContent(widget.NewLabel("ScriptPanel"))
	w.Resize(fyne.NewSize(320, 320))
	w.Show()
	f := engine.Field{Key: "dirs", Kind: "file", Title: "Select destination folders for the software installation", Mode: "directory", Multiple: true, Required: true}
	p := &pathPicker{d: &desktop{window: w, lang: "en"}, f: f, location: t.TempDir(), accept: func([]string) {}}
	p.show(nil)
	if min, sz := p.window.MinSize(), w.Canvas().Size(); min.Width > sz.Width || min.Height > sz.Height {
		t.Fatalf("dialog minimum %v exceeds window %v", min, sz)
	}
	p.d.closePicker()
}
