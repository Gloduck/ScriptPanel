package tools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"scriptpanel/internal/engine"
)

type variables = map[string]string

func envKey(k string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(k)
	}
	return k
}
func initialEnvironment() variables {
	env := variables{}
	for _, item := range os.Environ() {
		k, v, found := strings.Cut(item, "=")
		if found && k != "" {
			env[envKey(k)] = v
		}
	}
	return env
}
func validName(name string) bool {
	if name == "" {
		return false
	}
	for i, c := range name {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func samePath(a, b string) bool {
	return a == b || a != "" && b != "" && envKey(filepath.Clean(a)) == envKey(filepath.Clean(b))
}

type change struct {
	k, mode  string
	value    *string
	expanded bool
}

func validEnvKey(key, scope string) bool {
	if scope != "run" && runtime.GOOS != "windows" {
		return validName(key)
	}
	return key != "" && !strings.ContainsAny(key, "=\x00")
}

func parseChange(p Params, key string, deleting bool) (change, error) {
	c := change{k: key, mode: "set"}
	if deleting {
		return c, nil
	}
	if _, ok := p["mode"]; ok {
		var err error
		c.mode, err = str(p, "mode")
		if err != nil {
			return c, err
		}
	}
	if !slices.Contains([]string{"set", "setExpanded", "prepend", "append", "remove"}, c.mode) {
		return c, fmt.Errorf("unknown mode %s", c.mode)
	}
	if _, ok := p["expanded"]; ok {
		return c, errors.New("expanded is no longer supported; use mode set or setExpanded")
	}
	value, ok := p["value"]
	if !ok {
		return c, errors.New("missing value")
	}
	if value != nil {
		v, ok := value.(string)
		if !ok || strings.ContainsRune(v, 0) {
			return c, errors.New("environment variable value must be a string or null")
		}
		c.value = &v
	}
	switch c.mode {
	case "set":
	case "setExpanded":
		if c.value == nil {
			return c, errors.New("setExpanded requires a string value")
		}
		c.mode, c.expanded = "set", true
	default:
		if c.value == nil || *c.value == "" || strings.ContainsRune(*c.value, os.PathListSeparator) {
			return c, errors.New("path entry must be a single non-empty directory")
		}
	}
	return c, nil
}

// definition 保存配置中的原文，区分未设置、空字符串和可展开字符串。
type definition struct {
	raw              string
	expanded, exists bool
}

var unixReference = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*\})`)
var windowsReference = regexp.MustCompile(`%([^%=\x00]+)%`)

func references() *regexp.Regexp {
	if runtime.GOOS == "windows" {
		return windowsReference
	}
	return unixReference
}
func referenceName(token string) string {
	if runtime.GOOS == "windows" {
		return envKey(token[1 : len(token)-1])
	}
	return strings.Trim(token[1:], "{}")
}
func (d definition) value(env variables) string {
	if !d.expanded {
		return d.raw
	}
	return references().ReplaceAllStringFunc(d.raw, func(token string) string {
		v, ok := env[referenceName(token)]
		if !ok && runtime.GOOS == "windows" {
			return token
		}
		return v
	})
}
func literalVariable(env variables, k string) definition {
	v, ok := env[k]
	return definition{raw: v, exists: ok}
}

// 具体目录按平台规则比较；模板不能 Clean，否则不同引用中的 .. 可能被合并。
func equalPathItem(a, b string, expanded bool) bool {
	if expanded {
		return envKey(a) == envKey(b)
	}
	return samePath(a, b)
}

func (c change) updated(old definition) (definition, error) {
	if c.mode == "set" {
		if c.value == nil {
			return definition{}, nil
		}
		return definition{*c.value, c.expanded, true}, nil
	}
	if !old.exists {
		return old, fmt.Errorf("environment variable %s is undefined in this scope", c.k)
	}
	item := *c.value
	template := old.expanded && references().MatchString(item)
	if template {
		for _, token := range references().FindAllString(item, -1) {
			if referenceName(token) == c.k {
				return old, errors.New("cannot modify the path entry that inherits the variable itself")
			}
		}
	}
	next := old
	var parts []string
	if next.raw != "" {
		parts = strings.Split(next.raw, string(os.PathListSeparator))
	}
	count := len(parts)
	hasAnchor := false
	parts = slices.DeleteFunc(parts, func(part string) bool {
		if next.expanded {
			for _, token := range references().FindAllString(part, -1) {
				if referenceName(token) == c.k {
					hasAnchor = true
					return false
				}
			}
		}
		return (next.expanded && references().MatchString(part)) == template && equalPathItem(part, item, template)
	})
	switch c.mode {
	case "remove":
		if count == len(parts) {
			if hasAnchor {
				return old, errors.New("target is not an explicit entry in the path list with an inherited reference")
			}
			return old, nil
		}
	case "prepend":
		parts = append([]string{item}, parts...)
	case "append":
		parts = append(parts, item)
	}
	next.raw = strings.Join(parts, string(os.PathListSeparator))
	return next, nil
}

func referenceNameIfWhole(path string) string {
	if token := references().FindString(path); token != "" && token == path {
		return referenceName(token)
	}
	return ""
}

func inheritedParts(raw, key string) (front, back []string, ok bool) {
	parts := strings.Split(raw, string(os.PathListSeparator))
	anchor := -1
	for i, part := range parts {
		for _, token := range references().FindAllString(part, -1) {
			if referenceName(token) != key {
				continue
			}
			if anchor >= 0 || part != token {
				return nil, nil, false
			}
			anchor = i
		}
	}
	if anchor < 0 {
		return nil, nil, false
	}
	return parts[:anchor], parts[anchor+1:], true
}

// 持久配置和当前进程继承的 PATH 可能不同。规则按逆序写回旧定义时，
// 同时恢复对应的运行时 PATH，避免把本次追加的目录再次当作继承值。
type livePathItem struct {
	raw, value string
	template   bool
	inherited  bool
	scope      string
}
type envEdit struct {
	scope, key            string
	before, after         definition
	liveBefore, liveAfter definition
	previousItems         []livePathItem
}

func (r *Runtime) pathItems(key string) []livePathItem {
	if items, ok := r.livePaths[key]; ok {
		return slices.Clone(items)
	}
	var items []livePathItem
	if value := r.environment[key]; value != "" {
		for _, part := range strings.Split(value, string(os.PathListSeparator)) {
			items = append(items, livePathItem{raw: part, value: part, inherited: true})
		}
	}
	return items
}

func (r *Runtime) definitionItems(d definition, key, scope string, base []livePathItem, inheritedList bool) []livePathItem {
	var items []livePathItem
	if d.raw == "" {
		return items
	}
	for _, part := range strings.Split(d.raw, string(os.PathListSeparator)) {
		if d.expanded && referenceNameIfWhole(part) == key {
			if len(base) == 0 && part != d.raw && !inheritedList {
				base = []livePathItem{{}}
			}
			items = append(items, base...)
			continue
		}
		isRef := d.expanded && references().MatchString(part)
		value := (definition{part, isRef, true}).value(r.environment)
		if inheritedList && runtime.GOOS != "windows" && isRef && (value == "" || strings.ContainsRune(value, os.PathListSeparator)) {
			continue
		}
		items = append(items, livePathItem{raw: part, value: value, template: isRef, scope: scope})
	}
	return items
}

func (r *Runtime) declaredPathItems(key string, old definition, scope string) ([]livePathItem, []bool) {
	items := r.pathItems(key)
	declared := make([]bool, len(items))
	// 新运行继承的是具体字符串。仅在其明示的前缀/后缀整体吻合时恢复模板身份，
	// 不能通过找到一个展开后同值的目录而推断它是某条引用。
	windowsPath := windowsScopedPath(scope, key)
	if old.expanded || windowsPath && old.exists {
		var indices []int
		for i, item := range items {
			if item.inherited || item.scope == scope {
				indices = append(indices, i)
			}
		}
		raw := strings.Split(old.raw, string(os.PathListSeparator))
		anchor := -1
		if old.expanded {
			anchor = slices.IndexFunc(raw, func(s string) bool { return referenceNameIfWhole(s) == key })
		}
		inherited := maps.Clone(r.environment)
		for i := len(r.envEdits) - 1; i >= 0; i-- {
			edit := r.envEdits[i]
			if edit.liveBefore.exists {
				inherited[edit.key] = edit.liveBefore.raw
			} else {
				delete(inherited, edit.key)
			}
		}
		mark := func(parts []string, start int) {
			if start < 0 || start+len(parts) > len(indices) {
				return
			}
			for i, part := range parts {
				item := items[indices[start+i]]
				if !item.inherited {
					if envKey(item.raw) != envKey(part) {
						return
					}
					continue
				}
				def := definition{part, old.expanded, true}
				if envKey(def.value(inherited)) != envKey(item.value) && envKey(def.value(r.environment)) != envKey(item.value) {
					return
				}
			}
			for i, part := range parts {
				index := indices[start+i]
				declared[index] = true
				item := &items[index]
				item.raw = part
				item.template = old.expanded && references().MatchString(part)
				item.scope = scope
				item.inherited = false
			}
		}
		if anchor >= 0 {
			mark(raw[:anchor], 0)
			mark(raw[anchor+1:], len(indices)-(len(raw)-anchor-1))
		} else if len(raw) == len(indices) {
			mark(raw, 0)
		} else if windowsPath {
			if scope == "system" {
				mark(raw, 0)
			} else {
				mark(raw, len(indices)-len(raw))
			}
		}
	}
	return items, declared
}

func windowsScopedPath(scope, key string) bool {
	return runtime.GOOS == "windows" && scope != "run" && key == "PATH"
}

// Windows 启动时先加载系统 PATH，再附加用户 PATH。只替换能归属于本范围的目录。
func splitScopedPath(items []livePathItem, scope string) (selected, other []livePathItem) {
	for _, item := range items {
		if item.scope == scope {
			selected = append(selected, item)
		} else {
			other = append(other, item)
		}
	}
	return selected, other
}

func joinScopedPath(scope string, selected, other []livePathItem) []livePathItem {
	if scope == "system" {
		return append(selected, other...)
	}
	return append(other, selected...)
}

func (r *Runtime) replaceWindowsPath(scope string, old, next definition) []livePathItem {
	current, declared := r.declaredPathItems("PATH", old, scope)
	selected, other := splitScopedPath(current, scope)
	_, _, inherits := inheritedParts(next.raw, "PATH")
	if next.expanded && inherits {
		if _, _, hadAnchor := inheritedParts(old.raw, "PATH"); old.expanded && hadAnchor {
			selected = selected[:0]
			for i, item := range current {
				if item.scope == scope && !declared[i] {
					selected = append(selected, item)
				}
			}
		}
		selected = r.definitionItems(next, "PATH", scope, selected, true)
	} else {
		selected = r.definitionItems(next, "PATH", scope, nil, false)
	}
	return joinScopedPath(scope, selected, other)
}

func (r *Runtime) editLivePath(c change, old definition, scope string) ([]livePathItem, error) {
	items, declared := r.declaredPathItems(c.k, old, scope)
	if _, exists := r.environment[c.k]; !exists {
		// 当前进程尚未加载这个变量，从指定范围的显式项开始同步。
		items = r.definitionItems(old, c.k, scope, nil, false)
		declared = make([]bool, len(items))
		for i := range declared {
			declared[i] = true
		}
	}
	windowsPath := windowsScopedPath(scope, c.k)
	var other []livePathItem
	if windowsPath {
		items, other = splitScopedPath(items, scope)
	}
	raw := *c.value
	template := old.expanded && references().MatchString(raw)
	item := livePathItem{raw: raw, value: raw, template: template, scope: scope}
	if template && c.mode != "remove" {
		item.value = (definition{raw, true, true}).value(r.environment)
		if item.value == "" || strings.ContainsRune(item.value, os.PathListSeparator) {
			return nil, errors.New("expanded path entry must be a single non-empty directory")
		}
	}
	_, _, anchored := inheritedParts(old.raw, c.k)
	declaredOnly := !windowsPath && scope != "run" && old.expanded && anchored
	kept := items[:0]
	for i, v := range items {
		eligible := !declaredOnly || declared[i]
		if eligible && v.template == template && equalPathItem(v.raw, raw, template) {
			continue
		}
		if eligible && scope != "run" && v.scope == scope && v.template {
			v.value = (definition{v.raw, true, true}).value(r.environment)
			if runtime.GOOS != "windows" && (v.value == "" || strings.ContainsRune(v.value, os.PathListSeparator)) {
				continue
			}
		}
		kept = append(kept, v)
	}
	items = kept
	switch c.mode {
	case "prepend":
		items = append([]livePathItem{item}, items...)
	case "append":
		items = append(items, item)
	}
	if windowsPath {
		items = joinScopedPath(scope, items, other)
	}
	return items, nil
}

func (r *Runtime) setLiveItems(key string, items []livePathItem) {
	if items == nil {
		delete(r.livePaths, key)
		return
	}
	if r.livePaths == nil {
		r.livePaths = map[string][]livePathItem{}
	}
	r.livePaths[key] = items
}

func (r *Runtime) syncLive(scope string, c change, old, next definition, items []livePathItem, rollback bool) {
	live := literalVariable(r.environment, c.k)
	beforeItems := r.livePaths[c.k]
	if rollback && c.mode == "set" {
		for i := len(r.envEdits) - 1; i >= 0; i-- {
			last := r.envEdits[i]
			if last.key != c.k {
				continue
			}
			// 其他变量可能没有回滚步骤，只检查该变量最近一次写入。
			if last.scope == scope && last.after == old && last.before == next && last.liveAfter == live {
				if last.liveBefore.exists {
					r.environment[c.k] = last.liveBefore.raw
				} else {
					delete(r.environment, c.k)
				}
				r.setLiveItems(c.k, last.previousItems)
				r.envEdits = slices.Delete(r.envEdits, i, i+1)
				return
			}
			break
		}
	}
	if scope != "run" && !old.exists && !next.exists && c.mode == "set" {
		return
	}
	_, _, inherits := inheritedParts(next.raw, c.k)
	inherits = c.mode == "set" && scope != "run" && next.expanded && inherits && (runtime.GOOS != "windows" || old.exists)
	windowsPath := windowsScopedPath(scope, c.k)
	if windowsPath && c.mode == "set" {
		items = r.replaceWindowsPath(scope, old, next)
	} else if c.mode == "set" {
		items = nil
		if !next.exists {
			delete(r.environment, c.k)
		} else {
			base := r.pathItems(c.k)
			if _, _, hadAnchor := inheritedParts(old.raw, c.k); inherits && old.expanded && hadAnchor {
				previous, declared := r.declaredPathItems(c.k, old, scope)
				base = previous[:0]
				for i, item := range previous {
					if !declared[i] {
						base = append(base, item)
					}
				}
			}
			items = r.definitionItems(next, c.k, scope, base, inherits)
			if !inherits {
				r.environment[c.k] = next.value(r.environment)
			}
		}
	}
	if c.mode != "set" || inherits || windowsPath {
		var values []string
		for _, item := range items {
			values = append(values, item.value)
		}
		if windowsPath && !next.exists && len(items) == 0 {
			delete(r.environment, c.k)
		} else if next.exists || live.exists || len(items) > 0 {
			r.environment[c.k] = strings.Join(values, string(os.PathListSeparator))
		}
	}
	r.setLiveItems(c.k, items)
	after := literalVariable(r.environment, c.k)
	r.envEdits = append(r.envEdits, envEdit{scope, c.k, old, next, live, after, beforeItems})
}

func (r *Runtime) envTool(ctx context.Context, name string, p Params) (any, error) {
	scope := "user"
	if _, ok := p["scope"]; ok {
		var err error
		scope, err = str(p, "scope")
		if err != nil {
			return nil, err
		}
	}
	if scope != "run" && scope != "user" && scope != "system" {
		return nil, fmt.Errorf("unknown environment variable scope %s", scope)
	}
	if name == "checkEnvAccess" {
		readable, writable := true, true
		if scope != "run" {
			var err error
			readable, writable, err = persistentEnvAccess(scope)
			if err != nil {
				return nil, err
			}
		}
		return Params{"readable": readable, "writable": writable}, nil
	}
	if _, ok := p["changes"]; ok {
		return nil, fmt.Errorf("%s accepts one variable at a time and does not support changes", name)
	}
	key, err := str(p, "name")
	if err != nil {
		return nil, err
	}
	if !validEnvKey(key, scope) {
		return nil, errors.New("invalid environment variable name")
	}
	key = envKey(key)
	old := literalVariable(r.environment, key)
	visible := old
	if scope != "run" {
		old, visible, err = readPersistent(scope, key)
		if err != nil {
			return nil, err
		}
	}
	if name == "getEnv" {
		var value, raw any
		if old.exists {
			value, raw = visible.raw, old.raw
		}
		return Params{"exists": old.exists, "value": value, "rawValue": raw, "isExpanded": old.expanded}, nil
	}
	c, err := parseChange(p, key, name == "deleteEnv")
	if err != nil {
		return nil, err
	}
	next, err := c.updated(old)
	if err != nil {
		return nil, err
	}
	var items []livePathItem
	if scope == "run" {
		// run 没有持久类型。引用只在本次赋值时展开，随后按具体值编辑。
		if next.expanded {
			next = definition{raw: next.value(r.environment), exists: true}
		}
		if c.mode != "set" {
			items = r.definitionItems(next, key, scope, nil, false)
		}
	} else if c.mode != "set" {
		items, err = r.editLivePath(c, old, scope)
		if err != nil {
			return nil, err
		}
	}
	changed := next != old
	rollback := engine.IsRollback(ctx)
	// 用户的 shell 声明在受管区之前执行，原文相同也要在末尾落实本次赋值。
	unixSet := runtime.GOOS != "windows" && name == "setEnv"
	if scope != "run" && (changed || unixSet) {
		if err = r.commitPersistent(scope, c, old, next, rollback); err != nil {
			return nil, err
		}
	}
	if changed || name == "setEnv" && (scope == "run" || c.mode != "remove" && next.exists || rollback) {
		r.syncLive(scope, c, old, next, items, rollback)
	} else if name == "setEnv" {
		live := literalVariable(r.environment, c.k)
		r.envEdits = append(r.envEdits, envEdit{scope, c.k, old, next, live, live, r.livePaths[c.k]})
	}
	if name == "deleteEnv" {
		return Params{"removed": changed}, nil
	}
	return Params{"scope": scope}, nil
}
