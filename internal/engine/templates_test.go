package engine

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestTemplateDeclarationsAndCallsAreCheckedAtLoad(t *testing.T) {
	for _, tc := range []struct{ templates, call string }{
		{"[]", "[]"},
		{"{'': {steps: []}}", "[]"},
		{"{t: {steps: []}, t: {steps: []}}", "[]"},
		{"{t: {inputs: [x, x], steps: []}}", "[]"},
		{"{t: {inputs: ['  '], steps: []}}", "[]"},
		{"{t: {steps: [], outputs: []}}", "[]"},
		{"{t: {steps: []}}", "[{id: a, call: missing}]"},
		{"{t: {inputs: [x], steps: []}}", "[{id: a, call: t}]"},
		{"{t: {steps: []}}", "[{id: a, call: t, params: {x: 1}}]"},
		{"{t: {steps: []}}", "[{id: a, call: t, use: also}]"},
		{"{t: {steps: [{id: a, call: unknown}]}}", "[]"},
		{"{t: {steps: [{id: a, call: u}]}, u: {steps: [{id: b, call: t}]}}", "[]"},
		{"{t: {steps: [{id: undo, use: x, rollbackFor: outer}]}}", "[{id: outer, value: ok}]"},
	} {
		raw := fmt.Sprintf("id: rule\ntemplates: %s\nfunctions: [{id: f, steps: %s}]\n", tc.templates, tc.call)
		if _, err := ParseRule([]byte(raw)); err == nil {
			t.Errorf("接受了无效的规则：%s", raw)
		}
	}
}

type templateRuntime struct {
	calls
	trace []string
}

func (r *templateRuntime) Call(ctx context.Context, name string, params map[string]any) (any, error) {
	if v, ok := params["trace"].(string); ok {
		r.trace = append(r.trace, v)
	}
	return r.calls.Call(ctx, name, params)
}

func TestTemplateIsolationAndGlobalReverseRollback(t *testing.T) {
	rule, err := ParseRule([]byte(`
id: rule
templates:
  child:
    inputs: [expr]
    steps:
      - {id: local, use: record, params: {trace: {expr: 'concat(inputs.expr, "+")'}}}
      - id: undo
        rollbackFor: local
        use: record
        params: {trace: {expr: 'concat(steps.local.trace, inputs.expr)'}}
    outputs: {expr: {expr: 'steps.local.trace'}, leak: {expr: 'steps.outer'}}
  parent:
    inputs: [tag]
    steps:
      - {id: invoke, call: child, params: {expr: {expr: 'inputs.tag'}}}
      - {id: undoCall, rollbackFor: invoke, use: record, params: {trace: {expr: 'concat("parent-", inputs.tag)'}}}
    outputs: {v: {expr: 'steps.invoke.expr'}, leak: {expr: 'steps.invoke.leak'}}
functions:
  - id: f
    steps:
      - {id: outer, value: A}
      - {id: first, call: parent, params: {tag: {expr: 'steps.outer'}}}
      - {id: undoFirst, rollbackFor: first, use: record, params: {trace: {expr: 'concat("outer-", steps.first.v)'}}}
      - {id: skip, call: parent, when: false, params: {tag: ignored}}
      - {id: second, call: parent, params: {tag: B}}
      - {id: end, finish: {result: failed, message: {expr: 'concat(steps.first.v, steps.second.v)'}}}
`))
	if err != nil {
		t.Fatal(err)
	}
	runtime := &templateRuntime{}
	r := Run(context.Background(), rule.Functions[0], "zh", silentForms{}, runtime)
	want := []string{"A+", "B+", "B+B", "parent-B", "A+A", "parent-A", "outer-A+"}
	if !reflect.DeepEqual(runtime.trace, want) || r.Status != "failed" || r.Message != "A+B+" {
		t.Fatalf("result=%+v trace=%v", r, runtime.trace)
	}
	if !reflect.DeepEqual(r.Outputs["first"], map[string]any{"v": "A+", "leak": nil}) {
		t.Fatal(r.Outputs)
	}
	if _, exists := r.Outputs["local"]; exists {
		t.Fatal(r.Outputs)
	}
}

func TestTemplateFinishStopsWholeFunction(t *testing.T) {
	for _, status := range []string{"failed", "success"} {
		raw := `id: r
templates:
  outer:
    steps:
      - {id: nested, call: inner, params: {message: hello}}
      - {id: unreachable, use: never}
    outputs: {bad: {expr: 'never()'}}
  inner:
    inputs: [message]
    steps:
      - {id: local, use: work}
      - {id: undo, rollbackFor: local, use: restore}
      - {id: stop, finish: {result: STATUS, message: {expr: 'inputs.message'}}}
    outputs: {bad: {expr: 'never()'}}
functions: [{id: f, steps: [{id: outer, call: outer}, {id: after, use: never}]}]`
		rule, err := ParseRule([]byte(strings.ReplaceAll(raw, "STATUS", status)))
		if err != nil {
			t.Fatal(err)
		}
		runtime := &calls{}
		r := Run(context.Background(), rule.Functions[0], "zh", silentForms{}, runtime)
		want := []string{"work"}
		if status == "failed" {
			want = append(want, "restore")
		}
		if r.Status != status || r.Message != "hello" || len(r.Diagnostics) != 0 || !reflect.DeepEqual(runtime.names, want) {
			t.Fatalf("%s: %+v tools=%v", status, r, runtime.names)
		}
	}
}

func TestTemplateErrorAndCancellationUseCallScope(t *testing.T) {
	raw := `id: rule
templates:
  task:
    steps:
      - {id: run, use: TOOL}
      - {id: undo, rollbackFor: run, rollbackForStatus: [failed, cancelled], use: restore}
functions:
  - id: f
    steps:
      - {id: first, call: task}
      - {id: undo, rollbackFor: first, rollbackForStatus: [failed, cancelled], use: cleanup}
`
	for _, tc := range []struct{ tool, status string }{
		{"broken", "failed"},
		{"abort", "cancelled"},
	} {
		rule, err := ParseRule([]byte(strings.ReplaceAll(raw, "TOOL", tc.tool)))
		if err != nil {
			t.Fatal(err)
		}
		runtime := &calls{}
		r := Run(context.Background(), rule.Functions[0], "zh", silentForms{}, runtime)
		if r.Status != tc.status || r.Message != "" || !reflect.DeepEqual(runtime.names, []string{tc.tool, "restore", "cleanup"}) || !strings.Contains(strings.Join(r.Diagnostics, "\n"), "first.run") {
			t.Fatalf("%+v calls=%v", r, runtime.names)
		}
	}
}
