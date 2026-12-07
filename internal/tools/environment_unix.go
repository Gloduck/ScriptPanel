//go:build linux || darwin

package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

const markerStart = "# >>> ScriptPanel environment >>>\n"
const markerEnd = "# <<< ScriptPanel environment <<<\n"

func profilePath(scope string) (string, error) {
	if scope == "system" {
		if runtime.GOOS == "darwin" {
			return "/etc/zprofile", nil
		}
		return "/etc/profile", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch filepath.Base(os.Getenv("SHELL")) {
	case "zsh":
		if dir := os.Getenv("ZDOTDIR"); dir != "" {
			home = dir
		}
		return filepath.Join(home, ".zshenv"), nil
	case "bash":
		for _, name := range []string{".bash_profile", ".bash_login"} {
			p := filepath.Join(home, name)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return filepath.Join(home, ".profile"), nil
}
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

type managed struct {
	values   map[string]*string
	paths    map[string]*relativePath
	expanded map[string]bool
}

func emptyManaged() managed {
	return managed{paths: map[string]*relativePath{}, values: map[string]*string{}, expanded: map[string]bool{}}
}
func (m managed) block() string {
	return m.render(doubleQuoteExpanded)
}

func (m managed) render(quoteValue func(string) string) string {
	if len(m.values) == 0 && len(m.paths) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(markerStart)
	encoded, _ := json.Marshal(m.values)
	fmt.Fprintf(&b, "# %s\n", encoded)
	if plan := m.paths["PATH"]; plan != nil {
		encoded, _ = json.Marshal(plan)
		fmt.Fprintf(&b, "# relative PATH %s\n", encoded)
	}
	if len(m.paths) > 0 {
		extra := maps.Clone(m.paths)
		delete(extra, "PATH")
		if len(extra) > 0 {
			encoded, _ = json.Marshal(extra)
			fmt.Fprintf(&b, "# relative variables %s\n", encoded)
		}
	}
	if len(m.expanded) > 0 {
		encoded, _ = json.Marshal(m.expanded)
		fmt.Fprintf(&b, "# expanded %s\n", encoded)
	}
	keys := m.keys()
	for _, k := range keys {
		if plan := m.paths[k]; plan != nil && plan.Template != nil && plan.Template.External {
			edges, names := plan.Template.edges(k)
			for i, name := range names {
				if name != "" {
					fmt.Fprintf(&b, "%s=%s\n", name, quoteExpanded(edges[i]))
				}
			}
		}
	}
	for _, k := range keys {
		v, ok := m.values[k]
		if ok {
			if v == nil {
				fmt.Fprintf(&b, "unset %s\n", k)
			} else {
				value := shellQuote(*v)
				if m.expanded[k] {
					value = quoteValue(*v)
				}
				fmt.Fprintf(&b, "export %s=%s\n", k, value)
			}
		}
		if plan := m.paths[k]; plan != nil {
			plan.write(&b, k)
		}
	}
	b.WriteString(markerEnd)
	return b.String()
}

// 整个声明只用一对双引号，只让 $NAME 和 ${NAME} 在登录 shell 中展开。
func doubleQuoteExpanded(raw string) string {
	var b strings.Builder
	b.WriteByte('"')
	start := 0
	for _, span := range unixReference.FindAllStringIndex(raw, -1) {
		b.WriteString(doubleQuoteLiteral.Replace(raw[start:span[0]]))
		b.WriteString(raw[span[0]:span[1]])
		start = span[1]
	}
	b.WriteString(doubleQuoteLiteral.Replace(raw[start:]))
	b.WriteByte('"')
	return b.String()
}

var doubleQuoteLiteral = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")

// 只拼接合法的变量引用。其余文本全部单引号转义，包含反引号和命令替换也按字面保存。
func quoteExpanded(raw string) string {
	var b strings.Builder
	pos := 0
	for _, m := range unixReference.FindAllStringIndex(raw, -1) {
		if m[0] > pos {
			b.WriteString(shellQuote(raw[pos:m[0]]))
		}
		fmt.Fprintf(&b, `"${%s-}"`, referenceName(raw[m[0]:m[1]]))
		pos = m[1]
	}
	if pos < len(raw) || b.Len() == 0 {
		b.WriteString(shellQuote(raw[pos:]))
	}
	return b.String()
}

// 管理区块中先写引用的变量，再写依赖它的声明。
func (m managed) keys() []string {
	keys := make([]string, 0, len(m.values)+1)
	for k := range m.values {
		keys = append(keys, k)
	}
	for k := range m.paths {
		if _, ok := m.values[k]; !ok && k != "PATH" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	if _, ok := m.values["PATH"]; m.paths["PATH"] != nil && !ok {
		keys = append(keys, "PATH")
	}
	var ordered []string
	seen := map[string]bool{}
	var visit func(string)
	visit = func(k string) {
		if seen[k] {
			return
		}
		seen[k] = true
		var expressions []string
		if m.expanded[k] && m.values[k] != nil {
			expressions = append(expressions, *m.values[k])
		}
		if plan := m.paths[k]; plan != nil && plan.Template != nil {
			expressions = append(expressions, plan.Template.Raw)
		}
		for _, raw := range expressions {
			for _, token := range unixReference.FindAllString(raw, -1) {
				ref := referenceName(token)
				if _, ok := m.values[ref]; ok || m.paths[ref] != nil {
					visit(ref)
				}
			}
		}
		ordered = append(ordered, k)
	}
	for _, k := range keys {
		visit(k)
	}
	return ordered
}

type profile struct {
	text       string
	start, end int
	managed    managed
}

func readProfile(path string) (profile, error) {
	buf, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return profile{}, err
	}
	p := profile{string(buf), len(buf), len(buf), emptyManaged()}
	i := 0
	if !strings.HasPrefix(p.text, markerStart) {
		i = strings.Index(p.text, "\n"+markerStart)
		if i < 0 {
			return p, nil
		}
		i++
	}
	p.start = i
	line, rest, _ := strings.Cut(p.text[i+len(markerStart):], "\n")
	raw, ok := strings.CutPrefix(line, "# ")
	if !ok {
		return p, errors.New("environment block is missing metadata")
	}
	if err = json.Unmarshal([]byte(raw), &p.managed.values); err != nil || p.managed.values == nil {
		return p, errors.New("invalid environment block metadata")
	}
	for k := range p.managed.values {
		if !validName(k) {
			return p, fmt.Errorf("invalid environment variable name %q", k)
		}
	}
	line, tail, _ := strings.Cut(rest, "\n")
	if strings.HasPrefix(line, "# relative PATH ") {
		plan := new(relativePath)
		if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "# relative PATH ")), plan); err != nil {
			return p, err
		}
		p.managed.paths["PATH"] = plan
		line, tail, _ = strings.Cut(tail, "\n")
	}
	if meta, ok := strings.CutPrefix(line, "# relative variables "); ok {
		var extra map[string]*relativePath
		if err := json.Unmarshal([]byte(meta), &extra); err != nil {
			return p, err
		}
		for name, plan := range extra {
			if !validName(name) || name == "PATH" || plan == nil {
				return p, errors.New("invalid path variable metadata")
			}
			p.managed.paths[name] = plan
		}
		line, _, _ = strings.Cut(tail, "\n")
	}
	if strings.HasPrefix(line, "# expanded ") {
		if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "# expanded ")), &p.managed.expanded); err != nil || p.managed.expanded == nil {
			return p, errors.New("invalid environment variable reference metadata")
		}
		for k, yes := range p.managed.expanded {
			if !yes || p.managed.values[k] == nil {
				return p, errors.New("invalid expandable environment variable")
			}
		}
	}
	for _, plan := range p.managed.paths {
		if plan.Template != nil && plan.Template.Scope != "user" && plan.Template.Scope != "system" {
			return p, errors.New("invalid path template scope")
		}
	}
	block := p.managed.block()
	if !strings.HasPrefix(p.text[i:], block) {
		// 既有配置曾把展开引用与字面片段分别加引号。两种格式都逐字核对。
		block = p.managed.render(quoteExpanded)
	}
	if block == "" || !strings.HasPrefix(p.text[i:], block) {
		return p, errors.New("the managed environment configuration was modified")
	}
	p.end = i + len(block)
	if strings.Contains(p.text[p.end:], markerStart) {
		return p, errors.New("multiple environment configuration blocks found")
	}
	return p, nil
}
func (p profile) external() string { return p.text[:p.start] + p.text[p.end:] }
func (p profile) declarations(base variables) shellDeclarations {
	d := emptyDeclarations()
	d.assigned = maps.Clone(base)
	d.parse(p.text[:p.start])
	beforeManaged := maps.Clone(d.assigned)
	for _, k := range p.managed.keys() {
		if v, ok := p.managed.values[k]; ok {
			if v == nil {
				delete(d.opaque, k)
				delete(d.assigned, k)
				delete(d.definitions, k)
				d.exported[k] = false
			} else {
				def := definition{*v, p.managed.expanded[k], true}
				d.assignDefinition(k, def)
				d.exported[k] = true
			}
		}
		if plan := p.managed.paths[k]; plan != nil {
			before := d.definitions[k]
			if !before.exists {
				before = definition{"$" + k, true, true}
			}
			d.definitions[k] = definition{plan.value(before.raw), before.expanded, true}
			value := plan.value(d.assigned[k])
			if plan.Template != nil {
				d.definitions[k] = definition{plan.Template.Raw, true, true}
				beforeEnv := d.assigned
				if plan.Template.External {
					beforeEnv = beforeManaged
				}
				value = plan.Template.value(k, value, d.assigned, beforeEnv)
			}
			d.assigned[k] = value
			d.exported[k] = true
		}
	}
	d.parse(p.text[p.end:])
	return d
}
func readPersistent(scope, key string) (definition, definition, error) {
	file, err := profilePath(scope)
	if err != nil {
		return definition{}, definition{}, err
	}
	p, err := readProfile(file)
	if err != nil {
		return definition{}, definition{}, err
	}
	d := p.declarations(persistentEnvironmentBase(scope))
	if !d.exported[key] {
		return definition{}, definition{}, nil
	}
	if d.opaque[key] {
		return definition{}, definition{}, fmt.Errorf("cannot safely parse the shell declaration for %s", key)
	}
	return d.definitions[key], literalVariable(d.assigned, key), nil
}

