//go:build linux || darwin

package tools

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// 未在本范围声明 PATH 时，磁盘仅记录增删项。登录 shell 仍使用其当时继承的 PATH。
type relativePath struct {
	Prepend  []string      `json:"prepend,omitempty"`
	Append   []string      `json:"append,omitempty"`
	Remove   []string      `json:"remove,omitempty"`
	Template *pathTemplate `json:"template,omitempty"`
}

func (p *relativePath) change(c change, base definition) {
	path := *c.value
	matches := func(s string) bool { return samePath(s, path) }
	p.Prepend = slices.DeleteFunc(p.Prepend, matches)
	p.Append = slices.DeleteFunc(p.Append, matches)
	p.Remove = slices.DeleteFunc(p.Remove, matches)
	switch c.mode {
	case "prepend":
		p.Prepend = append([]string{path}, p.Prepend...)
	case "append":
		p.Append = append(p.Append, path)
	case "remove":
		// 只有底层声明显式列出的目录才需要过滤。撤销本区块自己添加的路径应继续继承同名目录。
		for _, part := range strings.Split(base.raw, ":") {
			if !(base.expanded && unixReference.MatchString(part)) && samePath(part, path) {
				p.Remove = append(p.Remove, path)
				break
			}
		}
	}
}
func (p *relativePath) value(base string) string {
	value := definition{base, false, true}
	for _, part := range p.Remove {
		value, _ = (change{k: "PATH", mode: "remove", value: &part}).updated(value)
	}
	for i := len(p.Prepend) - 1; i >= 0; i-- {
		value, _ = (change{k: "PATH", mode: "prepend", value: &p.Prepend[i]}).updated(value)
	}
	for _, part := range p.Append {
		value, _ = (change{k: "PATH", mode: "append", value: &part}).updated(value)
	}
	return value.raw
}
func (p *relativePath) write(b *strings.Builder, key string) {
	if p.Template != nil {
		if len(p.Prepend)+len(p.Append)+len(p.Remove) > 0 {
			p.writeLegacy(b, key)
		}
		p.Template.write(b, key)
		return
	}
	p.writeLegacy(b, key)
}

func (p *relativePath) writeLegacy(b *strings.Builder, key string) {
	// 在子 shell 内进行分段比较，局部变量不会进入用户 shell。
	// 末尾哨兵保留路径可能包含的换行，printf 是 POSIX shell 内置命令。
	b.WriteString(key + "=$(\n")
	source := "${" + key + "-}"
	if strings.HasPrefix(key, "_sp_") {
		// 若用户变量与辅助变量同名，在给辅助变量赋值前保存原值。
		fmt.Fprintf(b, " set -- \"%s\"\n", source)
		source = "$1"
	}
	b.WriteString(` _sp_value= _sp_sep=
 _sp_add() { _sp_value=$_sp_value$_sp_sep$1; _sp_sep=:; }
 _sp_normalize() {
  _sp_rest=$1 _sp_parts= _sp_root=
  case $_sp_rest in /*) _sp_root=/ ;; esac
  while [ -n "$_sp_rest" ]; do
   _sp_part=${_sp_rest%%/*}
   case $_sp_rest in */*) _sp_rest=${_sp_rest#*/} ;; *) _sp_rest= ;; esac
   case $_sp_part in
    ''|.) continue ;;
    ..) case $_sp_parts in
        ''|..|*/..) [ -z "$_sp_root" ] || continue ;;
        */*) _sp_parts=${_sp_parts%/*}; continue ;;
        *) _sp_parts=; continue ;;
        esac ;;
   esac
   _sp_parts=${_sp_parts:+$_sp_parts/}$_sp_part
  done
  _sp_key=$_sp_root$_sp_parts
  if [ -n "$1" ] && [ -z "$_sp_key" ]; then _sp_key=.; fi
 }
`)
	for _, path := range p.Prepend {
		fmt.Fprintf(b, " _sp_add %s\n", shellQuote(path))
	}
	var patterns []string
	for _, list := range [][]string{p.Prepend, p.Append, p.Remove} {
		for _, s := range list {
			patterns = append(patterns, shellQuote(filepath.Clean(s)))
		}
	}
	fmt.Fprintf(b, " _sp_tail=%s\n", source)
	b.WriteString(` if [ -n "$_sp_tail" ]; then
  while :; do
   _sp_item=${_sp_tail%%:*}
   _sp_normalize "$_sp_item"
`)
	if len(patterns) > 0 {
		fmt.Fprintf(b, "   case $_sp_key in %s) ;; *) _sp_add \"$_sp_item\" ;; esac\n", strings.Join(patterns, "|"))
	} else {
		b.WriteString("   _sp_add \"$_sp_item\"\n")
	}
	b.WriteString(`   case $_sp_tail in *:*) _sp_tail=${_sp_tail#*:} ;; *) break ;; esac
  done
 fi
`)
	for _, path := range p.Append {
		fmt.Fprintf(b, " _sp_add %s\n", shellQuote(path))
	}
	fmt.Fprintf(b, " printf '%%s.' \"$_sp_value\"\n)\nexport %s=\"${%s%%.}\"\n", key, key)
}

