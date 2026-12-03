package tools

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestGrantPathAccessWindowsOwnerAndUser(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, principal := range []string{"user", "owner"} {
		t.Run(principal, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "private")
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			sid := tokenUser.User.Sid
			// 将文件所有者设成当前账号，仅保留元数据查询、管理权限及清理所需的删除权。
			sd, err := windows.SecurityDescriptorFromString("D:P(A;;0x001f0080;;;" + sid.String() + ")")
			if err != nil {
				t.Fatal(err)
			}
			dacl, _, err := sd.DACL()
			if err != nil {
				t.Fatal(err)
			}
			err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, sid, nil, dacl, nil)
			if err != nil {
				t.Fatal(err)
			}
			params := Params{"path": path, "to": principal, "access": "readWrite"}
			if principal == "user" {
				params["user"] = account.Username
			}
			if _, err := os.ReadFile(path); err == nil {
				t.Fatal("授权之前已可读")
			}
			grantPathChanged(t, params, true)
			grantPathChanged(t, params, false)
			if err := os.WriteFile(path, []byte("ok"), 0600); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "ok" {
				t.Fatalf("授权后的读取结果 %q, %v", data, err)
			}
		})
	}
}

func TestGrantPathAccessWindowsJunction(t *testing.T) {
	tree, outside := t.TempDir(), t.TempDir()
	snapshot := func() string {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(outside, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		return sd.String()
	}
	before := snapshot()
	if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", filepath.Join(tree, "junction"), outside).CombinedOutput(); err != nil {
		t.Fatalf("创建 junction: %s, %v", output, err)
	}
	params := Params{"path": tree, "to": "allUsers", "access": "readWriteExecute", "recursive": true}
	if _, err := New().Call(context.Background(), "grantPathAccess", params); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(); got != before {
		t.Fatalf("junction 外部目标 ACL 改变: %s -> %s", before, got)
	}
}

func TestGrantPathAccessWindowsAuthenticatedUsers(t *testing.T) {
	tree := t.TempDir()
	child := filepath.Join(tree, "child")
	if err := os.WriteFile(child, nil, 0600); err != nil {
		t.Fatal(err)
	}
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + current.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{tree, child} {
		err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	checkRead := func(path string, want bool) {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		var mask windows.ACCESS_MASK
		for i := uint16(0); i < acl.AceCount; i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
				t.Fatal(err)
			}
			if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 &&
				(*windows.SID)(unsafe.Pointer(&ace.SidStart)).IsWellKnown(windows.WinAuthenticatedUserSid) {
				mask |= ace.Mask
			}
		}
		if (mask&windows.FILE_GENERIC_READ == windows.FILE_GENERIC_READ) != want {
			t.Fatalf("%s: Authenticated Users mask=%#x，期望可读=%t", path, mask, want)
		}
	}
	params := Params{"path": tree, "to": "allUsers", "access": "read"}
	grantPathChanged(t, params, true)
	grantPathChanged(t, params, false)
	checkRead(tree, true)
	checkRead(child, false)
	params["recursive"] = true
	grantPathChanged(t, params, true)
	grantPathChanged(t, params, false)
	checkRead(child, true)
}
