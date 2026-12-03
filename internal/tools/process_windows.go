package tools

import (
	"context"
	"fmt"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 暂停创建进程，在它派生子进程前加入 Job，再恢复初始线程。
func startInJob(cmd *exec.Cmd, job windows.Handle) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := uint32(cmd.Process.Pid)
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err = windows.AssignProcessToJobObject(job, process); err != nil {
		return err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	var thread windows.ThreadEntry32
	thread.Size = uint32(unsafe.Sizeof(thread))
	for err = windows.Thread32First(snapshot, &thread); err == nil; err = windows.Thread32Next(snapshot, &thread) {
		if thread.OwnerProcessID != pid {
			continue
		}
		handle, e := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, thread.ThreadID)
		if e != nil {
			return e
		}
		defer windows.CloseHandle(handle)
		_, e = windows.ResumeThread(handle)
		return e
	}
	return fmt.Errorf("无法获取初始线程: %w", err)
}
func managedRun(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	if err = startInJob(cmd, job); err != nil {
		if cmd.Process != nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		if err := windows.TerminateJobObject(job, 1); err != nil {
			return err
		}
		<-done
		// Job 变为空时才算终止完成，确保回滚时没有受管子进程继续写入。
		return waitForEmptyJob(ctx, job)
	}
}
func waitForEmptyJob(ctx context.Context, job windows.Handle) error {
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION 的四个 LARGE_INTEGER 和四个 DWORD。
	var stats struct {
		Times                                 [4]int64
		PageFaults, Total, Active, Terminated uint32
	}
	for {
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&stats)), uint32(unsafe.Sizeof(stats)), nil); err != nil {
			return err
		}
		if stats.Active == 0 {
			return ctx.Err()
		}
		time.Sleep(10 * time.Millisecond)
	}
}