// Base 是原声明，Raw 是修改后的原文；两者都以同一个继承项为锚点。
// 从旧声明中按位置移除显式项，保留继承列表以及其他展开后恰好同值的目录。
type pathTemplate struct {
	Base     string `json:"base"`
	Raw      string `json:"raw"`
	Scope    string `json:"scope"`
	External bool   `json:"external,omitempty"`
}

// 原文与当前底层的显式首尾匹配才剥离，外部文件修改后保留无法识别的目录。
func trimDeclared(base, part string, front bool) string {
	if base == part {
		return ""
	}
	if front {
		return strings.TrimPrefix(base, part+":")
	}
	return strings.TrimSuffix(base, ":"+part)
}

func (p pathTemplate) value(key, base string, env, beforeEnv variables) string {
	front, back, inherit := inheritedParts(p.Raw, key)
	if !inherit {
		front = strings.Split(p.Raw, ":")
	}
	expand := func(raw string) string { return (definition{raw, true, true}).value(env) }
	var out []string
	add := func(parts []string) {
		for _, part := range parts {
			value := expand(part)
			if unixReference.MatchString(part) && (value == "" || strings.Contains(value, ":")) {
				continue
			}
			out = append(out, value)
		}
	}
	add(front)
	if inherit {
		before, after, _ := inheritedParts(p.Base, key)
		if len(before) > 0 {
			base = trimDeclared(base, (definition{strings.Join(before, ":"), true, true}).value(beforeEnv), true)
		}
		if len(after) > 0 {
			base = trimDeclared(base, (definition{strings.Join(after, ":"), true, true}).value(beforeEnv), false)
		}
		if base != "" {
			out = append(out, base)
		}
	}
	add(back)
	return strings.Join(out, ":")
}

// 外部声明已在受管区之前求值。先保存当时的显式边界，再按依赖顺序重建列表。
func (p pathTemplate) edges(key string) ([2]string, [2]string) {
	before, after, _ := inheritedParts(p.Base, key)
	edges := [2]string{strings.Join(before, ":"), strings.Join(after, ":")}
	var names [2]string
	for i, edge := range edges {
		if p.External && unixReference.MatchString(edge) {
			names[i] = "__scriptpanel_" + p.Scope + "_" + key + []string{"_before", "_after"}[i]
		}
	}
	return edges, names
}

