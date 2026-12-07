package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadRulesFromNestedDirectory(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "group", "nested")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	const first = `id: hello
functions:
  - id: greet
    steps:
      - id: done
        finish: {result: success, message: Hello}
`
	const second = `id: calculation
functions:
  - id: run
    steps:
      - {id: total, value: {expr: '1 + 2'}}
      - id: result
        finish: {result: success, message: {expr: 'if(steps.total == 3, "Three", "Wrong")'}}
`
	for path, data := range map[string]string{
		filepath.Join(dir, "hello.yaml"):         first,
		filepath.Join(nested, "calculation.yml"): second,
		filepath.Join(nested, "notes.txt"):       "unrelated plain text",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := LoadRules(LocalFileSystem{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	for _, rule := range rules {
		if len(rule.Functions) != 1 {
			t.Fatalf("%s: got %d functions", rule.ID, len(rule.Functions))
		}
		tools := &calls{}
		result := Run(context.Background(), rule.Functions[0], "en", silentForms{}, tools)
		if result.Status != "success" || len(tools.names) != 0 {
			t.Fatalf("%s: result=%+v, tools=%v", rule.ID, result, tools.names)
		}
		results[rule.ID] = result.Message
	}
	if want := map[string]string{"hello": "Hello", "calculation": "Three"}; !reflect.DeepEqual(results, want) {
		t.Fatalf("loaded rules: %v, want %v", results, want)
	}
	if err := os.WriteFile(filepath.Join(nested, "duplicate.yml"), []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRules(LocalFileSystem{}, dir); err == nil || !strings.Contains(err.Error(), "duplicate tool ID hello") {
		t.Fatalf("expected duplicate rule error, got %v", err)
	}
}

func TestExpressions(t *testing.T) {
	e := NewExpressions()
	steps := map[string]any{"packages": map[string]any{"@opencode/cli": true}}
	cases := map[string]any{
		`if(steps.packages["@opencode/cli"], "found", parseJson("invalid"))`: "found",
		`false && parseJson("invalid")`:                                      false,
		`steps.missing == null || !true`:                                     true,
		`parseJson('{"result":[{"id":"样本"}]}').result[0].id`:                 "样本",
		`8388608 / 1024`:                float64(8192),
		`stringLength("😀文")`:            2,
		`concat("one", "", "/", "two")`: "one/two",
		`pathEquals("windows", "C:/First/../SDK/bin//", "c:/sdk/bin")`:     true,
		`pathEquals("windows", "//server/share/../A", "//SERVER/share/a")`: true,
		`pathEquals("linux", "/x/../SDK", "/sdk")`:                         false,
		`pathEquals("macos", "/x/./bin/", "/x/bin")`:                       true,
		`pathEquals("linux", null, "")`:                                    false,
		`pathEquals("linux", "", ".")`:                                     false,
		`pathJoin("windows","C:\\jdk","..","build","bin/java")`:            `C:\build\bin\java`,
		`pathJoin("windows","\\\\server\\share","..","bin")`:               `\\server\share\bin`,
		`fileName("linux","/data/jdk.TAR.GZ",".gz",".tar.gz")`:             "jdk",
		`decodeText(encodeText("汉字", "GBK"), "GBK")`:                       "汉字",
		`executableName("windows","tool.cmd")`:                             "tool.cmd",
		`executableName("windows","java")`:                                 "java.exe",
	}
	for expr, want := range cases {
		got, err := e.Eval(expr, steps)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v (%v), want %v", expr, got, err, want)
		}
	}
	for _, expr := range []string{`parseJson("{")`, `encodeText("汉","ascii")`, `steps.packages.Run()`, `eval("anything")`, `concat("one")`, `concat("one", 2)`, `pathEquals("bsd", null, null)`, `pathEquals("linux", 42, "")`} {
		if _, err := e.Eval(expr, steps); err == nil {
			t.Errorf("invalid expression succeeded: %s", expr)
		}
	}
}

func TestRegexExtract(t *testing.T) {
	e := NewExpressions()
	steps := map[string]any{"version": map[string]any{"stdout": "准备就绪\ncodex-cli 0.167.0\n"}}
	for expr, want := range map[string]any{
		`regexExtract(steps.version.stdout, '^codex-cli[[:blank:]]+([0-9]+[.][0-9]+[.][0-9]+)[[:space:]]*$', 1)`: "0.167.0",
		`regexExtract("前ab后", "a|ab")`:          "ab",
		`regexExtract("a ab", "ab|a", 0)`:       "a",
		`regexExtract("甲乙", "((甲)(乙))", 3)`:     "乙",
		`regexExtract("b", "(a)?b", 1)`:         nil,
		`regexExtract("b", "(a*)b", 1)`:         "",
		`regexExtract("", "")`:                  "",
		`regexExtract("ABC", "abc")`:            nil,
		`regexExtract("a\nb", "a.b")`:           nil,
		`regexExtract("a\nb", "a[^x]b")`:        nil,
		`regexExtract("a\nb", "a[[:space:]]b")`: "a\nb",
		`regexExtract("a\nb\nc", "^b$")`:        "b",
	} {
		got, err := e.Eval(expr, steps)
		if err != nil || got != want {
			t.Errorf("%s: got %#v (%v), want %#v", expr, got, err, want)
		}
	}
	for _, expr := range []string{
		`regexExtract("x")`, `regexExtract("x", "x", 0, 0)`,
		`regexExtract(1, "x")`, `regexExtract("x", null)`,
		`regexExtract("x", "(")`, `regexExtract("x", "(?i)x")`,
		`regexExtract("x", "x", -1)`, `regexExtract("x", "x", 0.5)`, `regexExtract("x", "x", "0")`,
		`regexExtract("x", "y", 1)`, `regexExtract("x", "(x)", 2)`,
	} {
		if _, err := e.Eval(expr, nil); err == nil {
			t.Errorf("invalid expression succeeded: %s", expr)
		}
	}
}

func TestEqualsIgnoreCase(t *testing.T) {
	e := NewExpressions()
	for expr, want := range map[string]bool{
		`equalsIgnoreCase("Temurin", "TEMURIN")`: true,
		`equalsIgnoreCase("Σ", "ς")`:             true,
		`equalsIgnoreCase("", "")`:               true,
		`equalsIgnoreCase("", "x")`:              false,
		`equalsIgnoreCase(" JAVA", "java")`:      false,
		`equalsIgnoreCase("x.", "X")`:            false,
		`equalsIgnoreCase("Straße", "STRASSE")`:  false,
	} {
		got, err := e.Eval(expr, nil)
		if err != nil || got != want {
			t.Errorf("%s = %v, %v，期望 %t", expr, got, err, want)
		}
	}
	for _, expr := range []string{
		`equalsIgnoreCase()`, `equalsIgnoreCase("x")`, `equalsIgnoreCase("a", "b", "c")`,
		`equalsIgnoreCase(1, "1")`, `equalsIgnoreCase("true", true)`, `equalsIgnoreCase(null, "")`,
	} {
		if _, err := e.Eval(expr, nil); err == nil {
			t.Errorf("接受了无效表达式 %s", expr)
		}
	}
}

func TestPathListContains(t *testing.T) {
	e := NewExpressions()
	for expr, want := range map[string]bool{
		`pathListContains("linux", "/foo:${JAVA_HOME}/bin:${PATH}", "${JAVA_HOME}/bin")`: true,
		`pathListContains("linux", "${JAVA_HOME}/bin:${PATH}", "$JAVA_HOME/bin")`:        false,
		`pathListContains("linux", "$JAVA_HOME/bin:$PATH", "/opt/java/bin")`:             false,
		`pathListContains("linux", "/opt/jdk/bin-old:/bin", "/opt/jdk/bin")`:             false,
		`pathListContains("macos", "/JDK/tools/../bin:/usr/bin", "/JDK/bin/")`:           true,
		`pathListContains("macos", "/JDK/bin:/usr/bin", "/jdk/bin")`:                     false,
		`pathListContains("windows", "%Java_Home%\\bin;C:\\Tools", "%JAVA_HOME%\\BIN")`:  true,
		`pathListContains("windows", "C:\\JDK\\bin;C:\\Tools", "c:/jdk/bin")`:            true,
		`pathListContains("windows", "C:\\JDK\\binary;C:\\Tools", "c:/jdk/bin")`:         false,
		`pathListContains("linux", "::/bin:", "")`:                                       false,
	} {
		got, err := e.Eval(expr, nil)
		if err != nil || got != want {
			t.Errorf("%s = %v，错误=%v，期望 %t", expr, got, err, want)
		}
	}
	for _, expr := range []string{
		`pathListContains("unsupported", "/bin", "/bin")`,
		`pathListContains("linux", null, "/bin")`,
	} {
		if _, err := e.Eval(expr, nil); err == nil {
			t.Errorf("接受了无效表达式 %s", expr)
		}
	}
}

type silentForms struct{}

func (silentForms) Form(context.Context, string, string, []Field) (map[string]any, error) {
	return nil, context.Canceled
}
func (silentForms) Progress(string, string, string) {}

type calls struct {
	names      []string
	cleanupErr error
}

func (c *calls) Call(ctx context.Context, name string, params map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.names = append(c.names, name)
	if name == "install" {
		OnStepRollback(ctx, func() error {
			c.names = append(c.names, "uninstall")
			return nil
		})
	}
	if name == "abort" {
		return nil, context.Canceled
	}
	if name == "broken" {
		return nil, errors.New("undo failure")
	}
	return params, nil
}
func (c *calls) CleanupSuccess() error { return c.cleanupErr }
func TestCancellationRollsBackInReverseAndCollectsErrors(t *testing.T) {
	rule, err := ParseRule([]byte(`
id: test
functions:
  - id: run
    steps:
      - {id: a, use: save}
      - {id: undoA, use: restore, rollbackFor: a}
      - {id: absent, when: false, use: save}
      - {id: skip, use: never, rollbackFor: absent}
      - {id: b, use: abort}
      - {id: undoB, use: broken, rollbackFor: b, rollbackForStatus: [failed, cancelled]}
`))
	if err != nil {
		t.Fatal(err)
	}
	runtime := &calls{}
	out := Run(context.Background(), rule.Functions[0], "zh", silentForms{}, runtime)
	want := []string{"save", "abort", "broken", "restore"}
	if out.Status != "cancelled" || len(out.RollbackErrors) != 1 || !reflect.DeepEqual(runtime.names, want) {
		t.Fatalf("%+v calls=%v", out, runtime.names)
	}
	if out.Message != "" || !strings.Contains(strings.Join(out.Diagnostics, "\n"), "Rollback undoB failed: undo failure") {
		t.Fatalf("取消后的结果正文 %q，诊断 %v", out.Message, out.Diagnostics)
	}
}

func TestFailedStepProvidesDiagnosticWithoutResultMessage(t *testing.T) {
	rule, err := ParseRule([]byte(`id: test
functions:
  - id: run
    steps:
      - {id: request, use: broken}
      - {id: undo, rollbackFor: request, rollbackForStatus: failed, use: restore}
      - {id: unreachable, finish: {result: success, message: 意外执行}}
`))
	if err != nil {
		t.Fatal(err)
	}
	runtime := &calls{}
	out := Run(context.Background(), rule.Functions[0], "zh", silentForms{}, runtime)
	if out.Status != "failed" || out.Message != "" || !strings.Contains(strings.Join(out.Diagnostics, "\n"), "Step request: undo failure") {
		t.Fatalf("运行结果 %+v", out)
	}
	if _, exists := out.Outputs["request"]; exists || !reflect.DeepEqual(runtime.names, []string{"broken", "restore"}) {
		t.Fatalf("失败步骤输出 %+v，实际调用 %v", out.Outputs, runtime.names)
	}
}

func TestFinishMessageAndCleanupDiagnostics(t *testing.T) {
	rule, err := ParseRule([]byte(`id: test
functions:
  - id: failed
    steps:
      - {id: setup, value: ok}
      - {id: undo, rollbackFor: setup, use: broken}
      - {id: done, finish: {result: failed, message: 安装失败}}
  - id: success
    steps:
      - {id: done, finish: {result: success, message: 安装成功}}
`))
	if err != nil {
		t.Fatal(err)
	}
	failed := Run(context.Background(), rule.Functions[0], "zh", silentForms{}, &calls{})
	if failed.Status != "failed" || failed.Message != "安装失败" || !strings.Contains(strings.Join(failed.Diagnostics, "\n"), "Rollback undo failed: undo failure") {
		t.Fatalf("失败结果与回滚提示：%+v", failed)
	}
	cleanup := Run(context.Background(), rule.Functions[1], "zh", silentForms{}, &calls{cleanupErr: errors.New("cleanup detail")})
	if cleanup.Status != "failed" || cleanup.Message != "" || !strings.Contains(strings.Join(cleanup.Diagnostics, "\n"), "Could not clean up temporary directories: cleanup detail") {
		t.Fatalf("清理失败：%+v", cleanup)
	}
}

func TestInstalledStepRollsBackIfCleanupFails(t *testing.T) {
	rule, err := ParseRule([]byte(`id: test
functions:
  - id: run
    steps:
      - {id: unpack, use: install}
      - {id: setup, use: configure}
      - {id: undoSetup, rollbackFor: setup, use: restore}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"success", "failed"} {
		t.Run(status, func(t *testing.T) {
			rt := &calls{}
			if status == "failed" {
				rt.cleanupErr = errors.New("cleanup failed")
			}
			result := Run(context.Background(), rule.Functions[0], "zh", silentForms{}, rt)
			want := []string{"install", "configure"}
			if status != "success" {
				want = append(want, "restore", "uninstall")
			}
			if result.Status != status || !reflect.DeepEqual(rt.names, want) {
				t.Fatalf("结果 %+v，实际调用 %v", result, rt.names)
			}
		})
	}
}
