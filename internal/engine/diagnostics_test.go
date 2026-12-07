package engine

import (
	"context"
	"errors"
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

func TestDiagnosticStackKeepsFirstHandlerAndSafeSummary(t *testing.T) {
	err := WithDiagnostic(errors.New("private-test-value"), "safe reason")
	outer := fmt.Errorf("outer: %w", err)
	log := DiagnosticLogText(outer)
	if !strings.HasPrefix(log, "safe reason\n") || strings.Contains(log, "private-test-value") ||
		!strings.Contains(log, "TestDiagnosticStackKeepsFirstHandlerAndSafeSummary") ||
		strings.Contains(log, "engine.DiagnosticLogText") {
		t.Fatalf("意外的诊断栈: %s", log)
	}
	if TraceError(outer) != outer || DiagnosticTextForLocale(outer, "zh") != "safe reason" {
		t.Fatal("外层丢失了原始调用栈或安全摘要")
	}
	if msg := DiagnosticLogText(context.Canceled); strings.Contains(msg, "\n") {
		t.Fatal("主动取消不应产生错误栈")
	}
}

func TestEnglishLogRetainsLocalizedFormError(t *testing.T) {
	const secret = "private-test-value"
	field := Field{Key: "size", Kind: "number"}
	_, err := SubmitLocalized([]Field{field}, map[string]any{"size": secret}, "zh")
	if err == nil || !strings.Contains(err.Error(), "无效的 number 值") {
		t.Fatalf("表单校验提示未保留界面语言：%v", err)
	}
	for _, cause := range []error{err, errors.Join(errors.New("private-sibling-detail"), err)} {
		log := DiagnosticLogText(cause)
		if !strings.HasPrefix(log, "Field size (number) failed validation\n") || strings.Contains(log, secret) || strings.Contains(log, "private-sibling-detail") {
			t.Fatalf("日志应使用英文安全摘要：%s", log)
		}
		if got := DiagnosticText(cause); got != "Field size (number) failed validation" {
			t.Fatalf("默认摘要应使用英文：%s", got)
		}
		if got := DiagnosticTextForLocale(cause, "zh"); got != "字段 size (number) 校验失败" {
			t.Fatalf("界面应保留中文摘要：%s", got)
		}
	}
}
