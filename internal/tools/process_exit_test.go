package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestRunCommandProcessFailures(t *testing.T) {
	const childMode = "SCRIPTPANEL_TEST_COMMAND_FAILURE"
	switch os.Getenv(childMode) {
	case "wait":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "signal":
		self, err := os.FindProcess(os.Getpid())
		if err != nil || self.Kill() != nil {
			os.Exit(1)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func() Params {
		return Params{"command": exe, "args": []any{"-test.run=^TestRunCommandProcessFailures$"}}
	}
	t.Run("start", func(t *testing.T) {
		p := command()
		p["cwd"] = filepath.Join(t.TempDir(), "missing")
		got, err := New().Call(context.Background(), "runCommand", p)
		if got != nil || err == nil {
			t.Fatalf("启动失败应返回错误，实际返回 %v, %v", got, err)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		t.Setenv(childMode, "wait")
		p := command()
		p["timeout"] = 100
		got, err := New().Call(context.Background(), "runCommand", p)
		if got != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("命令超时应返回 DeadlineExceeded，实际返回 %v, %v", got, err)
		}
	})
	t.Run("signal", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("检查 Unix 信号终止")
		}
		t.Setenv(childMode, "signal")
		got, err := New().Call(context.Background(), "runCommand", command())
		var exit *exec.ExitError
		if got != nil || !errors.As(err, &exit) || exit.Exited() {
			t.Fatalf("信号终止应返回执行错误，实际返回 %v, %v", got, err)
		}
	})
}
