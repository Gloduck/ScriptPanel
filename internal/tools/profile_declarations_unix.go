//go:build linux || darwin

package tools

import (
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// 仅读取语法树中的顶层显式声明，只解释简单变量引用，不执行 shell。
type shellDeclarations struct {
	assigned    variables
	definitions map[string]definition
	exported    map[string]bool
	opaque      map[string]bool
}

func emptyDeclarations() shellDeclarations {
	return shellDeclarations{variables{}, map[string]definition{}, map[string]bool{}, map[string]bool{}}
}
func (d shellDeclarations) values() variables {
	result := variables{}
	for k, exported := range d.exported {
		if v, ok := d.assigned[k]; ok && exported {
			result[k] = v
		}
	}
	return result
}
func (d shellDeclarations) assign(a *syntax.Assign, export bool) {
	if a.Name == nil || !validName(a.Name.Value) {
		return
	}
	k := a.Name.Value
	if export {
		d.exported[k] = true
	}
	if a.Naked {
		return
	}
	old := definition{}
	if a.Array == nil && a.Index == nil && !a.Append {
		if a.Value == nil {
			old = definition{exists: true}
		} else {
			var refs []string
			v, ok := literalParts(a.Value.Parts, false, &refs)
			_, double := a.Value.Parts[0].(*syntax.DblQuoted)
			expanded := len(refs) > 0 || len(a.Value.Parts) == 1 && double
			// 混用活动引用与字面变量标记时，单一 rawValue 和类型不足以还原原声明。
			if ok && (!expanded || slices.Equal(refs, unixReference.FindAllString(v, -1))) {
				old = definition{v, expanded, true}
			}
		}
	}
	d.assignDefinition(k, old)
}

func (d shellDeclarations) assignDefinition(k string, def definition) {
	if !def.exists {
		d.opaque[k] = true
		delete(d.assigned, k)
		delete(d.definitions, k)
		return
	}
	d.definitions[k] = def
	if def.expanded {
		for _, token := range unixReference.FindAllString(def.raw, -1) {
			if d.opaque[referenceName(token)] {
				d.opaque[k] = true
				delete(d.assigned, k)
				return
			}
		}
	}
	delete(d.opaque, k)
	d.assigned[k] = def.value(d.assigned)
}
func literalParts(parts []syntax.WordPart, double bool, refs *[]string) (string, bool) {
	var value strings.Builder
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			for i := 0; i < len(p.Value); i++ {
				c := p.Value[i]
				if !double && (c == '~' || c == '{' || c == '}') {
					return "", false
				}
				if c == '\\' && i+1 < len(p.Value) {
					next := p.Value[i+1]
					if !double || strings.ContainsRune("\"\\`$\n", rune(next)) {
						i++
						if next != '\n' {
							value.WriteByte(next)
						}
						continue
					}
				}
				value.WriteByte(c)
			}
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			value.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return "", false
			}
			text, ok := literalParts(p.Parts, true, refs)
			if !ok {
				return "", false
			}
			value.WriteString(text)
		case *syntax.ParamExp:
			if p.Param == nil || !validName(p.Param.Value) || p.Excl || p.Length || p.Width || p.Index != nil || p.Slice != nil || p.Repl != nil || p.Names != 0 || p.Exp != nil {
				return "", false
			}
			token := "$" + p.Param.Value
			if !p.Short {
				token = "${" + p.Param.Value + "}"
			}
			*refs = append(*refs, token)
			value.WriteString(token)
		default:
			return "", false
		}
	}
	return value.String(), true
}
func (d shellDeclarations) parse(text string) {
	file, err := syntax.NewParser().Parse(strings.NewReader(text), "profile")
	if err != nil {
		return
	} // 无法可靠分析的方言保留原文。
	for _, st := range file.Stmts {
		if st.Negated || st.Background || st.Coprocess || len(st.Redirs) > 0 {
			continue
		}
		switch cmd := st.Cmd.(type) {
		case *syntax.DeclClause:
			if cmd.Variant.Value != "export" {
				continue
			}
			// export -n、-f 等带选项的命令不等于导出变量。
			plain := true
			for _, a := range cmd.Args {
				if a.Name == nil {
					plain = false
					break
				}
			}
			if plain {
				for _, a := range cmd.Args {
					d.assign(a, true)
				}
			}
		case *syntax.CallExpr:
			if len(cmd.Args) == 0 {
				for _, a := range cmd.Assigns {
					d.assign(a, false)
				}
				continue
			}
			if len(cmd.Assigns) > 0 || cmd.Args[0].Lit() != "unset" {
				continue
			}
			args := cmd.Args[1:]
			if len(args) > 0 && args[0].Lit() == "-v" {
				args = args[1:]
			}
			for _, word := range args {
				key := word.Lit()
				if !validName(key) {
					break
				}
				delete(d.assigned, key)
				delete(d.opaque, key)
				d.exported[key] = false
				delete(d.definitions, key)
			}
		}
	}
}
