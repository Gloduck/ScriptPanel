package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

var desktopLog = logging.New(os.Stderr, "ScriptPanel ", log.LstdFlags)

func setDesktopLogLevel(level string) {
	if err := desktopLog.SetLevel(level); err != nil {
		desktopLog.Logf(logging.Error, "Could not set the log level: %v", err)
	}
}

// 日志与便携配置同目录，双击启动时也能看到启动、运行和崩溃诊断。
func openDesktopLog() (*os.File, error) {
	configPath, err := settings.DefaultPath()
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(filepath.Dir(configPath), "scriptpanel.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	out := io.MultiWriter(file, os.Stderr)
	desktopLog.SetOutput(out)
	log.SetOutput(out)
	// Go 运行时可捕获任意 goroutine 的未恢复 panic，包含最初触发的调用栈。
	if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
		return file, err
	}
	return file, nil
}
