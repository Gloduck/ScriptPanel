package engine

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestJoinAndSplit(t *testing.T) {
	e := NewExpressions()
	steps := map[string]any{"words": []string{"一", "", "三"}, "bytes": []byte{65}}
	for _, tc := range []struct {
		expr string
		want any
	}{
		{"join(steps.words, '、')", "一、、三"},
		{"join(parseJson('[]'), ',')", ""},
		{"join(steps.words, '')", "一三"},
		{"split('::a::::', '::')", []any{"", "a", "", ""}},
		{"split('a.b', '.')", []any{"a", "b"}},
		{"split('文字🍎', '')", []any{"文", "字", "🍎"}},
		{"split('', ',')", []any{""}},
		{"split('', '')", []any{}},
		{"join(split('a, b,', ','), ',')", "a, b,"},
	} {
		got, err := e.Eval(tc.expr, steps)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s 得到 %#v，预期 %#v，错误 %v", tc.expr, got, tc.want, err)
		}
	}
	for _, expr := range []string{"join(null, ',')", "join('abc', ',')", "join(steps.bytes, ',')", "join(parseJson('[1]'), ',')", "join(steps.words, 0)", "split('a')", "split(null, ',')", "split('a', 1)"} {
		if _, err := e.Eval(expr, steps); err == nil {
			t.Errorf("接受了无效参数 %s", expr)
		}
	}
}

func TestFilterLexicalScope(t *testing.T) {
	e := NewExpressions()
	scope := expressionScope{
		steps:  map[string]any{"rows": []any{map[string]any{"n": 1}, map[string]any{"n": 2}}, "items": []int{1, 2, 2, 3}},
		inputs: map[string]any{"n": 2},
	}
	for _, tc := range []struct {
		expr string
		want any
	}{
		{"filter(steps.items, n, n == inputs.n)", []any{2, 2}},
		{"filter(steps.rows, row, row.n == inputs.n)[0].n", 2},
		{"filter(steps.items, x, listLength(filter(steps.rows, y, y.n == x)) > 0)", []any{1, 2, 2}},
		{"filter(steps.items, x, listLength(filter(steps.rows, x, x.n == 1)) == 1 && x == 3)", []any{3}},
		{"filter(filter(steps.items, n, false), n, parseJson('invalid'))", []any{}},
	} {
		got, err := e.evaluate(tc.expr, scope)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s 得到 %#v, %v", tc.expr, got, err)
		}
	}
	for _, expr := range []string{
		"filter(steps.items, steps, true)", "filter(steps.items, 'x', true)",
		"filter(steps.items, x, x)", "filter(2, x, true)",
		"filter(steps.items, x, true) == x", "filter(steps.items, x, y == 2)",
	} {
		if _, err := e.evaluate(expr, scope); err == nil {
			t.Errorf("错误表达式未被拒绝 %s", expr)
		}
	}
}

func TestDynamicStringChoices(t *testing.T) {
	for _, kind := range []string{"select", "multiSelect"} {
		rows := []string{"one", "two"}
		fields, err := PrepareFields([]any{map[string]any{"key": "choice", "type": kind, "options": map[string]any{"from": rows}}}, "zh")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(fields[0].Options, []Choice{{"one", "one"}, {"two", "two"}}) {
			t.Fatal(fields[0].Options)
		}
		var value any = "two"
		if kind == "multiSelect" {
			value = []any{"two", "one"}
		}
		submitted, err := Submit(fields, map[string]any{"choice": value})
		if err != nil || !reflect.DeepEqual(submitted["choice"], value) {
			t.Fatalf("提交 %v 得到 %v, %v", value, submitted, err)
		}
	}
	for _, source := range []any{
		map[string]any{"from": []any{"a", 1}},
		map[string]any{"from": []string{"a"}, "labelKey": "label"},
		map[string]any{"from": []any{map[string]any{"label": "a"}}},
	} {
		if _, err := prepareChoices(source, "zh"); err == nil {
			t.Fatalf("接受了无效的动态选项 %#v", source)
		}
	}
}

func TestSortOrderModesAndStability(t *testing.T) {
	e := NewExpressions()
	versions := []any{"3.9.9", "03.10", "3.10.0", "3.10.1", "3.100000000000000000000", "3.2"}
	before := append([]any{}, versions...)
	steps := map[string]any{"versions": versions, "words": []string{"b", "a", "ab"}}
	for _, tc := range []struct {
		expr string
		want any
	}{
		{"sort(steps.versions,'desc','version')", []any{"3.100000000000000000000", "3.10.1", "03.10", "3.10.0", "3.9.9", "3.2"}},
		{"sort(steps.words)", []any{"a", "ab", "b"}},
		{"sort(steps.words,'desc')", []any{"b", "ab", "a"}},
		{"sort(parseJson('[9007199254740993,7,9007199254740992]'),'asc','number')[1] == 9007199254740992", true},
	} {
		got, err := e.Eval(tc.expr, steps)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s 得到 %#v, %v", tc.expr, got, err)
		}
	}
	if !reflect.DeepEqual(versions, before) {
		t.Fatal("sort 改动了数据源", versions)
	}
	for _, expr := range []string{"sort('x')", "sort(steps.words,'bad')", "sort(steps.words,'asc','other')", "sort(steps.words,'asc','number')", "sort(steps.words,'asc','version')", "sort(parseJson('[1]'))", "sort(parseJson('[\"1..0\"]'),'asc','version')"} {
		if _, err := e.Eval(expr, steps); err == nil {
			t.Fatal("接受了无效排序", expr)
		}
	}
}

