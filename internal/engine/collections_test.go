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

func TestCollectionHelperExpressions(t *testing.T) {
	e := NewExpressions()
	obj := map[string]any{"v": 1}
	steps := map[string]any{
		"mixed": []any{1, "1", json.Number("1.0"), obj, map[string]any{"v": json.Number("1")}, []int{1}, []int{1}},
		"words": []string{"x", "y"}, "empty": []any{},
		"json": map[string]any{"q": "\"\n", "n": json.Number("9007199254740993")},
	}
	for _, tc := range []struct {
		expr string
		want any
	}{
		{"trim('　 a b　 ')", "a b"},
		{"distinct(steps.mixed)", []any{1, "1", obj, []int{1}}},
		{"map(steps.words, x, map(steps.words, y, concat(x,y)))", []any{[]any{"xx", "xy"}, []any{"yx", "yy"}}},
		{"map(steps.words, x, concat(first(map(steps.words, x, x)),x))", []any{"xx", "xy"}},
		{"all(steps.words, x, if(x == 'x', false, parseJson('!')))", false},
		{"any(steps.words, x, if(x == 'x', true, parseJson('!')))", true},
		{"first(steps.words, x, if(x == 'x', true, parseJson('!')))", "x"},
		{"last(steps.words, x, if(x == 'y', true, parseJson('!')))", "y"},
		{"all(steps.empty, x, parseJson('!'))", true},
		{"any(steps.empty, x, parseJson('!'))", false},
		{"map(steps.empty, x, parseJson('!'))", []any{}},
		{"distinct(steps.empty)", []any{}},
		{"first(steps.words)", "x"}, {"last(steps.words)", "y"},
		{"first(steps.empty)", nil}, {"last(steps.empty)", nil},
		{"first(steps.words, x, false)", nil}, {"last(steps.words, x, false)", nil},
		{"parseJson(toJson(steps.json))", steps["json"]}, {"toJson(null)", "null"},
		{`toJson(encodeText("abc","UTF-8"))`, `"YWJj"`},
	} {
		got, err := e.Eval(tc.expr, steps)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s 得到 %#v，预期 %#v，错误 %v", tc.expr, got, tc.want, err)
		}
	}
	for _, expr := range []string{
		"trim(null)", "trim('a','b')", "map(steps.words, 'x', 1)", "map(steps.words, steps, 1)",
		"map(steps.words, x, x) == x", "map(null,x,x)", "distinct('x')", "distinct()",
		"all(steps.words,x,x)", "any(steps.words,x,null)", "first(steps.words,x)",
		"last(steps.words,x,1)", "first(steps.words,x,null)", "last('abc')",
		"toJson()", "toJson(1,2)", "parseEndpoint(1)", "parseEndpoint()", "parseEndpoint('x','y')",
	} {
		if _, err := e.Eval(expr, steps); err == nil {
			t.Errorf("接受了无效表达式 %s", expr)
		}
	}
}

func TestParseEndpointExpressions(t *testing.T) {
	e := NewExpressions()
	for _, tc := range []struct {
		text, want string
	}{
		{"127.0.0.1", `{"kind":"ipv4","host":"127.0.0.1","port":null}`},
		{"192.0.2.1:0", `{"kind":"ipv4","host":"192.0.2.1","port":0}`},
		{"api.example.org:65535", `{"kind":"hostname","host":"api.example.org","port":65535}`},
		{"Server.Example.", `{"kind":"hostname","host":"Server.Example.","port":null}`},
		{"[2001:DB8::A]", `{"kind":"ipv6","host":"2001:DB8::A","port":null}`},
		{"localhost", `{"kind":"hostname","host":"localhost","port":null}`},
		{"[2001:db8::1]:443", `{"kind":"ipv6","host":"2001:db8::1","port":443}`},
		{"2001:db8::1:443", `{"kind":"ipv6","host":"2001:db8::1:443","port":null}`},
	} {
		ok, err := e.Eval("parseEndpoint(steps.text) == parseJson(steps.want)", map[string]any{"text": tc.text, "want": tc.want})
		if err != nil || ok != true {
			t.Errorf("%q 预期 %s，错误 %v", tc.text, tc.want, err)
		}
	}
	for _, text := range []string{"", " host", "host ", "host:", "host:65536", "host:-1", "host:http", "256.1.1.1", "192.0.2.999:80", "[fe80::1%eth0]:80", "[::1", "[localhost]:80", "http://host:123", "a b"} {
		got, err := e.Eval("parseEndpoint(steps.text)", map[string]any{"text": text})
		if err != nil || got != nil {
			t.Errorf("%q 得到 %#v，错误 %v", text, got, err)
		}
	}
}

