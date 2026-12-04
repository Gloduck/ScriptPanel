// Package engine 负责加载规则并驱动 CLI、GUI 共用的运行流程。
package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type Rule struct {
	ID                 string
	Source, Icon       string
	Title, Description any
	Platforms          []string
	Functions          []Function
	Templates          map[string]*Template
}
type Function struct {
	ID, Group string
	Title     any
	Steps     []Step
	templates map[string]*Template
}
type Template struct {
	Inputs  []string
	Steps   []Step
	Outputs map[string]any
}
type Step struct {
	ID, Action, Tool, Call, FinishResult, RollbackFor string
	Title, When, Payload                              any
	RollbackStatuses                                  []string
}

type FileSystem interface {
	RuleFiles(source string) ([]string, error)
	ReadFile(path string) ([]byte, error)
}
type LocalFileSystem struct{ ctx context.Context }

func (LocalFileSystem) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }
func (l LocalFileSystem) RuleFiles(source string) ([]string, error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{source}, nil
	}
	var result []string
	err = filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if l.ctx != nil && l.ctx.Err() != nil {
			return l.ctx.Err()
		}
		ext := strings.ToLower(filepath.Ext(path))
		if d.Type().IsRegular() && (ext == ".yaml" || ext == ".yml") {
			result = append(result, path)
		}
		return nil
	})
	return result, err
}
func LoadRules(sourceFS FileSystem, source string) ([]Rule, error) {
	return loadRules(context.Background(), sourceFS, source)
}
func loadRules(ctx context.Context, sourceFS FileSystem, source string) ([]Rule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths, err := sourceFS.RuleFiles(source)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	var result []Rule
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := sourceFS.ReadFile(path)
		if err != nil {
			return nil, err
		}
		rule, err := ParseRule(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if ids[rule.ID] {
			return nil, fmt.Errorf("%s: 重复的工具 ID %s", path, rule.ID)
		}
		rule.Source = path
		if github, ok := sourceFS.(*githubFS); ok {
			rule.Source = github.fileSource(path)
		}
		ids[rule.ID] = true
		result = append(result, rule)
	}
	return result, nil
}
func ParseRule(data []byte) (Rule, error) {
	var source map[string]any
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return Rule{}, err
	}
	// 日期字段保留规则中的原始文本，不转换为宿主语言的 time.Time。
	preserveDateText(&doc)
	if err := doc.Decode(&source); err != nil {
		return Rule{}, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return Rule{}, fmt.Errorf("规则文件只能包含一个 YAML 文档")
	}
	id, err := requiredString(source, "id")
	if err != nil {
		return Rule{}, err
	}
	rule := Rule{ID: id}
	if icon, exists := source["icon"]; exists {
		var ok bool
		if rule.Icon, ok = icon.(string); !ok {
			return Rule{}, fmt.Errorf("icon 需要字符串")
		}
	}
	if rule.Title, err = textOr(source, "title", id); err != nil {
		return Rule{}, err
	}
	if rule.Description, err = textOr(source, "description", ""); err != nil {
		return Rule{}, err
	}
	if platforms, ok := source["platforms"]; ok {
		rule.Platforms, err = stringList(platforms)
		if err != nil {
			return Rule{}, err
		}
		for _, p := range rule.Platforms {
			if p != "windows" && p != "linux" && p != "macos" {
				return Rule{}, fmt.Errorf("未知平台 %s", p)
			}
		}
	}
	if raw, exists := source["templates"]; exists {
		if rule.Templates, err = parseTemplates(raw); err != nil {
			return Rule{}, err
		}
	}
	funcs, ok := source["functions"].([]any)
	if !ok {
		return Rule{}, fmt.Errorf("functions 需要数组")
	}
	ids := map[string]bool{}
	for _, item := range funcs {
		m, _ := item.(map[string]any)
		f, err := parseFunction(m)
		if err != nil {
			return Rule{}, err
		}
		if ids[f.ID] {
			return Rule{}, fmt.Errorf("重复的功能 ID %s", f.ID)
		}
		if err := validateCalls(f.Steps, rule.Templates); err != nil {
			return Rule{}, fmt.Errorf("功能 %s: %w", f.ID, err)
		}
		if err := validateFormAddresses(f.Steps, rule.Templates); err != nil {
			return Rule{}, fmt.Errorf("功能 %s: %w", f.ID, err)
		}
		f.templates = rule.Templates
		ids[f.ID] = true
		rule.Functions = append(rule.Functions, f)
	}
	return rule, nil
}
func parseFunction(source map[string]any) (Function, error) {
	id, err := requiredString(source, "id")
	if err != nil {
		return Function{}, err
	}
	title, err := textOr(source, "title", id)
	if err != nil {
		return Function{}, err
	}
	f := Function{ID: id, Title: title}
	if _, ok := source["group"]; ok {
		if f.Group, err = requiredString(source, "group"); err != nil {
			return f, fmt.Errorf("功能 %s: %w", id, err)
		}
	}
	f.Steps, err = parseSteps(source["steps"])
	if err != nil {
		return f, fmt.Errorf("功能 %s: %w", id, err)
	}
	return f, nil
}
func parseSteps(raw any) ([]Step, error) {
	steps, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("steps 需要数组")
	}
	var parsed []Step
	ids, forward := map[string]bool{}, map[string]bool{}
	for _, item := range steps {
		m, _ := item.(map[string]any)
		s, err := parseStep(m)
		if err != nil {
			return nil, fmt.Errorf("步骤 %v: %w", m["id"], err)
		}
		if ids[s.ID] {
			return nil, fmt.Errorf("重复的步骤 ID %s", s.ID)
		}
		ids[s.ID] = true
		if s.RollbackFor == "" {
			forward[s.ID] = true
		} else if !forward[s.RollbackFor] {
			return nil, fmt.Errorf("%s.rollbackFor 必须引用前面的正向步骤 %s", s.ID, s.RollbackFor)
		}
		parsed = append(parsed, s)
	}
	return parsed, nil
}
func parseStep(m map[string]any) (Step, error) {
	s := Step{When: true, RollbackStatuses: []string{"success"}}
	var err error
	if s.ID, err = requiredString(m, "id"); err != nil {
		return s, err
	}
	if s.Title, err = textOr(m, "title", s.ID); err != nil {
		return s, err
	}
	if when, ok := m["when"]; ok {
		s.When = when
	}
	for _, k := range []string{"fields", "use", "call", "value", "finish"} {
		if v, ok := m[k]; ok {
			if s.Action != "" {
				return s, fmt.Errorf("每步只能有一个动作")
			}
			s.Action, s.Payload = k, v
		}
	}
	if s.Action == "" {
		return s, fmt.Errorf("缺少步骤动作")
	}
	if s.Action == "use" || s.Action == "call" {
		name, err := requiredString(m, s.Action)
		if err != nil {
			return s, err
		}
		if s.Action == "call" {
			s.Call = name
		} else {
			s.Tool = name
		}
		s.Payload = map[string]any{}
		if v, ok := m["params"]; ok {
			if _, ok := v.(map[string]any); !ok {
				return s, fmt.Errorf("params 需要映射")
			}
			s.Payload = v
		}
	} else if _, ok := m["params"]; ok {
		return s, fmt.Errorf("params 需要与 use 或 call 同用")
	}
	if s.Action == "finish" {
		msg, _ := s.Payload.(map[string]any)
		s.FinishResult, _ = msg["result"].(string)
		if s.FinishResult != "failed" && s.FinishResult != "success" {
			return s, fmt.Errorf("无效的 finish.result")
		}
		var exists bool
		s.Payload, exists = msg["message"]
		if !exists {
			return s, fmt.Errorf("缺少 finish.message")
		}
	}
	if _, ok := m["rollbackFor"]; ok {
		if s.Action != "use" {
			return s, fmt.Errorf("rollbackFor 仅适用于 use")
		}
		if s.RollbackFor, err = requiredString(m, "rollbackFor"); err != nil {
			return s, err
		}
	}
	if value, ok := m["rollbackForStatus"]; ok {
		if s.RollbackFor == "" {
			return s, fmt.Errorf("rollbackForStatus 需要 rollbackFor")
		}
		if text, ok := value.(string); ok {
			s.RollbackStatuses = []string{text}
		} else if s.RollbackStatuses, err = stringList(value); err != nil {
			return s, err
		}
		if len(s.RollbackStatuses) == 0 {
			return s, fmt.Errorf("回滚状态列表为空")
		}
		for _, status := range s.RollbackStatuses {
			if !slices.Contains([]string{"success", "failed", "cancelled"}, status) {
				return s, fmt.Errorf("未知回滚状态 %s", status)
			}
		}
	}
	return s, nil
}
func requiredString(m map[string]any, key string) (string, error) {
	s, ok := m[key].(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%s 需要非空字符串", key)
	}
	return s, nil
}
func stringList(value any) ([]string, error) {
	list, ok := asList(value)
	if !ok {
		return nil, fmt.Errorf("需要字符串数组")
	}
	result := make([]string, len(list))
	for i, v := range list {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("第 %d 项需要字符串", i+1)
		}
		result[i] = s
	}
	return result, nil
}

func preserveDateText(n *yaml.Node) {
	if n.ShortTag() == "!!timestamp" {
		n.Tag = "!!str"
	}
	for _, child := range n.Content {
		preserveDateText(child)
	}
}
