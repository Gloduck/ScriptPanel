package engine

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"scriptpanel/internal/i18n"
)

type tracedError struct {
	error
	pcs []uintptr
}

func (e *tracedError) Unwrap() error { return e.error }

// TraceError 在首次处理错误时保存调用位置，跨 goroutine 或模板传递时沿用原栈。
func TraceError(err error) error {
	var traced *tracedError
	if err == nil || errors.Is(err, context.Canceled) || errors.As(err, &traced) {
		return err
	}
	pcs := make([]uintptr, 32)
	n := runtime.Callers(2, pcs)
	return &tracedError{err, pcs[:n]}
}

// DiagnosticLogText 使用固定的英文安全摘要，与用户的界面或规则语言无关。
func DiagnosticLogText(err error) string {
	summary := DiagnosticText(err)
	var traced *tracedError
	if !errors.As(TraceError(err), &traced) {
		return summary
	}
	var out strings.Builder
	out.WriteString(summary)
	frames := runtime.CallersFrames(traced.pcs)
	for {
		frame, more := frames.Next()
		fmt.Fprintf(&out, "\n  %s\n    %s:%d", frame.Function, frame.File, frame.Line)
		if !more {
			return out.String()
		}
	}
}

type diagnosticError struct {
	cause   error
	summary string
	key     string
	args    []any
}

func (e *diagnosticError) Error() string {
	if e.cause == nil {
		return e.LocalizedText("en")
	}
	return e.cause.Error()
}
func (e *diagnosticError) Unwrap() error          { return e.cause }
func (e *diagnosticError) DiagnosticText() string { return e.LocalizedText("en") }
func (e *diagnosticError) LocalizedText(locale string) string {
	if e.key == "" {
		return e.summary
	}
	return fmt.Sprintf(i18n.Text(locale, e.key), e.args...)
}

// WithDiagnostic 保留原始错误链，并为日志提供摘要。
func WithDiagnostic(err error, summary string) error {
	return &diagnosticError{cause: TraceError(err), summary: summary}
}

func DiagnosticText(err error) string { return DiagnosticTextForLocale(err, "en") }

// DiagnosticTextForLocale 使用第一个安全摘要，既支持普通包装，也支持 errors.Join。
func DiagnosticTextForLocale(err error, locale string) string {
	if err == nil {
		return ""
	}
	if text, ok := diagnosticSummary(err, locale); ok {
		return text
	}
	return err.Error()
}

func diagnosticSummary(err error, locale string) (string, bool) {
	for e := err; e != nil; e = errors.Unwrap(e) {
		switch message := e.(type) {
		case interface{ LocalizedText(string) string }:
			return message.LocalizedText(locale), true
		case interface{ DiagnosticText() string }:
			return message.DiagnosticText(), true
		case interface{ Unwrap() []error }:
			for _, child := range message.Unwrap() {
				if text, ok := diagnosticSummary(child, locale); ok {
					return text, true
				}
			}
		}
	}
	return "", false
}
