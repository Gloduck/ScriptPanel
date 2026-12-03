//go:build linux || darwin

package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestGetPathInfoOtherAndLoop(t *testing.T) {
	r := New()
	dir := t.TempDir()
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(dir, "fifo")
	if err := unix.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "getPathInfo", Params{"path": pipe}, Params{
		"exists": true, "type": "other", "absolutePath": pipe, "realPath": filepath.Join(realDir, "fifo"),
	})
	loop := filepath.Join(dir, "loop")
	if err := os.Symlink("loop", loop); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{loop, filepath.Join(pipe, "invalid")} {
		if _, err := r.Call(context.Background(), "getPathInfo", Params{"path": path}); err == nil {
			t.Fatalf("应报告路径解析错误 %s", path)
		}
	}
}

func TestGetPathInfoPermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("权限拒绝用例需要普通用户")
	}
	dir := t.TempDir()
	restricted := filepath.Join(dir, "restricted")
	if err := os.Mkdir(restricted, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(restricted, 0700) })
	child := filepath.Join(restricted, "child")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{child, link} {
		_, err := New().Call(context.Background(), "getPathInfo", Params{"path": path})
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("%s 应报告权限错误，得到 %v", path, err)
		}
	}
}
