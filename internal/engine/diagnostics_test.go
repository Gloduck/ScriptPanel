package engine

import (
	"fmt"
	"strings"
	"testing"
)

func TestDiagnosticsOmitExpressionAndFieldValues(t *testing.T) {
	const secret = "private-test-value"
	_, exprErr := NewExpressions().Eval(`parseJson("private-test-value")`, nil)
	_, fieldErr := Submit([]Field{{Key: "size", Kind: "number"}}, map[string]any{"size": secret})
	for _, err := range []error{exprErr, fieldErr} {
		if err == nil || !strings.Contains(err.Error(), secret) {
			t.Fatalf("缺少原始错误：%v", err)
		}
		summary := DiagnosticText(fmt.Errorf("参数: %w", err))
		if summary == "" || strings.Contains(summary, secret) {
			t.Fatalf("日志摘要：%q", summary)
		}
	}
}
