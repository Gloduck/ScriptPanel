//go:build linux || darwin

package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scriptpanel/internal/engine"
)

func sandboxProfile(t *testing.T, text string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	path := filepath.Join(home, ".profile")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestProfileStaticDeclarationsAndOverrides(t *testing.T) {
	t.Setenv("SCRIPTPANEL_TEST_ABSENT_REFERENCE", "")
	text := `# Original
FIRST='space and '; export FIRST
export FIRST="$SCRIPTPANEL_TEST_ABSENT_REFERENCE"
export ORIGINAL="quoted ' value"
export EMPTY= ESCAPED=a\ b
if true; then export CONDITIONAL=unexpected; fi
define_fn() { export IN_FUNCTION=unexpected; }
cat <<'DOCUMENT'
export IN_DOCUMENT=unexpected
DOCUMENT
export DYNAMIC=$(touch "$HOME/SHOULD_NEVER_EXECUTE")
`
	file := sandboxProfile(t, text)
	runtime := New()
	val := func(k string) (string, bool) {
		t.Helper()
		v, e := runtime.Call(context.Background(), "getEnv", Params{"name": k})
		if e != nil {
			t.Fatal(e)
		}
		m := v.(Params)
		s, _ := m["value"].(string)
		return s, m["exists"].(bool)
	}
	for _, k := range []string{"CONDITIONAL", "IN_FUNCTION", "IN_DOCUMENT"} {
		if _, ok := val(k); ok {
			t.Errorf("unexpected %s", k)
		}
	}
	for k, w := range map[string]string{"ESCAPED": "a b", "EMPTY": "", "FIRST": "", "ORIGINAL": "quoted ' value"} {
		if v, ok := val(k); v != w || !ok {
			t.Fatalf("%s=%q exists=%t", k, v, ok)
		}
	}
	if _, err := runtime.Call(context.Background(), "getEnv", Params{"name": "DYNAMIC"}); err == nil {
		t.Fatal("读取含命令替换的导出赋值应该报错")
	}
	apply := func(name string, p Params) {
		t.Helper()
		if _, e := runtime.Call(context.Background(), name, p); e != nil {
			t.Fatal(e)
		}
	}
	apply("setEnv", Params{"name": "ORIGINAL", "value": "override'\nline"})
	if got, _ := val("ORIGINAL"); got != "override'\nline" {
		t.Fatal(got)
	}
	apply("deleteEnv", Params{"name": "ORIGINAL"})
	if _, ok := val("ORIGINAL"); ok {
		t.Fatal("deleted external variable remains visible")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(file), "SHOULD_NEVER_EXECUTE")); !os.IsNotExist(err) {
		t.Fatal("executed a profile command")
	}
	data, _ := os.ReadFile(file)
	if !strings.HasPrefix(string(data), text) || !strings.Contains(string(data), "unset ORIGINAL") {
		t.Fatalf("bad overlay:\n%s", data)
	}
	apply("setEnv", Params{"name": "ORIGINAL", "value": "quoted ' value"})
	data, _ = os.ReadFile(file)
	if !strings.HasPrefix(string(data), text) || !strings.Contains(string(data), markerStart) {
		t.Fatalf("显式设置原字面值后应保留手写内容和管理区块：\n%s", data)
	}
	if got, ok := val("ORIGINAL"); !ok || got != "quoted ' value" {
		t.Fatalf("显式设置后的 ORIGINAL=%q", got)
	}
}
func TestProfileInheritsLoginPathOnlyWhenSourced(t *testing.T) {
	profile := sandboxProfile(t, "export PATH=\"${PATH}\"\n")
	t.Setenv("PATH", "/session-only:/bin")
	r := New()
	add := func(path, mode string) {
		t.Helper()
		_, err := r.Call(context.Background(), "setEnv", Params{"scope": "user", "name": "PATH", "value": path, "mode": mode})
		if err != nil {
			t.Fatal(err)
		}
	}
	add("/tools/new/", "prepend")
	add("/last item's", "append")
	data, _ := os.ReadFile(profile)
	if strings.Contains(string(data), "/session-only") {
		t.Fatal("persisted temporary PATH")
	}
	old := "/tools/other/../new:/custom:/bin"
	cmd := exec.Command("/bin/sh", "-c", `. "$1"; printf '%s' "$PATH"`, "sh", profile)
	cmd.Env = []string{"PATH=" + old}
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if got, want := string(b), "/tools/new/:/tools/other/../new:/custom:/bin:/last item's"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if !strings.Contains(r.environment["PATH"], "/session-only") {
		t.Fatal("session path lost")
	}
	v, err := r.Call(context.Background(), "getEnv", Params{"name": "PATH"})
	if err != nil {
		t.Fatal(err)
	}
	value := v.(Params)["value"].(string)
	if strings.Contains(value, "/session-only") || !strings.HasPrefix(value, "/tools/new/") || !strings.HasSuffix(value, "/last item's") {
		t.Fatalf("scoped PATH=%q", value)
	}
}

