package engine

import (
	"fmt"
	"go/ast"
	"maps"
	"slices"
)

func (e *Expressions) registerListExpressions() {
	for _, fn := range []string{"filter", "map", "all", "any", "first", "last"} {
		e.functions[fn] = func(args []ast.Expr, scope expressionScope) (any, error) {
			return e.evalListExpression(fn, args, scope)
		}
	}
}

func (e *Expressions) evalListExpression(fn string, args []ast.Expr, scope expressionScope) (any, error) {
	pick := fn == "first" || fn == "last"
	if len(args) != 3 && !(pick && len(args) == 1) {
		return nil, fmt.Errorf("%s: incorrect number of arguments", fn)
	}
	var name string
	if len(args) == 3 {
		binding, ok := args[1].(*ast.Ident)
		if !ok {
			return nil, fmt.Errorf("%s: the second argument must be a variable name", fn)
		}
		name = realName(binding.Name)
		switch name {
		case "steps", "inputs", "true", "false", "null":
			return nil, fmt.Errorf("%s cannot bind the reserved name %s", fn, name)
		}
	}
	source, err := e.eval(args[0], scope)
	if err != nil {
		return nil, err
	}
	list, ok := asList(source)
	if !ok {
		return nil, fmt.Errorf("%s requires a list", fn)
	}
	items := slices.All(list)
	if fn == "last" {
		items = slices.Backward(list)
	}
	if len(args) == 1 {
		for _, item := range items {
			return item, nil
		}
		return nil, nil
	}

	// 每次调用有独立的局部作用域，允许嵌套表达式遮蔽外层的同名变量。
	outer := scope.locals
	scope.locals = make(map[string]any, len(outer)+1)
	maps.Copy(scope.locals, outer)
	var result []any
	if fn == "map" || fn == "filter" {
		result = make([]any, 0, len(list))
	}
	for i, item := range items {
		scope.locals[name] = item
		value, err := e.eval(args[2], scope)
		if err != nil {
			return nil, fmt.Errorf("%s item %d: %w", fn, i+1, err)
		}
		if fn == "map" {
			result = append(result, value)
			continue
		}
		match, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("%s item %d: condition must be a boolean", fn, i+1)
		}
		switch fn {
		case "filter":
			if match {
				result = append(result, item)
			}
		case "all":
			if !match {
				return false, nil
			}
		case "any":
			if match {
				return true, nil
			}
		case "first", "last":
			if match {
				return item, nil
			}
		}
	}
	if pick {
		return nil, nil
	}
	if fn == "all" || fn == "any" {
		return fn == "all", nil
	}
	return result, nil
}

func distinctList(args []any) (any, error) {
	items, ok := asList(args[0])
	if !ok {
		return nil, fmt.Errorf("distinct requires a list")
	}
	result := make([]any, 0, len(items))
	seenText := make(map[string]bool)
	for _, item := range items {
		// 字符串只与相同字符串相等，常见的文本列表可直接查表。
		if text, ok := item.(string); ok {
			if seenText[text] {
				continue
			}
			seenText[text] = true
		} else if slices.ContainsFunc(result, func(previous any) bool { return equal(previous, item) }) {
			continue
		}
		result = append(result, item)
	}
	return result, nil
}
