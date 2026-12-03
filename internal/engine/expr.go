package engine

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"maps"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"strings"
)

// Thunk 在函数需要某个参数时才计算它，if 和 coalesce 因而可跳过未选中的分支。
type Thunk func() (any, error)
type Expression interface {
	Evaluate(args []Thunk) (any, error)
}
type FunctionExpression interface {
	Expression
	Name() string
}
type expressionCall func([]ast.Expr, expressionScope) (any, error)
type Expressions struct{ functions map[string]expressionCall }

func NewExpressions() *Expressions {
	e := &Expressions{map[string]expressionCall{}}
	registerBuiltins(e)
	return e
}
func (e *Expressions) Register(f FunctionExpression) {
	e.functions[f.Name()] = func(nodes []ast.Expr, scope expressionScope) (any, error) {
		args := make([]Thunk, len(nodes))
		for i, node := range nodes {
			args[i] = func() (any, error) { return e.eval(node, scope) }
		}
		return f.Evaluate(args)
	}
}

type expressionScope struct {
	steps  map[string]any
	inputs map[string]any
	locals map[string]any
}

func (e *Expressions) Resolve(raw any, steps map[string]any) (any, error) {
	return e.resolve(raw, expressionScope{steps: steps})
}

func (e *Expressions) resolve(raw any, scope expressionScope) (any, error) {
	switch v := raw.(type) {
	case map[string]any:
		if expression, ok := v["expr"]; ok && len(v) == 1 {
			text, ok := expression.(string)
			if !ok {
				return nil, fmt.Errorf("expr 需要字符串")
			}
			return e.evaluate(text, scope)
		}
		return e.resolveMapping(v, scope)
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			val, err := e.resolve(item, scope)
			if err != nil {
				return nil, err
			}
			result[i] = val
		}
		return result, nil
	default:
		return raw, nil
	}
}

// params 和 outputs 的外层键都是声明的名字，包括合法名字 expr。
func (e *Expressions) resolveMapping(raw map[string]any, scope expressionScope) (map[string]any, error) {
	result := make(map[string]any, len(raw))
	for k, item := range raw {
		val, err := e.resolve(item, scope)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		result[k] = val
	}
	return result, nil
}

