// Package logging 为桌面与命令行共用相同的日志等级和过滤规则。
package logging

import (
	"errors"
	"io"
	"log"
	"slices"
	"strings"
	"sync/atomic"
)

// CLI 和 GUI 共用固定的英文日志格式。
const (
	FunctionStarted  = "Starting function %s"
	FunctionFinished = "Finished function %s (%s)"
	StepProgress     = "Step %s (%s)"
	LoadRulesError   = "Loading rules: %s"
)

type Level int32

const (
	Debug Level = iota
	Info
	Warn
	Error
	Off
)

var names = [...]string{"debug", "info", "warn", "error", "off"}

// Names 按阈值从低到高返回名称，调用方可独立使用此列表。
func Names() []string {
	return slices.Clone(names[:])
}

func parseLevel(value string) (Level, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return Info, nil
	}
	for i, name := range names {
		if name == value {
			return Level(i), nil
		}
	}
	return Info, errors.New("log level must be one of: " + strings.Join(names[:], ", "))
}

func NormalizeLevel(value string) (string, error) {
	level, err := parseLevel(value)
	if err != nil {
		return "", err
	}
	return names[level], nil
}

type Logger struct {
	output    *log.Logger
	threshold atomic.Int32
}

func New(w io.Writer, prefix string, flags int) *Logger {
	l := &Logger{output: log.New(w, prefix, flags)}
	l.threshold.Store(int32(Info))
	return l
}

func (l *Logger) Writer() io.Writer     { return l.output.Writer() }
func (l *Logger) SetOutput(w io.Writer) { l.output.SetOutput(w) }

func (l *Logger) SetLevel(value string) error {
	level, err := parseLevel(value)
	if err == nil {
		l.threshold.Store(int32(level))
	}
	return err
}

func (l *Logger) Enabled(level Level) bool {
	return level >= Level(l.threshold.Load()) && level < Off
}

func (l *Logger) Logf(level Level, format string, args ...any) {
	if l.Enabled(level) {
		l.output.Printf("["+names[level]+"] "+format, args...)
	}
}