func TestExpandedEnvironmentDefinitionAndPathRollback(t *testing.T) {
	original := "export PATH=\"/tools:${PATH}\"\nexport Z_BASE='/old'\nexport LITERAL='$Z_BASE/lib'\nexport DYNAMIC=\"$Z_BASE/lib\"\n"
	file := sandboxProfile(t, original)
	t.Setenv("PATH", "/tools:/bin")
	t.Setenv("Z_BASE", "/old")
	r := New()
	ctx := context.Background()
	fresh := func(key string) string {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", `. "$1"; /usr/bin/printenv "$2"`, "sh", file, key)
		cmd.Env = []string{"PATH=/new:/bin"}
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(b))
		}
		return strings.TrimSuffix(string(b), "\n")
	}
	checkEnvDefinition(t, r, "user", "LITERAL", true, "$Z_BASE/lib", "$Z_BASE/lib", false)
	checkEnvDefinition(t, r, "user", "DYNAMIC", true, "/old/lib", "$Z_BASE/lib", true)
	setTestEnv(t, ctx, r, "user", "A_DEPENDENT", "setExpanded", "${Z_BASE}/$(echo BAD)/`echo BAD`")
	setTestEnv(t, ctx, r, "user", "Z_BASE", "set", "/new-base")
	if got := fresh("A_DEPENDENT"); got != "/new-base/$(echo BAD)/`echo BAD`" {
		t.Fatal(got)
	}
	snapshotPath := func(raw string) Params {
		t.Helper()
		out, err := r.Call(ctx, "getEnv", Params{"name": "PATH"})
		if err != nil || out.(Params)["rawValue"] != raw || out.(Params)["isExpanded"] != true {
			t.Fatalf("读取 PATH 原文为 %#v，错误=%v", out, err)
		}
		return out.(Params)
	}
	first := snapshotPath("/tools:${PATH}")
	setTestEnv(t, ctx, r, "user", "PATH", "append", "/first")
	second := snapshotPath("/tools:${PATH}:/first")
	setTestEnv(t, ctx, r, "user", "PATH", "prepend", "$Z_BASE/second")
	for _, target := range []string{"/not-declared", "$PATH"} {
		_, err := r.Call(context.Background(), "setEnv", Params{"name": "PATH", "mode": "remove", "value": target})
		if err == nil {
			t.Fatal("accepted remove", target)
		}
	}
	ctx = engine.RollbackContext(ctx)
	restoreTestEnv(t, ctx, r, "user", "PATH", second)
	if got := fresh("PATH"); got != "/tools:/new:/bin:/first" {
		t.Fatalf("shell partial rollback: %s", got)
	}
	if got := r.environment["PATH"]; got != "/tools:/bin:/first" {
		t.Fatalf("runtime partial rollback: %s", got)
	}
	restoreTestEnv(t, ctx, r, "user", "PATH", first)
	if got := fresh("PATH"); got != "/tools:/new:/bin" {
		t.Fatalf("shell full rollback: %s", got)
	}
	if got := r.environment["PATH"]; got != "/tools:/bin" {
		t.Fatalf("runtime full rollback: %s", got)
	}
}

func TestProfileAppendToSelfReferencingClassPath(t *testing.T) {
	file := sandboxProfile(t, "export CLASSPATH=\"/shared:${CLASSPATH}\"\n")
	t.Setenv("CLASSPATH", "/shared:/inherited")
	r := New()
	if _, err := r.Call(context.Background(), "setEnv", Params{"name": "CLASSPATH", "mode": "append", "value": "/new"}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `. "$1"; printf '%s' "$CLASSPATH"`, "sh", file)
	cmd.Env = []string{"CLASSPATH=/inherited"}
	got, err := cmd.CombinedOutput()
	const want = "/shared:/inherited:/new"
	if err != nil || string(got) != want || r.environment["CLASSPATH"] != want {
		t.Fatalf("新 shell 中 CLASSPATH=%q，本次运行=%q，错误=%v", got, r.environment["CLASSPATH"], err)
	}
}

