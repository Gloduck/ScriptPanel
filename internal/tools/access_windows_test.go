package tools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestDirectoryAccessDistinguishesWindowsACLRights(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	for _, tc := range []struct {
		denied                     string
		wantFile, wantSubdirectory bool
	}{
		{"0x2", false, true},
		{"0x4", true, false},
	} {
		t.Run(tc.denied, func(t *testing.T) {
			dir := t.TempDir()
			// 限制仅用于这个空目录。保留当前用户的读取和清理权限。
			sd, err := windows.SecurityDescriptorFromString("D:P(D;;" + tc.denied + ";;;" + sid + ")(A;;FA;;;" + sid + ")")
			if err != nil {
				t.Fatal(err)
			}
			dacl, _, err := sd.DACL()
			if err != nil {
				t.Fatal(err)
			}
			if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
				windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
				t.Fatal(err)
			}
			readable, subdirectory, file, err := pathPermissions(dir, true)
			if err != nil || !readable || file != tc.wantFile || subdirectory != tc.wantSubdirectory {
				t.Fatalf("目录权限 read=%t createFile=%t createDirectory=%t, %v", readable, file, subdirectory, err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("权限检查后的目录内容：%v, %v", entries, err)
			}
		})
	}
}

func TestWindowsFileAccessErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample")
	if _, _, _, err := pathPermissions(path, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("不存在的文件需要返回错误，得到 %v", err)
	}
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0600) })
	readable, writable, _, err := pathPermissions(path, false)
	if err != nil || !readable || writable {
		t.Fatalf("只读文件报告 read=%t write=%t, %v", readable, writable, err)
	}
}

func TestCheckPathAccessWindowsSharingPreventsDeletion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "busy")
	if err := os.WriteFile(path, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := New()
	func() {
		defer windows.CloseHandle(h)
		expectCanDelete(t, r, dir, true, false)
		expectCanDelete(t, r, path, false, false)
	}()
	expectCanDelete(t, r, dir, true, true)
	if data, err := os.ReadFile(path); err != nil || string(data) != "preserve" {
		t.Fatalf("权限检查改变了占用文件: %q, %v", data, err)
	}
}

func TestWindowsRegistryAccessForAbsentKeyDoesNotCreateIt(t *testing.T) {
	id, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	parent := "Software"
	path := parent + `\ScriptPanel-test-` + id.String()
	wantWrite, err := registryPermission(registry.CURRENT_USER, parent, registry.CREATE_SUB_KEY)
	if err != nil {
		t.Fatal(err)
	}
	readable, writable, err := registryEnvAccess(registry.CURRENT_USER, path)
	if err != nil || !readable || writable != wantWrite {
		t.Fatalf("缺失环境键报告 read=%t write=%t，父键允许创建=%t, %v", readable, writable, wantWrite, err)
	}
	if _, err := registryPermission(registry.CURRENT_USER, path, registry.QUERY_VALUE); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("检查后应仍不存在注册表键，实际错误 %v", err)
	}
}
