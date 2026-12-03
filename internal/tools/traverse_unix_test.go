//go:build linux || darwin

package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func traverseTempDir(t *testing.T) string {
	t.Helper()
	// 系统公共临时目录允许其他用户穿过；testing.T.TempDir 自带私有父目录。
	dir, err := os.MkdirTemp("/tmp", "scriptpanel-traverse-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0711); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCheckPathAccessTraverseAncestors(t *testing.T) {
	base := traverseTempDir(t)
	parent := filepath.Join(base, "parent")
	child := filepath.Join(parent, "child")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(child, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
	out := checkTraversal(t, child, "allUsers", false)
	if out["canCreateDirectory"] != true {
		t.Fatal("当前进程应能在 child 中建目录")
	}
	checkTraversal(t, child, "currentUser", true)
	if err := os.Chmod(parent, 0711); err != nil {
		t.Fatal(err)
	}
	checkTraversal(t, child, "allUsers", true)
	if os.Geteuid() == 0 {
		run := runAsGrantTestUser(t, "daemon", parent)
		if run(`cd "$1"`) != nil || run(`ls -A "$1"`) == nil {
			t.Fatal("0711 目录应允许其他用户进入，但不能列出内容")
		}
	}
	file := filepath.Join(child, "private")
	if err := os.WriteFile(file, nil, 0000); err != nil {
		t.Fatal(err)
	}
	checkTraversal(t, file, "allUsers", true)
	checkTraversal(t, file, "currentUser", true)
	if os.Geteuid() != 0 {
		if err := os.Chmod(parent, 0111); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(parent, 0700) })
		out = checkTraversal(t, parent, "currentUser", true)
		if out["readable"] != false {
			t.Fatal("搜索目录权限不应允许列目录")
		}
		if err := os.Chmod(parent, 0600); err != nil {
			t.Fatal(err)
		}
		checkTraversal(t, child, "currentUser", false)
	}
}

func TestCheckPathAccessFileExecution(t *testing.T) {
	parent := filepath.Join(traverseTempDir(t), "bin")
	if err := os.Mkdir(parent, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(parent, "java")
	if err := os.WriteFile(file, []byte("#!/bin/sh\nexit 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dirMode, fileMode os.FileMode
		traverse, execute bool
	}{
		{0755, 0700, true, false},
		{0755, 0755, true, true},
		{0700, 0755, false, false},
		{0755, 0644, true, false},
	} {
		if err := os.Chmod(parent, tc.dirMode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, tc.fileMode); err != nil {
			t.Fatal(err)
		}
		out := checkTraversal(t, file, "allUsers", tc.traverse)
		if got, ok := out["canExecute"]; !ok || got != tc.execute {
			t.Errorf("目录权限 %o、文件权限 %o 时 canExecute=%#v，期望 %t", tc.dirMode, tc.fileMode, got, tc.execute)
		}
	}
}

func TestCheckPathAccessTraverseSymlinkChains(t *testing.T) {
	dir := traverseTempDir(t)
	before := filepath.Join(dir, "before")
	after := filepath.Join(dir, "after")
	for _, path := range []string{before, after} {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(after, "target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(before, "link")
	if err := os.Symlink("../after/target", link); err != nil {
		t.Fatal(err)
	}
	checkTraversal(t, link, "allUsers", true)
	for _, private := range []string{before, after} {
		if err := os.Chmod(private, 0700); err != nil {
			t.Fatal(err)
		}
		checkTraversal(t, link, "allUsers", false)
		if err := os.Chmod(private, 0755); err != nil {
			t.Fatal(err)
		}
	}
	// 解析链接目标中的 .. 之前，系统仍需搜索经过的私有目录。
	viaParent := filepath.Join(before, "via-private")
	if err := os.Symlink("../after/../before", viaParent); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(after, 0700); err != nil {
		t.Fatal(err)
	}
	checkTraversal(t, viaParent, "allUsers", false)
}