func (p profile) updated(scope string, c change, old, next definition) (managed, error) {
	external := emptyDeclarations()
	external.parse(p.external())
	base := external.definitions[c.k]
	if !external.exported[c.k] {
		base = definition{}
	}
	m := p.managed
	plan := m.paths[c.k]
	_, _, inherits := inheritedParts(old.raw, c.k)
	templateEdit := c.mode != "set" && old.expanded && inherits
	_, _, setInherited := inheritedParts(next.raw, c.k)
	setInherited = c.mode == "set" && next.expanded && setInherited
	if templateEdit || setInherited {
		rawBase := old.raw
		if plan != nil && plan.Template != nil {
			rawBase = plan.Template.Base
		}
		if setInherited {
			// 整串 set 替换该变量的旧覆盖；继承项以本文件原有声明为基础。
			_, _, oldInherits := inheritedParts(old.raw, c.k)
			if old.exists && !(old.expanded && oldInherits) {
				rawBase = ""
				if old != base {
					m.values[c.k] = &old.raw
					m.expanded[c.k] = old.expanded
					if !old.expanded {
						delete(m.expanded, c.k)
					}
				}
			} else if plan == nil || plan.Template == nil {
				rawBase = base.raw
			}
			plan = nil
		}
		for _, raw := range []string{rawBase, next.raw} {
			for _, token := range unixReference.FindAllString(raw, -1) {
				if referenceName(token) == c.k {
					if _, _, ok := inheritedParts(raw, c.k); !ok {
						return m, errors.New("cannot edit compound or repeated inherited references without losing their meaning")
					}
				}
			}
		}
		if plan == nil {
			plan = new(relativePath)
			m.paths[c.k] = plan
		}
		_, override := m.values[c.k]
		before, after, _ := inheritedParts(rawBase, c.k)
		_, _, inherits := inheritedParts(next.raw, c.k)
		external := !override && inherits && unixReference.MatchString(strings.Join(append(before, after...), ":"))
		plan.Template = &pathTemplate{Base: rawBase, Raw: next.raw, Scope: scope, External: external}
		return m, nil
	} else if c.mode != "set" && !old.expanded && (plan != nil || old == next && base == old && m.values[c.k] == nil) {
		// 对已位于目标位置的手写项重新执行增删，以保留条件语句在登录时加入的目录。
		if plan == nil {
			plan = new(relativePath)
			m.paths[c.k] = plan
		}
		underlay := base
		if v := m.values[c.k]; v != nil {
			underlay = definition{*v, m.expanded[c.k], true}
		}
		plan.change(c, underlay)
		return m, nil
	}
	delete(m.paths, c.k)
	delete(m.expanded, c.k)
	if !next.exists && !base.exists {
		delete(m.values, c.k)
	} else if !next.exists {
		m.values[c.k] = nil
	} else {
		m.values[c.k] = &next.raw
		if next.expanded {
			m.expanded[c.k] = true
		}
	}
	return m, nil
}

