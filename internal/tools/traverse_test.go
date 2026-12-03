package tools

import (
	"context"
	"maps"
	"testing"
)

func checkTraversal(t *testing.T, path, subject string, want any) Params {
	t.Helper()
	r := New()
	params := Params{"path": path}
	call := func() Params {
		t.Helper()
		out, err := r.Call(context.Background(), "checkPathAccess", params)
		if err != nil {
			t.Fatal(err)
		}
		return out.(Params)
	}
	base := call()
	for _, field := range []string{"canTraverse", "canExecute"} {
		if _, exists := base[field]; exists {
			t.Fatalf("省略 traverseFor 时出现了 %s", field)
		}
	}
	params["traverseFor"] = subject
	out := call()
	if got, exists := out["canTraverse"]; !exists || got != want {
		t.Fatalf("%s (%s) canTraverse=%#v（存在=%t），期望 %#v", path, subject, got, exists, want)
	}
	delete(out, "canTraverse")
	result := maps.Clone(out)
	delete(out, "canExecute")
	if !maps.Equal(base, out) {
		t.Fatalf("其他字段发生变化：%v -> %v", base, out)
	}
	return result
}

func TestCheckPathAccessTraverseArguments(t *testing.T) {
	for _, value := range []any{nil, "", "owner", "AllUsers", 1, true} {
		_, err := New().Call(context.Background(), "checkPathAccess", Params{"path": t.TempDir(), "traverseFor": value})
		if err == nil {
			t.Errorf("应拒绝 traverseFor=%#v", value)
		}
	}
}