func TestParseXMLStructure(t *testing.T) {
	const doc = "\ufeff<?xml version=\"1.0\"?><metadata xmlns=\"urn:m\" xmlns:n=\"urn:n\"><versioning><versions><version>3.9.9</version><n:version>3.10.0</n:version><version>preview</version></versions></versioning><mixed n:attr=\"&amp;\">ab<child/>cd</mixed><empty/><tag.name> space </tag.name></metadata>"
	e := NewExpressions()
	steps := map[string]any{"xml": []byte(doc)}
	for _, tc := range []struct {
		expr string
		want any
	}{
		{"parseXml(steps.xml).metadata.mixed", map[string]any{"@attr": "&", "#text": "abcd", "child": ""}},
		{"parseXml(steps.xml).metadata.versioning.versions.version", []any{"3.9.9", "3.10.0", "preview"}},
		{"toArray(parseXml(steps.xml).metadata.empty)", []any{""}},
		{"toArray(parseXml(steps.xml).metadata['tag.name'])", []any{" space "}},
		{"toArray(parseXml(steps.xml).metadata.missing)", []any{}},
		{"sort(filter(toArray(parseXml(steps.xml).metadata.versioning.versions.version), item, regexExtract(item, '^[0-9.]+$') != null),'desc','version')", []any{"3.10.0", "3.9.9"}},
	} {
		got, err := e.Eval(tc.expr, steps)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s 得到 %#v, %v", tc.expr, got, err)
		}
	}
	for _, doc := range []any{"", "<a/>extra", "lead<a/>", "<a/><b/>", "<a>", "<a><b></a>", "<!DOCTYPE a><a/>", "<r>&undeclared;</r>", "<r xmlns:p='one' xmlns:q='two' p:x='1' q:x='2'/>", 42, []byte{0xff}} {
		if _, err := parseXML(doc); err == nil {
			t.Errorf("接受了无效 XML %#v", doc)
		}
	}
	for _, expr := range []string{"parseXml()", "parseXml('<r/>', '/r')"} {
		if _, err := e.Eval(expr, nil); err == nil {
			t.Errorf("未拒绝无效参数数量 %s", expr)
		}
	}
}

func TestToArray(t *testing.T) {
	e := NewExpressions()
	obj := map[string]any{"key": "value"}
	blob := []byte{1, 2, 3}
	nested := []any{"last", []any{"first"}, obj}
	steps := map[string]any{"obj": obj, "blob": blob, "nested": nested}
	for _, tc := range []struct {
		expr string
		want any
	}{
		{"toArray(null)", []any{}},
		{"toArray(steps.missing)", []any{}},
		{"toArray('')", []any{""}},
		{"toArray(false)", []any{false}},
		{"toArray(42)", []any{int64(42)}},
		{"toArray(steps.obj)", []any{obj}},
		{"toArray(steps.blob)", []any{blob}},
		{"toArray(steps.nested)", nested},
		{"toArray(parseJson('[]'))", []any{}},
		{"toArray(parseXml('<r><v>one</v></r>').r.v)", []any{"one"}},
	} {
		got, err := e.Eval(tc.expr, steps)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s 得到 %#v，预期 %#v，错误 %v", tc.expr, got, tc.want, err)
		}
	}
	for _, expr := range []string{"toArray()", "toArray('a','b')"} {
		if _, err := e.Eval(expr, steps); err == nil {
			t.Errorf("未拒绝无效参数数量 %s", expr)
		}
	}
}

func TestTypeOf(t *testing.T) {
	e := NewExpressions()
	steps := map[string]any{
		"large":   json.Number("1e1000"),
		"headers": map[string]string{"Content-Type": "text/xml"},
		"rows":    []map[string]any{{"version": "3.9.9"}},
		"names":   []string{}, "fixed": [2]int{1, 2},
		"bytes": []byte(nil), "emptyMap": map[string]string(nil),
		"uint": uint64(42), "notObject": map[int]string{1: "a"}, "unknown": struct{}{},
	}
	for expr, want := range map[string]string{
		"typeOf(null)": "null", "typeOf(steps.missing)": "null",
		"typeOf('')": "string", "typeOf(false)": "boolean",
		"typeOf(0)": "number", "typeOf(0.5)": "number", "typeOf(steps.uint)": "number",
		"typeOf(steps.large)": "number", "typeOf(parseJson('1.5'))": "number",
		"typeOf(steps.headers)": "object", "typeOf(steps.emptyMap)": "object",
		"typeOf(parseXml('<v>one</v>'))": "object", "typeOf(parseXml('<v/>').v)": "string",
		"typeOf(steps.rows)": "array", "typeOf(steps.rows[0])": "object",
		"typeOf(steps.names)": "array", "typeOf(steps.fixed)": "array", "typeOf(toArray(null))": "array",
		"typeOf(steps.bytes)": "bytes", "typeOf(encodeText('a','UTF-8'))": "bytes",
	} {
		got, err := e.Eval(expr, steps)
		if err != nil || got != want {
			t.Errorf("%s 得到 %v, %v，预期 %s", expr, got, err, want)
		}
	}
	for _, expr := range []string{"typeOf()", "typeOf(1,2)", "typeOf(steps.notObject)", "typeOf(steps.unknown)"} {
		if _, err := e.Eval(expr, steps); err == nil {
			t.Errorf("未拒绝 %s", expr)
		}
	}
}
