package main

import (
	"io"
	"log"
	"os"
	"path/filepath"

	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
)

var desktopLog = logging.New(os.Stderr, "ScriptPanel ", log.LstdFlags)

func setDesktopLogLevel(level, locale string) {
	if err := desktopLog.SetLevel(level); err != nil {
		desktopLog.Logf(logging.Error, i18n.Text(locale, "log.set_log_level"), err)
	}
}

// 双击启动桌面版时可能没有终端，将诊断同时写入用户自己的缓存目录。
func openDesktopLog() (*os.File, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(base, "ScriptPanel")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, "scriptpanel.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	desktopLog.SetOutput(io.MultiWriter(file, os.Stderr))
	return file, nil
}
