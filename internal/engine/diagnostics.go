package engine

import (
	"errors"
	"fmt"

	"scriptpanel/internal/i18n"
)

type diagnosticError struct {
	cause   error
	summary string
	key     string
	args    []any
}

func (e *diagnosticError) Error() string {
	if e.cause == nil {
		return e.DiagnosticText()
	}
	return e.cause.Error()
}
func (e *diagnosticError) Unwrap() error          { return e.cause }
func (e *diagnosticError) DiagnosticText() string { return e.LocalizedText("zh") }
func (e *diagnosticError) LocalizedText(locale string) string {
	if e.key == "" {
		return e.summary
	}
	return fmt.Sprintf(i18n.Text(locale, e.key), e.args...)
}

// WithDiagnostic 保留原始错误链，并为日志提供摘要。
func WithDiagnostic(err error, summary string) error {
	return &diagnosticError{cause: err, summary: summary}
}

func DiagnosticText(err error) string {
	var diagnostic interface{ DiagnosticText() string }
	if errors.As(err, &diagnostic) {
		return diagnostic.DiagnosticText()
	}
	return err.Error()
}

// DiagnosticTextForLocale 在同一层选取翻译或安全摘要，避免展开已脱敏的原始错误。
func DiagnosticTextForLocale(err error, locale string) string {
	for e := err; e != nil; e = errors.Unwrap(e) {
		switch message := e.(type) {
		case interface{ LocalizedText(string) string }:
			return message.LocalizedText(locale)
		case interface{ DiagnosticText() string }:
			return message.DiagnosticText()
		}
	}
	return DiagnosticText(err)
}
