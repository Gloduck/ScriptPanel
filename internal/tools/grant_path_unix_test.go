//go:build linux || darwin

package tools

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func TestGrantPathAccessModesAndLinks(t *testing.T) {
	tree, outside := t.TempDir(), t.TempDir()
	plain := filepath.Join(tree, "plain")
	program := filepath.Join(tree, "program")
	target := filepath.Join(outside, "target")
	for path, mode := range map[string]os.FileMode{plain: 0400, program: 0500, target: 0600} {
		if err := os.WriteFile(path, nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(tree, "external")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tree, filepath.Join(tree, "cycle")); err != nil {
		t.Fatal(err)
	}
	assertMode := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%q: 期望 %o，得到 %v，%v", path, want, info, err)
		}
	}
	params := Params{"path": tree, "to": "allUsers", "access": "readWriteExecute"}
	grantPathChanged(t, params, true)
	assertMode(plain, 0400)
	params["recursive"] = true
	grantPathChanged(t, params, true)
	grantPathChanged(t, params, false)
	assertMode(plain, 0666)
	assertMode(program, 0777)
	assertMode(target, 0600)
	owner := Params{"path": plain, "to": "owner", "access": "readExecute"}
	grantPathChanged(t, owner, true)
	grantPathChanged(t, owner, false)
	assertMode(plain, 0766)
}

func runAsGrantTestUser(t *testing.T, name, file string) func(script string) error {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("切换到指定用户需要 root")
	}
	account, err := user.Lookup(name)
	if err != nil {
		t.Skipf("缺少测试账号 %s: %v", name, err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	gid, err := strconv.ParseUint(account.Gid, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	return func(script string) error {
		cmd := exec.Command("/bin/sh", "-c", script, "sh", file)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
		return cmd.Run()
	}
}

func TestGrantPathAccessNamedUserReadWrite(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "grant-path-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0711); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "private")
	if err := os.WriteFile(file, []byte("start"), 0600); err != nil {
		t.Fatal(err)
	}
	run := runAsGrantTestUser(t, "daemon", file)
	if err := run(`cat "$1"`); err == nil {
		t.Fatal("授权之前指定用户已经可以读取文件")
	}
	params := Params{"path": file, "to": "user", "user": "daemon", "access": "read"}
	grantPathChanged(t, params, true)
	grantPathChanged(t, params, false)
	if err := run(`cat "$1"`); err != nil {
		t.Fatal(err)
	}
	if err := run(`echo denied >> "$1"`); err == nil {
		t.Fatal("只读授权后可以写入")
	}
	params["access"] = "readWrite"
	grantPathChanged(t, params, true)
	grantPathChanged(t, params, false)
	if err := run(`echo ok >> "$1"`); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "startok\n" {
		t.Fatalf("指定账号写入结果 %q, %v", data, err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm()&0007 != 0 {
		t.Fatalf("指定账号授权意外修改了其他用户的模式位: %v, %v", info, err)
	}
}