func (p pathTemplate) write(b *strings.Builder, key string) {
	front, back, inherit := inheritedParts(p.Raw, key)
	if !inherit {
		front = strings.Split(p.Raw, ":")
	}
	before, after, _ := inheritedParts(p.Base, key)
	// 保存的是校验值及两端项数，不把原始环境值放入辅助环境变量。
	marker := "__scriptpanel_" + p.Scope + "_" + key + "_path_state"
	output := key
	if inherit {
		output = marker
	}
	edges, names := p.edges(key)
	for i, name := range names {
		if name != "" {
			edges[i] = `"$` + name + `"`
		} else {
			edges[i] = quoteExpanded(edges[i])
		}
	}
	fmt.Fprintf(b, "%s=$(\n set -- \"${%s-}\" \"${%s-}\" %s %s", output, key, marker, edges[0], edges[1])
	for _, list := range [][]string{front, back} {
		for _, part := range list {
			fmt.Fprint(b, " ", quoteExpanded(part))
		}
	}
	b.WriteString("\n _sp_base=$1 _sp_state=$2 _sp_before=$3 _sp_after=$4\n shift 4\n")
	if inherit {
		b.WriteString(` _sp_unwrap() {
  [ -n "$_sp_state" ] || return 1
  _sp_sum=$(printf '%s' "$_sp_base" | command -p cksum) || return 1
  case $_sp_state in "$_sp_sum;"*) ;; *) return 1 ;; esac
  _sp_counts=${_sp_state#*;} _sp_n=${_sp_counts%;*}
  while [ -n "$_sp_n" ] && [ -n "$_sp_base" ]; do
   case $_sp_base in *:*) _sp_base=${_sp_base#*:} ;; *) _sp_base= ;; esac
   _sp_n=${_sp_n%?}
  done
  _sp_n=${_sp_counts#*;}
  while [ -n "$_sp_n" ] && [ -n "$_sp_base" ]; do
   case $_sp_base in *:*) _sp_base=${_sp_base%:*} ;; *) _sp_base= ;; esac
   _sp_n=${_sp_n%?}
  done
  return 0
 }
 if ! _sp_unwrap; then
`)
		if len(before) > 0 {
			b.WriteString("  case $_sp_base in \"$_sp_before\") _sp_base= ;; \"$_sp_before\":*) _sp_base=${_sp_base#\"$_sp_before\":} ;; esac\n")
		}
		if len(after) > 0 {
			b.WriteString("  case $_sp_base in \"$_sp_after\") _sp_base= ;; *:\"$_sp_after\") _sp_base=${_sp_base%:\"$_sp_after\"} ;; esac\n")
		}
		b.WriteString("  _sp_unwrap || :\n fi\n")
	}
	b.WriteString(" _sp_value= _sp_sep= _sp_count=\n _sp_add() { _sp_value=$_sp_value$_sp_sep$1; _sp_sep=:; _sp_count=.$_sp_count; }\n")
	emit := func(parts []string) {
		for _, part := range parts {
			if unixReference.MatchString(part) {
				b.WriteString(" case $1 in ''|*:*) ;; *) _sp_add \"$1\" ;; esac\n")
			} else {
				b.WriteString(" _sp_add \"$1\"\n")
			}
			b.WriteString(" shift\n")
		}
	}
	emit(front)
	if inherit {
		b.WriteString(" _sp_front=$_sp_count\n if [ -n \"$_sp_base\" ]; then _sp_add \"$_sp_base\"; fi\n _sp_count=\n")
	}
	emit(back)
	if inherit {
		b.WriteString(" _sp_sum=$(printf '%s' \"$_sp_value\" | command -p cksum) && printf '%s;%s;%s' \"$_sp_sum\" \"$_sp_front\" \"$_sp_count\"\n printf '\\n'\n")
	}
	b.WriteString(" printf '%s.' \"$_sp_value\"\n)\n")
	if inherit {
		fmt.Fprintf(b, "%s=\"${%s#*'\n'}\"\n%s=\"${%s%%%%'\n'*}\"\n", key, marker, marker, marker)
		if key == "PATH" {
			fmt.Fprintf(b, "export %s\n", marker)
		}
	}
	fmt.Fprintf(b, "export %s=\"${%s%%.}\"\n", key, key)
	for _, name := range names {
		if name != "" {
			fmt.Fprintf(b, "unset %s\n", name)
		}
	}
}

func loginDefaultPath() string {
	if runtime.GOOS == "darwin" {
		names := []string{"/etc/paths"}
		extra, _ := filepath.Glob("/etc/paths.d/*")
		names = append(names, extra...)
		var paths []string
		for _, name := range names {
			buf, err := os.ReadFile(name)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(buf), "\n") {
				if s := strings.TrimSpace(line); filepath.IsAbs(s) && !slices.Contains(paths, s) {
					paths = append(paths, s)
				}
			}
		}
		if len(paths) > 0 {
			return strings.Join(paths, ":")
		}
	} else if buf, err := os.ReadFile("/etc/login.defs"); err == nil {
		for _, line := range strings.Split(string(buf), "\n") {
			line, _, _ = strings.Cut(line, "#")
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "ENV_PATH" {
				p := strings.TrimPrefix(fields[1], "PATH=")
				if strings.HasPrefix(p, "/") {
					return p
				}
			}
		}
	}
	return "/usr/local/bin:/usr/bin:/bin"
}

// 引用可来自进程启动环境或系统显式声明；临时进程 PATH 不属于登录配置。
func persistentEnvironmentBase(scope string) variables {
	base := initialEnvironment()
	base["PATH"] = loginDefaultPath()
	if scope == "user" {
		file, _ := profilePath("system")
		if p, err := readProfile(file); err == nil {
			d := p.declarations(base)
			for name := range d.exported {
				delete(base, name)
			}
			maps.Copy(base, d.values())
		}
	}
	return base
}
