package tools

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCheckPathAccessTraverseWindows(t *testing.T) {
	dir := t.TempDir()
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	setDACL := func(path, sddl string) {
		t.Helper()
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Fatal(err)
		}
	}
	ownerAccess := "D:P(A;;FA;;;" + current.User.Sid.String() + ")"
	setDACL(dir, ownerAccess)
	base := checkTraversal(t, dir, "allUsers", nil)
	if _, ok := base["canExecute"]; ok {
		t.Fatalf("目录返回了文件执行权限：%#v", base)
	}
	checkTraversal(t, dir, "currentUser", true)

	path := filepath.Join(dir, "java.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	setDACL(path, ownerAccess+"(A;;FA;;;SY)(A;;FA;;;BA)")
	for _, tc := range []struct {
		subject  string
		traverse any
		execute  bool
	}{
		{"allUsers", nil, false},
		{"currentUser", true, true},
	} {
		out := checkTraversal(t, path, tc.subject, tc.traverse)
		if got, ok := out["canExecute"]; !ok || got != tc.execute {
			t.Errorf("%s canExecute=%#v，期望 %t", tc.subject, got, tc.execute)
		}
	}
}