// 旧版本可能记录过“排除继承目录”的规则，不能仅从 PATH 原文重建。
// 记录同一次运行针对该变量的覆盖项，回写旧定义时只恢复该变量。
type profileEntry struct {
	value    definition
	override bool
	plan     *relativePath
}
type profileEdit struct {
	before, after      definition
	oldEntry, newEntry profileEntry
}
type profileHistory map[[2]string][]profileEdit

func (m managed) entry(key string) profileEntry {
	v, ok := m.values[key]
	entry := profileEntry{override: ok}
	if v != nil {
		entry.value = definition{*v, m.expanded[key], true}
	}
	if plan := m.paths[key]; plan != nil {
		entry.plan = &relativePath{Prepend: slices.Clone(plan.Prepend), Append: slices.Clone(plan.Append), Remove: slices.Clone(plan.Remove), Template: plan.Template}
	}
	return entry
}

func (entry profileEntry) restore(m managed, key string) {
	delete(m.values, key)
	delete(m.expanded, key)
	delete(m.paths, key)
	if entry.override {
		m.values[key] = nil
		if entry.value.exists {
			m.values[key] = &entry.value.raw
			if entry.value.expanded {
				m.expanded[key] = true
			}
		}
	}
	if entry.plan != nil {
		m.paths[key] = entry.plan
	}
}

