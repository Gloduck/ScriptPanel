//go:build linux || darwin

package tools

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"
)

func processCommand(executable string, args, env []string) (*exec.Cmd, error) {
	cmd := exec.Command(executable, args...)
	cmd.Env = env
	return cmd, nil
}

func managedRun(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		if err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		for {
			running, err := groupRunning(cmd.Process.Pid)
			if err != nil {
				return err
			}
			if !running {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return ctx.Err()
	}
}
