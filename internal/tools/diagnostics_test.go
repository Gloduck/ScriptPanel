package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
)

type failedTransport struct{ err error }

func (t failedTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, t.err }

type statusTransport int

func (status statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: int(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader("private response")), Request: r}, nil
}

func TestHTTPStatusDiagnosticLevels(t *testing.T) {
	runtime := New()
	for _, tc := range []struct {
		status int
		level  logging.Level
	}{{200, logging.Off}, {404, logging.Warn}, {503, logging.Error}} {
		seen := logging.Off
		runtime.OnDiagnostic = func(level logging.Level, message string) {
			seen = level
			if !strings.HasPrefix(message, fmt.Sprintf("httpRequest: HTTP %d\n", tc.status)) ||
				!strings.Contains(message, ".sendRequest") || strings.Contains(message, "private") {
				t.Errorf("HTTP 诊断应记录状态和调用栈并隐藏请求及响应内容：%q", message)
			}
		}
		client := &http.Client{Transport: statusTransport(tc.status)}
		response, err := runtime.sendRequest(context.Background(), client, Params{"url": "https://example.org/?token=private", "method": "GET"})
		if err != nil || seen != tc.level || response.(map[string]any)["statusCode"] != tc.status {
			t.Errorf("status=%d level=%d err=%v", tc.status, seen, err)
		}
	}
}

func TestRequestDiagnosticOmitsURLAndResponse(t *testing.T) {
	const secret = "diagnostic-private-value"
	cause := fmt.Errorf("malformed HTTP response %q", secret)
	client := &http.Client{Transport: failedTransport{cause}}
	_, err := New().sendRequest(context.Background(), client, Params{"url": "https://example.org/file?token=" + secret, "method": "GET"})
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), secret) {
		t.Fatalf("请求错误丢失原始原因：%v", err)
	}
	diagnostic := engine.DiagnosticText(err)
	if !strings.Contains(diagnostic, "example.org") || strings.Contains(diagnostic, secret) || strings.Contains(diagnostic, "token=") {
		t.Fatalf("日志摘要：%q", diagnostic)
	}
}

func TestCommandDiagnosticOmitsStderr(t *testing.T) {
	const child = "SCRIPTPANEL_DIAGNOSTIC_TEST_CHILD"
	const secret = "private command output"
	if os.Getenv(child) == "1" {
		fmt.Fprintln(os.Stderr, secret)
		os.Exit(7)
	}
	t.Setenv(child, "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := New()
	r.OnDiagnostic = func(_ logging.Level, message string) {
		if strings.Contains(message, secret) {
			t.Errorf("诊断日志包含命令的标准错误：%q", message)
		}
	}
	result, err := r.Call(context.Background(), "runCommand", Params{"command": exe, "args": []any{"-test.run=^TestCommandDiagnosticOmitsStderr$"}})
	if err != nil {
		t.Fatal(err)
	}
	out := result.(Params)
	if out["exitCode"] != 7 || out["stderr"] != secret+"\n" {
		t.Fatalf("步骤输出与命令结果不符：%#v", out)
	}
}
