package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"scriptpanel/internal/settings"
)

func TestGetSystemInfoIsAdmin(t *testing.T) {
	want, err := settings.IsProcessElevated()
	if err != nil {
		t.Fatal(err)
	}
	info, err := New().Call(context.Background(), "getSystemInfo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.(Params)["isAdmin"]; got != want {
		t.Errorf("isAdmin = %v，期望 %t", got, want)
	}
}

func TestManagedCommandCancellation(t *testing.T) {
	// 在独立子进程中模拟会再派生进程的命令，使用文件确认孙进程已经启动。
	marker := os.Getenv("SCRIPTPANEL_TEST_GROUP_MARKER")
	switch os.Getenv("SCRIPTPANEL_TEST_GROUP_ROLE") {
	case "parent":
		child := exec.Command(os.Args[0], "-test.run=^TestManagedCommandCancellation$")
		child.Env = append(os.Environ(), "SCRIPTPANEL_TEST_GROUP_ROLE=child")
		if err := child.Run(); err != nil {
			os.Exit(2)
		}
		return
	case "child":
		if err := os.WriteFile(marker, nil, 0600); err != nil {
			os.Exit(3)
		}
		time.Sleep(400 * time.Millisecond)
		if err := os.WriteFile(marker+".late", nil, 0600); err != nil {
			os.Exit(4)
		}
		return
	}
	r := New()
	dir := t.TempDir()
	marker = filepath.Join(dir, "started")
	r.environment["SCRIPTPANEL_TEST_GROUP_ROLE"] = "parent"
	r.environment["SCRIPTPANEL_TEST_GROUP_MARKER"] = marker
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.Call(ctx, "runCommand", Params{"command": executable, "args": []any{"-test.run=^TestManagedCommandCancellation$"}})
		done <- err
	}()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case e := <-done:
			t.Fatalf("子进程提前结束: %v", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	time.Sleep(450 * time.Millisecond)
	if _, err = os.Stat(marker + ".late"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("子进程在取消后仍运行: %v", err)
	}
}

func TestCleanupLeavesReusedPathAlone(t *testing.T) {
	r := New()
	parent := t.TempDir()
	result, err := r.Call(context.Background(), "createTempDirectory", Params{"parent": parent})
	if err != nil {
		t.Fatal(err)
	}
	path := result.(Params)["path"].(string)
	if err = os.Rename(path, filepath.Join(parent, "published")); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	if err = r.CleanupSuccess(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); err != nil {
		t.Error(err)
	}
}