// 括号、索引、优先级沿用 Go 解析器。求值仅允许下文列出的纯计算节点。
// Go 的关键字（如 if）在规则中可以作为函数名或字段名。
func expressionSource(text string) (string, error) {
	if len(text) > 65536 {
		return "", fmt.Errorf("表达式过长")
	}
	files := token.NewFileSet()
	file := files.AddFile("", -1, len(text))
	var lex scanner.Scanner
	lex.Init(file, []byte(text), func(token.Position, string) {}, scanner.ScanComments)
	var buf strings.Builder
	cursor := 0
	for {
		pos, tok, literal := lex.Scan()
		if tok == token.EOF {
			break
		}
		if !tok.IsKeyword() && tok != token.IDENT && tok != token.CHAR {
			continue
		}
		i := file.Offset(pos)
		buf.WriteString(text[cursor:i])
		if tok.IsKeyword() || tok == token.IDENT {
			buf.WriteString("__sp_name_" + literal)
		} else {
			if len(literal) < 2 || literal[len(literal)-1] != '\'' {
				return "", fmt.Errorf("字符串缺少结束引号")
			}
			rest := literal[1 : len(literal)-1]
			var value strings.Builder
			for len(rest) > 0 {
				c, _, tail, err := strconv.UnquoteChar(rest, '\'')
				if err != nil {
					return "", err
				}
				value.WriteRune(c)
				rest = tail
			}
			buf.WriteString(strconv.Quote(value.String()))
		}
		cursor = i + len(literal)
	}
	buf.WriteString(text[cursor:])
	return buf.String(), nil
}
func (e *Expressions) Eval(expr string, steps map[string]any) (any, error) {
	return e.evaluate(expr, expressionScope{steps: steps})
}
func (e *Expressions) evaluate(expr string, scope expressionScope) (any, error) {
	source, err := expressionSource(expr)
	if err != nil {
		return nil, WithDiagnostic(err, "表达式语法无效")
	}
	node, err := parser.ParseExpr(source)
	if err != nil {
		return nil, WithDiagnostic(fmt.Errorf("表达式 %q: %w", expr, err), "表达式语法无效")
	}
	v, err := e.eval(node, scope)
	if err != nil {
		return nil, WithDiagnostic(fmt.Errorf("表达式 %q: %w", expr, err), "表达式求值失败")
	}
	return v, nil
}
func realName(s string) string { return strings.TrimPrefix(s, "__sp_name_") }
func (e *Expressions) eval(node ast.Expr, scope expressionScope) (any, error) {
	switch n := node.(type) {
	case *ast.ParenExpr:
		return e.eval(n.X, scope)
	case *ast.Ident:
		name := realName(n.Name)
		switch name {
		case "steps":
			return scope.steps, nil
		case "inputs":
			if scope.inputs != nil {
				return scope.inputs, nil
			}
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
		if value, ok := scope.locals[name]; ok {
			return value, nil
		}
		return nil, fmt.Errorf("未知名称 %s", name)
	case *ast.BasicLit:
		switch n.Kind {
		case token.STRING:
			return strconv.Unquote(n.Value)
		case token.INT:
			return strconv.ParseInt(n.Value, 10, 64)
		case token.FLOAT:
			return strconv.ParseFloat(n.Value, 64)
		}
	case *ast.SelectorExpr:
		source, err := e.eval(n.X, scope)
		if err != nil {
			return nil, err
		}
		return lookup(source, realName(n.Sel.Name))
	case *ast.IndexExpr:
		source, err := e.eval(n.X, scope)
		if err != nil {
			return nil, err
		}
		key, err := e.eval(n.Index, scope)
		if err != nil {
			return nil, err
		}
		return lookup(source, key)
	case *ast.UnaryExpr:
		v, err := e.eval(n.X, scope)
		if err != nil {
			return nil, err
		}
		switch n.Op {
		case token.NOT:
			b, ok := v.(bool)
			if ok {
				return !b, nil
			}
		case token.ADD, token.SUB:
			if num, ok := number(v); ok {
				if n.Op == token.SUB {
					return -num, nil
				}
				return v, nil
			}
		}
		return nil, fmt.Errorf("无效的一元运算 %s", n.Op)
	case *ast.BinaryExpr:
		left, err := e.eval(n.X, scope)
		if err != nil {
			return nil, err
		}
		if n.Op == token.LAND || n.Op == token.LOR {
			b, ok := left.(bool)
			if !ok {
				return nil, fmt.Errorf("逻辑运算需要布尔值")
			}
			if (n.Op == token.LAND && !b) || (n.Op == token.LOR && b) {
				return b, nil
			}
			right, err := e.eval(n.Y, scope)
			if err != nil {
				return nil, err
			}
			b, ok = right.(bool)
			if !ok {
				return nil, fmt.Errorf("逻辑运算需要布尔值")
			}
			return b, nil
		}
		right, err := e.eval(n.Y, scope)
		if err != nil {
			return nil, err
		}
		return binaryValue(n.Op, left, right)
	case *ast.CallExpr:
		name, ok := n.Fun.(*ast.Ident)
		if !ok || n.Ellipsis.IsValid() {
			return nil, fmt.Errorf("调用需要已注册的函数名")
		}
		f, ok := e.functions[realName(name.Name)]
		if !ok {
			return nil, fmt.Errorf("未知函数 %s", name.Name)
		}
		return f(n.Args, scope)
	}
	return nil, fmt.Errorf("不支持的表达式 %T", node)
}

// 第二个参数是声明，第三个参数在逐项绑定后的作用域中求值。
func (e *Expressions) filter(args []ast.Expr, scope expressionScope) (any, error) {
	if len(args) != 3 {
		return nil, fmt.Errorf("filter 需要列表、变量名和条件表达式")
	}
	binding, ok := args[1].(*ast.Ident)
	if !ok {
		return nil, fmt.Errorf("filter 的第二个参数必须是变量名")
	}
	name := realName(binding.Name)
	switch name {
	case "steps", "inputs", "true", "false", "null":
		return nil, fmt.Errorf("filter 不能绑定保留名称 %s", name)
	}
	source, err := e.eval(args[0], scope)
	if err != nil {
		return nil, err
	}
	list, ok := asList(source)
	if !ok {
		return nil, fmt.Errorf("filter 需要列表")
	}
	outer := scope.locals
	scope.locals = make(map[string]any, len(outer)+1)
	maps.Copy(scope.locals, outer)
	result := make([]any, 0, len(list))
	for i, item := range list {
		scope.locals[name] = item
		predicate, err := e.eval(args[2], scope)
		if err != nil {
			return nil, fmt.Errorf("filter 第 %d 项: %w", i+1, err)
		}
		keep, ok := predicate.(bool)
		if !ok {
			return nil, fmt.Errorf("filter 第 %d 项的条件需要布尔值", i+1)
		}
		if keep {
			result = append(result, item)
		}
	}
	return result, nil
}

func valueType(value any) (string, error) {
	switch value.(type) {
	case nil:
		return "null", nil
	case []byte:
		return "bytes", nil
	case string:
		return "string", nil
	case bool:
		return "boolean", nil
	case json.Number:
		return "number", nil
	}
	t := reflect.TypeOf(value)
	switch t.Kind() {
	case reflect.Map:
		if t.Key().Kind() == reflect.String {
			return "object", nil
		}
	case reflect.Array, reflect.Slice:
		return "array", nil
	default:
		if _, ok := number(value); ok {
			return "number", nil
		}
	}
	return "", fmt.Errorf("typeOf 不支持类型 %T", value)
}

func objectField(source any, key string) (any, bool) {
	if m, ok := source.(map[string]any); ok {
		v, exists := m[key]
		return v, exists
	}
	rv := reflect.ValueOf(source)
	if rv.Kind() != reflect.Map || rv.Type().Key().Kind() != reflect.String {
		return nil, false
	}
	v := rv.MapIndex(reflect.ValueOf(key).Convert(rv.Type().Key()))
	if !v.IsValid() {
		return nil, false
	}
	return v.Interface(), true
}
func lookup(source, key any) (any, error) {
	if source == nil {
		return nil, nil
	}
	rv := reflect.ValueOf(source)
	if rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
		k, ok := key.(string)
		if !ok {
			return nil, fmt.Errorf("映射下标需要字符串")
		}
		v, _ := objectField(source, k)
		return v, nil
	}
	if _, isBytes := source.([]byte); !isBytes && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array) {
		n, ok := number(key)
		if !ok || n < 0 || math.Trunc(n) != n {
			return nil, fmt.Errorf("数组下标需要非负整数")
		}
		if n >= float64(rv.Len()) {
			return nil, nil
		}
		return rv.Index(int(n)).Interface(), nil
	}
	return nil, fmt.Errorf("只能读取对象或数组字段")
}
func number(v any) (float64, bool) {
	if n, ok := v.(json.Number); ok {
		f, e := n.Float64()
		return f, e == nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(rv.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(rv.Uint()), true
	case reflect.Float64, reflect.Float32:
		return rv.Float(), true
	default:
		return 0, false
	}
}

// 整数形式的 ID 常超过 double 的精确范围，选项和步骤比较须保留最后几位。
func exactNumber(v any, f float64) *big.Rat {
	if n, ok := v.(json.Number); ok {
		// 十进制整数无需转换为浮点；小数依照 JSON 读入后的浮点运算规则。
		if !strings.ContainsAny(n.String(), ".Ee") {
			if i, ok := new(big.Int).SetString(n.String(), 10); ok {
				return new(big.Rat).SetInt(i)
			}
		}
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return new(big.Rat).SetInt64(rv.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return new(big.Rat).SetUint64(rv.Uint())
	}
	return new(big.Rat).SetFloat64(f)
}
func numericOrder(a, b any, x, y float64) int {
	if x < y {
		return -1
	}
	if x > y {
		return 1
	}
	if math.Abs(x) >= 1<<53 {
		lhs, rhs := exactNumber(a, x), exactNumber(b, y)
		if lhs != nil && rhs != nil {
			return lhs.Cmp(rhs)
		}
	}
	return 0
}
func equal(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	x, xok := number(a)
	y, yok := number(b)
	if xok && yok {
		return numericOrder(a, b, x, y) == 0
	}
	if a, ok := a.(map[string]any); ok {
		m, ok := b.(map[string]any)
		if !ok || len(a) != len(m) {
			return false
		}
		for k, v := range a {
			other, ok := m[k]
			if !ok || !equal(v, other) {
				return false
			}
		}
		return true
	}
	if a, ok := asList(a); ok {
		items, ok := asList(b)
		if !ok || len(a) != len(items) {
			return false
		}
		for i, v := range a {
			if !equal(v, items[i]) {
				return false
			}
		}
		return true
	}
	return false
}
func binaryValue(op token.Token, a, b any) (any, error) {
	switch op {
	case token.EQL:
		return equal(a, b), nil
	case token.NEQ:
		return !equal(a, b), nil
	}
	x, okx := number(a)
	y, oky := number(b)
	if !okx || !oky {
		s, ok := a.(string)
		t, both := b.(string)
		if ok && both {
			switch op {
			case token.LSS:
				return s < t, nil
			case token.GTR:
				return s > t, nil
			case token.LEQ:
				return s <= t, nil
			case token.GEQ:
				return s >= t, nil
			}
		}
		return nil, fmt.Errorf("运算 %s 需要数字", op)
	}
	var value float64
	switch op {
	case token.LSS:
		return numericOrder(a, b, x, y) < 0, nil
	case token.GTR:
		return numericOrder(a, b, x, y) > 0, nil
	case token.LEQ:
		return numericOrder(a, b, x, y) <= 0, nil
	case token.GEQ:
		return numericOrder(a, b, x, y) >= 0, nil
	case token.ADD:
		value = x + y
	case token.SUB:
		value = x - y
	case token.MUL:
		value = x * y
	case token.QUO:
		value = x / y
	case token.REM:
		value = math.Mod(x, y)
	default:
		return nil, fmt.Errorf("未知运算符 %s", op)
	}
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return nil, fmt.Errorf("运算结果不是有限数字")
	}
	return value, nil
}
