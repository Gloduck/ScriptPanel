package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestGetPathInfo(t *testing.T) {
	r := New()
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	realCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing", "child")
	sep := string(os.PathSeparator)
	for _, tc := range []struct {
		path, absolute string
		kind, real     any
	}{
		{".", cwd, "directory", realCwd},
		{dir + sep + "." + sep + "notes.txt", file, "file", filepath.Join(realDir, "notes.txt")},
		{missing, missing, nil, nil},
	} {
		expectAccess(t, r, "getPathInfo", Params{"path": tc.path}, Params{
			"exists": tc.kind != nil, "type": tc.kind, "absolutePath": tc.absolute, "realPath": tc.real,
		})
	}
	for _, params := range []Params{nil, {"path": ""}, {"path": 1}} {
		if _, err := r.Call(context.Background(), "getPathInfo", params); err == nil {
			t.Fatalf("应拒绝无效路径参数 %v", params)
		}
	}
}

func TestGetPathInfoLinks(t *testing.T) {
	dir := t.TempDir()
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "target")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "item"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "alias")
	if err := os.Symlink("target", link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skip("当前 Windows 用户没有创建符号链接的权限")
		}
		t.Fatal(err)
	}
	r := New()
	expectAccess(t, r, "getPathInfo", Params{"path": link}, Params{
		"exists": true, "type": "link", "absolutePath": link, "realPath": filepath.Join(realDir, "target"),
	})
	child := filepath.Join(link, "item")
	expectAccess(t, r, "getPathInfo", Params{"path": child}, Params{
		"exists": true, "type": "file", "absolutePath": child, "realPath": filepath.Join(realDir, "target", "item"),
	})
	if err := os.RemoveAll(real); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "getPathInfo", Params{"path": link}, Params{
		"exists": true, "type": "link", "absolutePath": link, "realPath": nil,
	})
	expectAccess(t, r, "getPathInfo", Params{"path": child}, Params{
		"exists": false, "type": nil, "absolutePath": child, "realPath": nil,
	})
}