func TestProfileReapplyExpanded(t *testing.T) {
	sandboxProfile(t, "")
	t.Setenv("SCRIPTPANEL_TEST_BASE", "/first")
	r := New()
	const name = "SCRIPTPANEL_TEST_JDK"
	const raw = "${SCRIPTPANEL_TEST_BASE}/jdk"
	ctx := context.Background()
	setTestEnv(t, ctx, r, "user", name, "setExpanded", raw)
	setTestEnv(t, ctx, r, "run", "SCRIPTPANEL_TEST_BASE", "set", "/second")
	setTestEnv(t, ctx, r, "user", name, "setExpanded", raw)
	if got := r.environment[name]; got != "/second/jdk" {
		t.Fatalf("本次运行重复写入后 %s=%q", name, got)
	}
	out, err := r.Call(context.Background(), "getEnv", Params{"scope": "user", "name": name})
	if err != nil || out.(Params)["value"] != "/first/jdk" {
		t.Fatalf("用户范围的原有引用展开后返回 %#v, %v", out, err)
	}
}

func TestProfileRemoveMatchesRawReference(t *testing.T) {
	for _, tc := range []struct {
		mode, value string
		expanded    bool
	}{
		{"set", "$JAVA_HOME/bin", false},
		{"setExpanded", "/jdk/bin", true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			sandboxProfile(t, "export JAVA_HOME='/jdk'\n")
			t.Setenv("JAVA_HOME", "/jdk")
			ctx := context.Background()
			r := New()
			setTestEnv(t, ctx, r, "user", "TEST_PATH", tc.mode, tc.value)
			setTestEnv(t, ctx, r, "user", "TEST_PATH", "append", "$JAVA_HOME/lib")
			raw := tc.value + ":$JAVA_HOME/lib"
			want := raw
			if tc.expanded {
				want = "/jdk/bin:/jdk/lib"
			}
			checkEnvDefinition(t, r, "user", "TEST_PATH", true, want, raw, tc.expanded)
			setTestEnv(t, ctx, r, "user", "TEST_PATH", "remove", "/jdk/lib")
			checkEnvDefinition(t, r, "user", "TEST_PATH", true, want, raw, tc.expanded)
			setTestEnv(t, ctx, r, "user", "TEST_PATH", "remove", "$JAVA_HOME/lib")
			setTestEnv(t, ctx, r, "user", "TEST_PATH", "remove", tc.value)
			saved := checkEnvDefinition(t, r, "user", "TEST_PATH", true, "", "", tc.expanded)
			setTestEnv(t, ctx, r, "user", "TEST_PATH", "set", "/replacement")
			restoreTestEnv(t, engine.RollbackContext(ctx), r, "user", "TEST_PATH", saved)
			checkEnvDefinition(t, New(), "user", "TEST_PATH", true, "", "", tc.expanded)
		})
	}
}

func TestProfilePathOperationsRequireScopedDefinition(t *testing.T) {
	const original = "# inherited PATH\n"
	file := sandboxProfile(t, original)
	t.Setenv("PATH", "/base")
	r := New()
	ctx := context.Background()
	for _, mode := range []string{"prepend", "append", "remove"} {
		if _, err := r.Call(ctx, "setEnv", Params{"name": "PATH", "mode": mode, "value": "/new"}); err == nil {
			t.Errorf("%s 接受了未定义的 PATH", mode)
		}
	}
	checkEnvDefinition(t, r, "user", "PATH", false, nil, nil, false)
	checkEnvDefinition(t, r, "run", "PATH", true, "/base", "/base", false)
	if data, err := os.ReadFile(file); err != nil || string(data) != original {
		t.Fatalf("拒绝变更后 profile=%q, %v", data, err)
	}
	saved := checkEnvDefinition(t, r, "user", "PATH", false, nil, nil, false)
	setTestEnv(t, ctx, r, "user", "PATH", "setExpanded", "${PATH}")
	restoreTestEnv(t, engine.RollbackContext(ctx), r, "user", "PATH", saved)
	checkEnvDefinition(t, r, "user", "PATH", false, nil, nil, false)
	checkEnvDefinition(t, r, "run", "PATH", true, "/base", "/base", false)
}

