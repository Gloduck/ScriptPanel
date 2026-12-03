package engine

import "errors"

type diagnosticError struct {
	cause   error
	summary string
}

func (e *diagnosticError) Error() string          { return e.cause.Error() }
func (e *diagnosticError) Unwrap() error          { return e.cause }
func (e *diagnosticError) DiagnosticText() string { return e.summary }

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