func TestTextAndNumericConversions(t *testing.T) {
	e := NewExpressions()
	steps := map[string]any{
		"signed": int32(-65), "unsigned": uint64(18446744073709551615),
		"single": float32(1.25), "double": float64(-0.125),
		"json": json.Number("9007199254740993"),
	}
	for _, tc := range []struct {
		expr string
		want any
	}{
		{"toLower(' ÄΩБ中 Z  ')", " äωб中 z  "},
		{"toUpper(' äωб中 z  ')", " ÄΩБ中 Z  "},
		{"toLower('')", ""}, {"toUpper('')", ""},
		{"typeOf(toNumber('0'))", "number"},
		{"toNumber('　+0017　') == 17", true},
		{"toNumber('-001.25') == -1.25", true},
		{"toNumber('1.25e2') == 125", true},
		{"toNumber('.5') == 0.5", true}, {"toNumber('1.') == 1", true},
		{"toNumber('9007199254740993') == steps.json", true},
		{"toNumber('9007199254740993') != toNumber('9007199254740992')", true},
		{"toString(steps.json)", "9007199254740993"},
		{"toString(steps.signed)", "-65"},
		{"toString(steps.unsigned)", "18446744073709551615"},
		{"toString(steps.single)", "1.25"}, {"toString(steps.double)", "-0.125"},
		{"toString(0)", "0"},
		{"convertBase('-FF',16,10)", "-255"},
		{"convertBase('+0010',10,16)", "a"}, {"convertBase('-000',36,2)", "0"},
		{"convertBase('101011',2,36)", "17"},
		{"convertBase('Z',36,2)", "100011"},
		{"convertBase('0',2,36)", "0"},
		{"convertBase('18446744073709551616',10,16)", "10000000000000000"},
		{"convertBase('1ffffffffffffffff',16,10)", "36893488147419103231"},
	} {
		got, err := e.Eval(tc.expr, steps)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s 得到 %#v，预期 %#v，错误 %v", tc.expr, got, tc.want, err)
		}
	}
	for _, expr := range []string{
		"toLower()", "toUpper(null)", "toLower(1)", "toUpper('a','b')",
		"toNumber()", "toNumber(12)", "toNumber(null)", "toNumber('')", "toNumber(' ')",
		"toNumber('+')", "toNumber('12x')", "toNumber('0x10')", "toNumber('1_000')",
		"toNumber('NaN')", "toNumber('Infinity')", "toNumber('1.2.3')",
		"toString()", "toString('4')", "toString(true)", "toString(null)",
		"toString(parseJson('[]'))", "toString(parseJson('{}'))",
		"convertBase('2',2,10)", "convertBase('x',16,10)", "convertBase('1.2',10,2)",
		"convertBase('',10,2)", "convertBase('-',10,2)", "convertBase('10',1,10)",
		"convertBase('10',10,37)", "convertBase('10',2.5,8)", "convertBase('10',2,'8')",
		"convertBase(' 10',10,2)", "convertBase('0xff',16,10)", "convertBase('1_0',10,2)",
		"convertBase(10,10,2)", "convertBase('10',2)",
	} {
		if _, err := e.Eval(expr, steps); err == nil {
			t.Errorf("接受了无效表达式 %s", expr)
		}
	}
}