func TestRemovePersistentReferenceAfterRunPathChanged(t *testing.T) {
	profile := sandboxProfile(t, "# inherited PATH\n")
	t.Setenv("JAVA_HOME", "/old")
	t.Setenv("PATH", "/base")
	r := New()
	ctx := context.Background()
	setTestEnv(t, ctx, r, "user", "PATH", "setExpanded", "$JAVA_HOME/bin:${PATH}")
	setTestEnv(t, ctx, r, "run", "PATH", "set", "/new/bin:/alternate")
	setTestEnv(t, ctx, r, "run", "JAVA_HOME", "set", "/new")
	setTestEnv(t, ctx, r, "user", "PATH", "remove", "$JAVA_HOME/bin")
	if got := r.environment["PATH"]; got != "/new/bin:/alternate" {
		t.Fatalf("原文移除误改了运行内的字面目录：%q", got)
	}
	cmd := exec.Command("/bin/sh", "-c", `. "$1"; printf '%s' "$PATH"`, "sh", profile)
	cmd.Env = []string{"JAVA_HOME=/third", "PATH=/base"}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "/base" {
		t.Fatalf("移除后的新 shell 返回 %q, %v", out, err)
	}
}

func TestLoginSkipsInvalidExpandedPathItem(t *testing.T) {
	file := sandboxProfile(t, "# inherited PATH\n")
	t.Setenv("JDK_BIN", "/initial")
	t.Setenv("PATH", "/base")
	r := New()
	setTestEnv(t, context.Background(), r, "user", "PATH", "setExpanded", "$JDK_BIN:${PATH}:$JDK_BIN/lib")
	for _, tc := range []struct{ bin, want string }{
		{"", "/base:/lib"}, {"/first:/second", "/base"}, {"/new", "/new:/base:/new/lib"},
	} {
		cmd := exec.Command("/bin/sh", "-c", `. "$1"; printf '%s' "$PATH"`, "sh", file)
		cmd.Env = []string{"JDK_BIN=" + tc.bin, "PATH=/base"}
		if got, err := cmd.CombinedOutput(); err != nil || string(got) != tc.want {
			t.Fatalf("JDK_BIN=%q 时 PATH=%q，期望 %q, %v", tc.bin, got, tc.want, err)
		}
	}
}

