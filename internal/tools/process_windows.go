package tools

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// cmd 只对命令文本做一次百分号展开。一个仅对子进程可见的变量提供字面百分号。
func percentVariable(env []string) string {
	name := "__SCRIPTPANEL_PERCENT"
	for {
		found := false
		for _, entry := range env {
			key, _, _ := strings.Cut(entry, "=")
			if strings.EqualFold(key, name) {
				name += "_"
				found = true
				break
			}
		}
		if !found {
			return name
		}
	}
}

func batchWord(value, percent string, executable bool) (string, error) {
	if strings.ContainsRune(value, '"') || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("batch file paths and arguments cannot contain double quotes or control characters")
	}
	quoted := executable || value == "" || strings.IndexFunc(value, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(`-._+/:\`, r))
	}) >= 0
	if quoted && strings.HasSuffix(value, `\`) {
		// 批处理的 %~1 和转发 %* 的原生程序对引号前的反斜杠解释不同。
		return "", fmt.Errorf("a batch argument that requires quoting cannot end with a backslash")
	}
	if quoted {
		return `"` + strings.ReplaceAll(value, "%", "%"+percent+"%") + `"`, nil
	}
	return value, nil
}

func processCommand(executable string, args, env []string) (*exec.Cmd, error) {
	ext := filepath.Ext(executable)
	if !strings.EqualFold(ext, ".cmd") && !strings.EqualFold(ext, ".bat") {
		cmd := exec.Command(executable, args...)
		cmd.Env = env
		return cmd, nil
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	percent := percentVariable(env)
	script, err := batchWord(executable, percent, true)
	if err != nil {
		return nil, err
	}
	var line strings.Builder
	line.WriteString(`cmd.exe /d /e:on /v:off /s /c "`)
	line.WriteString(script)
	for _, arg := range args {
		word, err := batchWord(arg, percent, false)
		if err != nil {
			return nil, err
		}
		line.WriteByte(' ')
		line.WriteString(word)
	}
	line.WriteByte('"')
	commandLine := line.String()
	if len(utf16.Encode([]rune(commandLine))) > 8191 {
		return nil, fmt.Errorf("batch command line exceeds 8191 UTF-16 code units")
	}
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.Env = env
	if strings.Contains(commandLine, "%") {
		cmd.Env = append(env, percent+"=%")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: commandLine}
	return cmd, nil
}

// 暂停创建进程，在它派生子进程前加入 Job，再恢复初始线程。
func startInJob(cmd *exec.Cmd, job windows.Handle) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	// 面板没有控制台时，避免为已重定向输出的命令新开空窗口。
	if cp, _ := windows.GetConsoleCP(); cp == 0 {
		cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
	}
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
	return fmt.Errorf("could not get the initial thread: %w", err)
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
