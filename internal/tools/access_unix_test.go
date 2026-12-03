//go:build linux || darwin

package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCheckPathAccessPermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("权限拒绝用例需要普通用户")
	}
	r := New()
	dir := t.TempDir()
	path := filepath.Join(dir, "restricted")
	if err := os.WriteFile(path, nil, 0400); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "checkPathAccess", Params{"path": path}, Params{"type": "file", "readable": true, "writable": false, "canDelete": true})
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if err := os.Chmod(dir, 0300); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "checkPathAccess", Params{"path": dir},
		Params{"type": "directory", "readable": false, "writable": true, "canCreateFile": true, "canCreateDirectory": true, "canDelete": false})
	if err := os.Chmod(dir, 0400); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "checkPathAccess", Params{"path": dir},
		Params{"type": "directory", "readable": true, "writable": false, "canCreateFile": false, "canCreateDirectory": false, "canDelete": false})
	expectAccess(t, r, "checkPathAccess", Params{"path": path},
		Params{"type": nil, "readable": false, "writable": false, "canCreateFile": false, "canCreateDirectory": false, "canDelete": false})
}

func TestCheckPathAccessRecursiveEntries(t *testing.T) {
	r := New()
	dir := t.TempDir()
	tree, outside := filepath.Join(dir, "tree"), filepath.Join(dir, "outside")
	locked := filepath.Join(outside, "locked")
	for _, path := range []string{tree, locked} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	expectCanDelete(t, r, tree, false, true)
	marker := filepath.Join(locked, "keep")
	if err := os.WriteFile(marker, []byte("marker"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0700) })
	if os.Geteuid() != 0 {
		expectCanDelete(t, r, outside, true, false)
		// 文件本身可写，父目录禁止删除它。
		expectCanDelete(t, r, marker, false, false)
	}
	for name, target := range map[string]string{"external": outside, "dangling": filepath.Join(dir, "missing"), "cycle": tree} {
		link := filepath.Join(tree, name)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		expectCanDelete(t, r, link, false, true)
	}
	expectCanDelete(t, r, tree, true, true)
	if content, err := os.ReadFile(marker); err != nil || string(content) != "marker" {
		t.Fatalf("递归检查后外部目标发生变化：%q, %v", content, err)
	}
}

func TestCheckPathAccessUnsupportedType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New().Call(context.Background(), "checkPathAccess", Params{"path": path}); err == nil {
		t.Fatal("命名管道不应作为文件或目录返回")
	}
}

func TestCheckPathAccessLinkToInaccessibleTarget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("权限拒绝用例需要普通用户")
	}
	tree, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "target")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tree, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(outside, 0700) })
	expectAccess(t, New(), "checkPathAccess", Params{"path": link, "recursive": true},
		Params{"type": nil, "readable": false, "writable": false, "canCreateFile": false, "canCreateDirectory": false, "canDelete": true})
}

func TestCheckEnvAccessUserProfile(t *testing.T) {
	r := New()
	dir := t.TempDir()
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", dir)
	expectAccess(t, r, "checkEnvAccess", nil, Params{"readable": true, "writable": true})
	if items, err := os.ReadDir(dir); err != nil || len(items) != 0 {
		t.Fatalf("权限检查创建了文件: %v, %v", items, err)
	}
	if os.Geteuid() == 0 {
		t.Skip("后续权限拒绝用例需要普通用户")
	}
	path := filepath.Join(dir, ".zshenv")
	if err := os.WriteFile(path, nil, 0400); err != nil {
		t.Fatal(err)
	}
	// profile 通过原子替换更新，即使文件只读，可写父目录中的替换仍可成功。
	expectAccess(t, r, "checkEnvAccess", nil, Params{"readable": true, "writable": true})
	lock := path + ".scriptpanel.lock"
	if err := os.WriteFile(lock, nil, 0400); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "checkEnvAccess", nil, Params{"readable": true, "writable": false})
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "checkEnvAccess", Params{"scope": "user"}, Params{"readable": true, "writable": false})
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "checkEnvAccess", nil, Params{"readable": false, "writable": false})
	expectAccess(t, r, "checkEnvAccess", Params{"scope": "run"}, Params{"readable": true, "writable": true})
}

func TestCheckEnvAccessLinkedProfile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("权限拒绝用例需要普通用户")
	}
	home, targetDir := t.TempDir(), t.TempDir()
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", home)
	target := filepath.Join(targetDir, "profile")
	if err := os.WriteFile(target, []byte("# shared profile\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, ".zshenv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(targetDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(targetDir, 0700) })
	// 实际提交会在链接目标旁创建锁文件和临时文件。
	expectAccess(t, New(), "checkEnvAccess", nil, Params{"readable": true, "writable": false})
}
