package tools

import (
	"context"
	"path/filepath"
	"testing"
)

func TestGrantPathAccessInvalidArguments(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"path", ""}, {"path", filepath.Join(dir, "missing")}, {"path", 1},
		{"to", "group"}, {"to", 1}, {"access", "write"}, {"access", 1},
		{"recursive", "true"}, {"user", "unexpected"},
	} {
		params := Params{"path": dir, "to": "owner", "access": "read"}
		params[tc.key] = tc.value
		if _, err := New().Call(context.Background(), "grantPathAccess", params); err == nil {
			t.Errorf("应拒绝参数 %v", params)
		}
	}
	for _, params := range []Params{
		{"path": dir, "to": "user", "access": "read"},
		{"path": dir, "to": "user", "user": "", "access": "read"},
		{"path": dir, "to": "user", "user": "scriptpanel-missing-test-user", "access": "read"},
		{"path": dir, "to": "allUsers", "user": "unexpected", "access": "read"},
	} {
		if _, err := New().Call(context.Background(), "grantPathAccess", params); err == nil {
			t.Errorf("应拒绝参数 %v", params)
		}
	}
}

func grantPathChanged(t *testing.T, params Params, want bool) {
	t.Helper()
	result, err := New().Call(context.Background(), "grantPathAccess", params)
	out, ok := result.(Params)
	if err != nil || !ok || out["changed"] != want {
		t.Fatalf("grantPathAccess(%v) = %#v, %v；期望 changed=%t", params, result, err, want)
	}
}
