package engine

import (
	"fmt"
	"slices"
	"strings"
)

func parseTemplates(raw any) (map[string]*Template, error) {
	definitions, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("templates must be a mapping")
	}
	templates := make(map[string]*Template, len(definitions))
	for name, definition := range definitions {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("template name cannot be empty")
		}
		t, err := parseTemplate(definition)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
		templates[name] = t
	}
	for name, t := range templates {
		if err := validateCalls(t.Steps, templates); err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
	}
	// 也检查没有从功能入口调用的模板，以免潜伏的循环进入已加载规则。
	visiting := map[string]bool{}
	done := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if visiting[name] {
			return fmt.Errorf("cyclic template call: %s", name)
		}
		if done[name] {
			return nil
		}
		visiting[name] = true
		for _, step := range templates[name].Steps {
			if step.Action == "call" {
				if err := visit(step.Call); err != nil {
					return err
				}
			}
		}
		delete(visiting, name)
		done[name] = true
		return nil
	}
	for name := range templates {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	for name, t := range templates {
		if err := validateFormAddresses(t.Steps, templates); err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
	}
	return templates, nil
}

func parseTemplate(raw any) (*Template, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("template definition must be a mapping")
	}
	t := &Template{}
	var err error
	t.Steps, err = parseSteps(m["steps"])
	if err != nil {
		return nil, err
	}
	if inputs, exists := m["inputs"]; exists {
		t.Inputs, err = stringList(inputs)
		if err != nil {
			return nil, fmt.Errorf("inputs: %w", err)
		}
		seen := map[string]bool{}
		for _, name := range t.Inputs {
			if strings.TrimSpace(name) == "" || seen[name] {
				return nil, fmt.Errorf("empty or duplicate parameter name: %q", name)
			}
			seen[name] = true
		}
	}
	if outputs, exists := m["outputs"]; exists {
		t.Outputs, ok = outputs.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("outputs must be a mapping")
		}
	}
	return t, nil
}

func validateCalls(steps []Step, templates map[string]*Template) error {
	for _, s := range steps {
		if s.Action != "call" {
			continue
		}
		t, ok := templates[s.Call]
		if !ok {
			return fmt.Errorf("step %s references unknown template %s", s.ID, s.Call)
		}
		params := s.Payload.(map[string]any)
		for _, name := range t.Inputs {
			if _, ok := params[name]; !ok {
				return fmt.Errorf("step %s calls %s without required parameter %s", s.ID, s.Call, name)
			}
		}
		for name := range params {
			if !slices.Contains(t.Inputs, name) {
				return fmt.Errorf("step %s calls %s with unexpected parameter %s", s.ID, s.Call, name)
			}
		}
	}
	return nil
}

// CLI 的表单地址以点连接调用步骤与表单步骤。仅当两个地址实际相撞时拒绝规则。
// 比较共享前缀的两个分支；同名模板的子图按剩余前缀复用，避免枚举所有调用链。
func validateFormAddresses(steps []Step, templates map[string]*Template) error {
	type branch struct {
		id, template string
	}
	branches := func(steps []Step) []branch {
		var result []branch
		for _, step := range steps {
			switch step.Action {
			case "fields":
				result = append(result, branch{id: step.ID})
			case "call":
				result = append(result, branch{step.ID, step.Call})
			}
		}
		return result
	}
	memo := map[[2]branch]bool{}
	var overlap func(branch, branch) bool
	overlap = func(a, b branch) bool {
		if len(a.id) > len(b.id) {
			a, b = b, a
		}
		if a.id == b.id && (a.template == "" || b.template == "") {
			return a.template == b.template
		}
		if a.template == "" || (a.id != b.id && !strings.HasPrefix(b.id, a.id+".")) {
			return false
		}
		rest := strings.TrimPrefix(b.id, a.id)
		key := [2]branch{{template: a.template}, {rest, b.template}}
		if found, ok := memo[key]; ok {
			return found
		}
		for _, left := range branches(templates[a.template].Steps) {
			if rest == "" {
				for _, right := range branches(templates[b.template].Steps) {
					if overlap(left, right) {
						memo[key] = true
						return true
					}
				}
			} else if overlap(left, branch{rest[1:], b.template}) {
				memo[key] = true
				return true
			}
		}
		memo[key] = false
		return false
	}
	all := branches(steps)
	byID := make(map[string]branch, len(all))
	for _, b := range all {
		byID[b.id] = b
	}
	for _, b := range all {
		for i, c := range b.id {
			if c == '.' {
				if a, ok := byID[b.id[:i]]; ok && overlap(a, b) {
					return fmt.Errorf("steps %s and %s have conflicting form addresses", a.id, b.id)
				}
			}
		}
	}
	return nil
}