func TestDeleteMissingPersistentEnvKeepsInheritedValue(t *testing.T) {
	const original = "# no declaration\n"
	path := sandboxProfile(t, original)
	const key = "SCRIPTPANEL_INHERITED_ONLY"
	t.Setenv(key, "inherited")
	r := New()
	out, err := r.Call(context.Background(), "deleteEnv", Params{"scope": "user", "name": key})
	if err != nil || out.(Params)["removed"] != false || r.environment[key] != "inherited" {
		t.Fatalf("删除缺失变量后返回 %#v，当前值 %q, %v", out, r.environment[key], err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != original {
		t.Fatalf("profile 内容 %q, %v", got, err)
	}
}

func TestProfileExpandedEditAfterDependencyChanges(t *testing.T) {
	const ref = "$SDK_ROOT/lib"
	const anchor = "$SEARCH"
	for _, tc := range []struct{ name, mode, was, operand, want string }{
		{"sameSet", "setExpanded", ref, ref, "/new/lib"},
		{"sameSetSelf", "setExpanded", ref + ":" + anchor, ref + ":" + anchor, "/new/lib:/old/lib:/base"},
		{"samePrepend", "prepend", ref + ":" + anchor, ref, "/new/lib:/old/lib:/base"},
		{"sameAppend", "append", anchor + ":" + ref, ref, "/old/lib:/base:/new/lib"},
		{"moveToFront", "prepend", anchor + ":" + ref, ref, "/new/lib:/old/lib:/base"},
		{"moveToBack", "append", ref + ":" + anchor, ref, "/old/lib:/base:/new/lib"},
		{"removeFirst", "remove", ref + ":" + anchor + ":/old/lib", ref, "/old/lib:/base:/old/lib"},
		{"removeBothSides", "remove", ref + ":" + anchor + ":" + ref, ref, "/old/lib:/base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := "# original\nexport SDK_ROOT=/old\nexport SEARCH=\"" + tc.was + "\"\n"
			file := sandboxProfile(t, original)
			shellValue := func(repeat bool) string {
				t.Helper()
				script := `. "$1"; printf '%s' "$SEARCH"`
				if repeat {
					script = `. "$1"; . "$1"; printf '%s' "$SEARCH"`
				}
				cmd := exec.Command("/bin/sh", "-c", script, "sh", file)
				cmd.Env = []string{"PATH=/usr/bin:/bin", "SEARCH=/old/lib:/base"}
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("source: %s, %v", out, err)
				}
				return string(out)
			}
			old := shellValue(false)
			t.Setenv("SDK_ROOT", "/old")
			t.Setenv("SEARCH", "/old/lib:/base")
			r := New()
			r.environment["SEARCH"] = old
			ctx := context.Background()
			root := checkEnvDefinition(t, r, "user", "SDK_ROOT", true, "/old", "/old", false)
			setTestEnv(t, ctx, r, "user", "SDK_ROOT", "set", "/new")
			prior, err := r.Call(ctx, "getEnv", Params{"name": "SEARCH"})
			if err != nil || prior.(Params)["rawValue"] != tc.was || prior.(Params)["isExpanded"] != true {
				t.Fatalf("读取 SEARCH 原文得到 %#v，错误=%v", prior, err)
			}
			setTestEnv(t, ctx, r, "user", "SEARCH", tc.mode, tc.operand)
			scoped, err := r.Call(ctx, "getEnv", Params{"name": "SEARCH"})
			if err != nil || scoped.(Params)["value"] != tc.want {
				t.Errorf("持久范围 getEnv=%v，期望 %q, %v", scoped, tc.want, err)
			}
			if got := shellValue(false); got != tc.want || r.environment["SEARCH"] != tc.want {
				t.Errorf("登录 SEARCH=%q，运行内 %q，期望 %q", got, r.environment["SEARCH"], tc.want)
			}
			if got := shellValue(true); got != tc.want {
				t.Errorf("重复载入后 SEARCH=%q，期望 %q", got, tc.want)
			}
			ctx = engine.RollbackContext(ctx)
			restoreTestEnv(t, ctx, r, "user", "SEARCH", prior.(Params))
			restoreTestEnv(t, ctx, r, "user", "SDK_ROOT", root)
			got, err := os.ReadFile(file)
			if err != nil || string(got) != original || shellValue(false) != old || r.environment["SEARCH"] != old {
				t.Fatalf("回滚后 profile=%q，运行内 SEARCH=%q，旧值=%q, %v", got, r.environment["SEARCH"], old, err)
			}
		})
	}
}

func TestProfileReappliesLiteralDeclarationsAfterConditional(t *testing.T) {
	for _, tc := range []struct{ mode, initial, later, item, want string }{
		{"set", "x", "y", "x", "x"},
		{"prepend", "/jdk:/base", "/other:/jdk:/jdk:/keep", "/jdk", "/jdk:/other:/keep"},
		{"append", "/base:/jdk", "/other:/jdk:/jdk:/keep", "/jdk", "/other:/keep:/jdk"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			original := fmt.Sprintf("export ITEM='%s'\nif true; then export ITEM='%s'; fi\n", tc.initial, tc.later)
			file := sandboxProfile(t, original)
			t.Setenv("ITEM", tc.later)
			r := New()
			ctx := context.Background()
			saved, err := r.Call(ctx, "getEnv", Params{"name": "ITEM"})
			if err != nil {
				t.Fatal(err)
			}
			setTestEnv(t, ctx, r, "user", "ITEM", tc.mode, tc.item)
			shell := exec.Command("/bin/sh", "-c", `. "$1"; printf '%s' "$ITEM"`, "sh", file)
			got, err := shell.CombinedOutput()
			if err != nil || string(got) != tc.want || r.environment["ITEM"] != tc.want {
				t.Fatalf("shell ITEM=%q，运行内 %q，期望 %q，%v", got, r.environment["ITEM"], tc.want, err)
			}
			restoreTestEnv(t, engine.RollbackContext(ctx), r, "user", "ITEM", saved.(Params))
			data, err := os.ReadFile(file)
			if err != nil || string(data) != original || r.environment["ITEM"] != tc.later {
				t.Fatalf("撤销后 profile=%q，运行内 ITEM=%q，%v", data, r.environment["ITEM"], err)
			}
		})
	}
}
