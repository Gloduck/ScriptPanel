package tools

import (
	"context"
	"maps"
	"os"
	"runtime"
	"testing"
)

func checkEnvDefinition(t *testing.T, r *Runtime, scope, name string, exists bool, value, raw any, expanded bool) Params {
	t.Helper()
	out, err := r.Call(context.Background(), "getEnv", Params{"scope": scope, "name": name})
	want := Params{"exists": exists, "value": value, "rawValue": raw, "isExpanded": expanded}
	if err != nil || !maps.Equal(out.(Params), want) {
		t.Fatalf("getEnv(%s, %s)=%#v，期望 %#v，错误=%v", scope, name, out, want, err)
	}
	return out.(Params)
}

func setTestEnv(t *testing.T, ctx context.Context, r *Runtime, scope, name, mode string, value any) {
	t.Helper()
	out, err := r.Call(ctx, "setEnv", Params{"scope": scope, "name": name, "mode": mode, "value": value})
	if err != nil || !maps.Equal(out.(Params), Params{"scope": scope}) {
		t.Fatalf("setEnv(%s, %s, %s)=%#v，错误=%v", scope, name, mode, out, err)
	}
}

func restoreTestEnv(t *testing.T, ctx context.Context, r *Runtime, scope, name string, saved Params) {
	t.Helper()
	mode := "set"
	if saved["isExpanded"] == true {
		mode = "setExpanded"
	}
	setTestEnv(t, ctx, r, scope, name, mode, saved["rawValue"])
}

func TestSingleEnvValueAndExpansion(t *testing.T) {
	ctx := context.Background()
	r := New()
	r.environment["SCRIPTPANEL_VAR_BASE"] = "base"
	ref := "$SCRIPTPANEL_VAR_BASE"
	if runtime.GOOS == "windows" {
		ref = "%scriptpanel_var_base%"
	}
	const key = "SCRIPTPANEL_TEST_RUNTIME_VALUE"
	delete(r.environment, key)
	checkEnvDefinition(t, r, "run", key, false, nil, nil, false)
	for _, tc := range []struct {
		mode   string
		value  any
		exists bool
		want   any
	}{
		{"set", "", true, ""},
		{"setExpanded", "", true, ""},
		{"set", ref, true, ref},
		{"setExpanded", ref + "/bin", true, "base/bin"},
		{"set", nil, false, nil},
	} {
		setTestEnv(t, ctx, r, "run", key, tc.mode, tc.value)
		checkEnvDefinition(t, r, "run", key, tc.exists, tc.want, tc.want, false)
	}
	for _, params := range []Params{
		{"changes": []any{}},
		{"expanded": true, "value": "test"},
		{"mode": "setExpanded", "value": nil},
		{"mode": "prependPath", "value": "test"},
		{"mode": "appendPath", "value": "test"},
		{"mode": "removePath", "value": "test"},
		{"mode": "unsetIfPathEquals", "value": "test"},
		{"mode": "prependPathExpanded", "value": "test"},
	} {
		params["scope"], params["name"] = "run", key
		if _, err := r.Call(ctx, "setEnv", params); err == nil {
			t.Errorf("接受了无效参数 %#v", params)
		}
	}
}

func TestRunEnvironmentPathModes(t *testing.T) {
	r := New()
	ctx := context.Background()
	const key = "SCRIPTPANEL_TEST_RUNTIME_PATH"
	delete(r.environment, key)
	sep := string(os.PathListSeparator)
	for _, mode := range []string{"prepend", "append", "remove"} {
		if _, err := r.Call(ctx, "setEnv", Params{"scope": "run", "name": key, "mode": mode, "value": "new"}); err == nil {
			t.Errorf("%s 接受了未定义变量", mode)
		}
	}
	for _, tc := range []struct{ mode, item, want string }{
		{"set", "", ""},
		{"prepend", "first", "first"},
		{"append", "last", "first" + sep + "last"},
		{"append", "first", "last" + sep + "first"},
		{"prepend", "first", "first" + sep + "last"},
		{"remove", "absent", "first" + sep + "last"},
		{"remove", "last", "first"},
		{"remove", "first", ""},
	} {
		setTestEnv(t, ctx, r, "run", key, tc.mode, tc.item)
		checkEnvDefinition(t, r, "run", key, true, tc.want, tc.want, false)
	}
}

func TestRunExpandedSetUsesCurrentValue(t *testing.T) {
	r := New()
	const key = "SP_REBIND_CHECK"
	r.environment[key] = "base"
	self := "$" + key
	if runtime.GOOS == "windows" {
		self = "%" + key + "%"
	}
	sep := string(os.PathListSeparator)
	for _, want := range []string{"new" + sep + "base", "new" + sep + "new" + sep + "base"} {
		setTestEnv(t, context.Background(), r, "run", key, "setExpanded", "new"+sep+self)
		checkEnvDefinition(t, r, "run", key, true, want, want, false)
	}
}
