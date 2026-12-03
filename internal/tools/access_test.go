package tools

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func expectAccess(t *testing.T, r *Runtime, tool string, params, want Params) {
	t.Helper()
	result, err := r.Call(context.Background(), tool, params)
	if err != nil {
		t.Fatalf("%s(%v): %v", tool, params, err)
	}
	got, ok := result.(Params)
	if !ok || !maps.Equal(got, want) {
		t.Fatalf("%s(%v) = %#v, 期望 %#v", tool, params, result, want)
	}
}

func TestCheckPathAccessFileAndDirectory(t *testing.T) {
	r := New()
	dir := t.TempDir()
	path := filepath.Join(dir, "sample")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	// 即便探测过程随后删掉了临时文件，也会改变父目录的修改时间。
	stamp := time.Unix(1_700_000_000, 0)
	for _, item := range []string{path, dir} {
		if err := os.Chtimes(item, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	expectAccess(t, r, "checkPathAccess", Params{"path": path},
		Params{"type": "file", "readable": true, "writable": true, "canDelete": true})
	expectAccess(t, r, "checkPathAccess", Params{"path": dir},
		Params{"type": "directory", "readable": true, "writable": true, "canCreateFile": true, "canCreateDirectory": true, "canDelete": false})
	expectAccess(t, r, "checkPathAccess", Params{"path": dir, "recursive": true},
		Params{"type": "directory", "readable": true, "writable": true, "canCreateFile": true, "canCreateDirectory": true, "canDelete": true})
	for _, item := range []string{path, dir} {
		info, err := os.Stat(item)
		if err != nil || !info.ModTime().Equal(stamp) {
			t.Fatalf("权限检查改变了 %q: %v", item, err)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatalf("文件内容已变更: %q, %v", data, err)
	}
}

func TestAccessArgumentErrorsAndRunScope(t *testing.T) {
	r := New()
	for _, params := range []Params{nil, {"path": ""}, {"path": 123}, {"path": filepath.Join(t.TempDir(), "absent")}, {"path": t.TempDir(), "recursive": "true"}} {
		if _, err := r.Call(context.Background(), "checkPathAccess", params); err == nil {
			t.Errorf("checkPathAccess(%v) 应报错", params)
		}
	}
	expectAccess(t, r, "checkEnvAccess", Params{"scope": "run"}, Params{"readable": true, "writable": true})
	for _, scope := range []any{"unknown", 123} {
		if _, err := r.Call(context.Background(), "checkEnvAccess", Params{"scope": scope}); err == nil {
			t.Errorf("checkEnvAccess(%v) 应报错", scope)
		}
	}
}

func expectCanDelete(t *testing.T, r *Runtime, path string, recursive, want bool) {
	t.Helper()
	out, err := r.Call(context.Background(), "checkPathAccess", Params{"path": path, "recursive": recursive})
	if err != nil || out.(Params)["canDelete"] != want {
		t.Fatalf("%s (recursive=%t) = %v, %v, 期望 canDelete=%t", path, recursive, out, err, want)
	}
}