func (r *Runtime) commitPersistent(scope string, c change, original, next definition, rollback bool) error {
	path, err := profilePath(scope)
	if err != nil {
		return err
	}
	if info, e := os.Lstat(path); e == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
	}
	p, err := readProfile(path)
	if err != nil {
		return err
	}
	d := p.declarations(persistentEnvironmentBase(scope))
	stored := d.definitions[c.k]
	if !d.exported[c.k] {
		stored = definition{}
	}
	if d.exported[c.k] && d.opaque[c.k] {
		return errors.New("cannot edit the existing shell declaration without losing its meaning")
	}
	if stored != original {
		return errors.New("environment configuration changed concurrently; retry the operation")
	}
	historyKey := [2]string{path, c.k}
	history := r.profileHistory[historyKey]
	before := p.managed.entry(c.k)
	restore := false
	if rollback && len(history) > 0 && c.mode == "set" {
		last := history[len(history)-1]
		if last.after == original && last.before == next && reflect.DeepEqual(last.newEntry, before) {
			last.oldEntry.restore(p.managed, c.k)
			restore = true
		}
	}
	if !restore && (original != next || next.exists && c.mode != "remove") {
		p.managed, err = p.updated(scope, c, original, next)
		if err != nil {
			return err
		}
	}
	// 没有匹配项时不移动区块，否则可能改变它与后续手写声明的优先级。
	noChange := c.mode == "remove" && original == next || restore && reflect.DeepEqual(before, p.managed.entry(c.k))
	block := p.managed.block()
	text := p.external()
	if block != "" && text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if noChange || text+block == p.text {
		// 即使重复声明只需复用现有区块，回滚时也只能撤销本次步骤。
		if !rollback {
			if r.profileHistory == nil {
				r.profileHistory = profileHistory{}
			}
			r.profileHistory[historyKey] = append(history, profileEdit{original, next, before, before})
		}
		if restore {
			r.profileHistory[historyKey] = history[:len(history)-1]
		}
		return nil
	}
	lock, err := os.OpenFile(path+".scriptpanel.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	// 只在需要更改文件时加锁；已经等效的声明不要求目录可写。
	current, err := readProfile(path)
	if err != nil {
		return err
	}
	if current.text != p.text {
		return errors.New("environment configuration changed concurrently; retry the operation")
	}
	mode := os.FileMode(0600)
	if scope == "system" {
		mode = 0644
	}
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".scriptpanel-profile-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if _, err = f.WriteString(text + block); err != nil {
		return err
	}
	if err = freezeTemp(f, path, true); err != nil {
		return err
	}
	if restore {
		r.profileHistory[historyKey] = history[:len(history)-1]
	} else {
		if r.profileHistory == nil {
			r.profileHistory = profileHistory{}
		}
		r.profileHistory[historyKey] = append(history, profileEdit{original, next, before, p.managed.entry(c.k)})
	}
	return nil
}
