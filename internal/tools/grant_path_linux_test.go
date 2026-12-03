package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGrantPathAccessLinuxPreservesEffectiveACL(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("验证其他账号的有效权限需要 root")
	}
	setfacl, err := exec.LookPath("setfacl")
	if err != nil {
		t.Skip("设置独立 ACL 测试样例需要 setfacl")
	}
	dir, err := os.MkdirTemp("/tmp", "grant-acl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0711); err != nil {
		t.Fatal(err)
	}
	write := `echo ok >> "$1"`
	read := `cat "$1"`
	t.Run("retainOtherWrite", func(t *testing.T) {
		file := filepath.Join(dir, "other")
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, 0602); err != nil {
			t.Fatal(err)
		}
		run := runAsGrantTestUser(t, "nobody", file)
		if run(read) == nil || run(write) != nil {
			t.Fatal("初始状态应只可写")
		}
		params := Params{"path": file, "to": "user", "user": "nobody", "access": "read"}
		grantPathChanged(t, params, true)
		grantPathChanged(t, params, false)
		if run(read) != nil || run(write) != nil {
			t.Fatal("追加读权限后应可读写")
		}
	})
	t.Run("keepOtherNamedEntryMasked", func(t *testing.T) {
		file := filepath.Join(dir, "masked")
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		other := runAsGrantTestUser(t, "daemon", file)
		target := runAsGrantTestUser(t, "nobody", file)
		if output, err := exec.Command(setfacl, "-m", "u:daemon:rw-,m::r--", file).CombinedOutput(); err != nil {
			t.Fatalf("设置 ACL 样例: %s, %v", output, err)
		}
		if other(read) != nil || other(write) == nil {
			t.Fatal("初始 ACL mask 应仅允许 daemon 读取")
		}
		params := Params{"path": file, "to": "user", "user": "nobody", "access": "readWrite"}
		grantPathChanged(t, params, true)
		grantPathChanged(t, params, false)
		if other(read) != nil || other(write) == nil || target(write) != nil {
			t.Fatal("追加授权后的有效权限异常")
		}
	})
}
