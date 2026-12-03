package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestGetPathInfoJunction(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "item"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "alias", "target")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("创建目录联接: %s, %v", output, err)
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	r := New()
	link := filepath.Join(dir, "alias")
	expectAccess(t, r, "getPathInfo", Params{"path": link}, Params{
		"exists": true, "type": "link", "absolutePath": link, "realPath": real,
	})
	child := filepath.Join(link, "item")
	expectAccess(t, r, "getPathInfo", Params{"path": child}, Params{
		"exists": true, "type": "file", "absolutePath": child, "realPath": filepath.Join(real, "item"),
	})
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	expectAccess(t, r, "getPathInfo", Params{"path": link}, Params{
		"exists": true, "type": "link", "absolutePath": link, "realPath": nil,
	})
}

func TestGetPathInfoNetworkAndAccessErrors(t *testing.T) {
	for _, err := range []error{windows.ERROR_BAD_NETPATH, windows.ERROR_ACCESS_DENIED, windows.ERROR_SHARING_VIOLATION} {
		if pathNotFound(err) {
			t.Fatalf("Windows 错误 %v 不应判断为路径缺失", err)
		}
	}
}

func TestGetPathInfoWindowsRealPath(t *testing.T) {
	for input, want := range map[string]string{
		`\\?\C:\docs\notes`:          `C:\docs\notes`,
		`\\?\UNC\server\share\notes`: `\\server\share\notes`,
		`\\?\C:\docs.\notes`:         `\\?\C:\docs.\notes`,
		`\\?\C:\docs\notes `:         `\\?\C:\docs\notes `,
		`\\?\UNC\server\share\NUL`:   `\\?\UNC\server\share\NUL`,
	} {
		if got := displayFinalPath(input); got != want {
			t.Errorf("displayFinalPath(%q) = %q, 期望 %q", input, got, want)
		}
	}
}
