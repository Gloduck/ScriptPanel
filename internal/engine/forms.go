package engine

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"scriptpanel/internal/i18n"
)

type Choice struct {
	Label string
	Value any
}
type Field struct {
	Key, Title, Kind, Mode string
	Value                  any
	Required, Multiple     bool
	Options                []Choice
	Extensions             []string
}

func asList(v any) ([]any, bool) {
	if a, ok := v.([]any); ok {
		return a, true
	}
	if _, bytes := v.([]byte); bytes {
		return nil, false
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Array && rv.Kind() != reflect.Slice {
		return nil, false
	}
	a := make([]any, rv.Len())
	for i := range a {
		a[i] = rv.Index(i).Interface()
	}
	return a, true
}
func localeKey(s string) string {
	s, _, _ = strings.Cut(s, ".")
	s, _, _ = strings.Cut(s, "@")
	return strings.ToLower(strings.ReplaceAll(s, "_", "-"))
}
func Localized(value any, locale string) string {
	if s, ok := value.(string); ok {
		return s
	}
	m, _ := value.(map[string]any)
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	locale = localeKey(locale)
	base, _, _ := strings.Cut(locale, "-")
	for _, lang := range []string{locale, base, "en", "zh"} {
		for _, key := range keys {
			if localeKey(key) == lang {
				if text, ok := m[key].(string); ok {
					return text
				}
			}
		}
	}
	for _, key := range keys {
		if text, ok := m[key].(string); ok {
			return text
		}
	}
	return ""
}
func validateText(v any) error {
	if _, ok := v.(string); ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return fmt.Errorf("expected text or a nonempty language mapping")
	}
	for k, v := range m {
		if _, ok := v.(string); !ok || k == "" {
			return fmt.Errorf("language mapping keys and values must be strings")
		}
	}
	return nil
}
func textOr(m map[string]any, key, fallback string) (any, error) {
	v, ok := m[key]
	if !ok {
		return fallback, nil
	}
	return v, validateText(v)
}
func boolOr(m map[string]any, k string, d bool) (bool, error) {
	v, ok := m[k]
	if !ok {
		return d, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean", k)
	}
	return b, nil
}

// 先判断固定选项的条件，隐藏选项可以引用当前分支中尚未产生的数据。
func (e *Expressions) resolveFormFields(raw any, scope expressionScope) (any, error) {
	list, ok := raw.([]any)
	if !ok {
		return e.resolve(raw, scope)
	}
	fields := make([]any, 0, len(list))
	for _, item := range list {
		field, _ := item.(map[string]any)
		if options, ok := field["options"].([]any); ok {
			visible := make([]any, 0, len(options))
			for _, entry := range options {
				option, _ := entry.(map[string]any)
				if condition, found := option["when"]; found {
					v, err := e.resolve(condition, scope)
					if err != nil {
						return nil, fmt.Errorf("field %v option condition: %w", field["key"], err)
					}
					show, ok := v.(bool)
					if !ok {
						return nil, fmt.Errorf("field %v option condition must be a boolean", field["key"])
					}
					if !show {
						continue
					}
					option = maps.Clone(option)
					delete(option, "when")
					entry = option
				}
				visible = append(visible, entry)
			}
			field = maps.Clone(field)
			field["options"] = visible
			item = field
		}
		fields = append(fields, item)
	}
	return e.resolve(fields, scope)
}
func PrepareFields(definitions any, locale string) ([]Field, error) {
	array, ok := asList(definitions)
	if !ok {
		return nil, fmt.Errorf("fields must be an array")
	}
	var fields []Field
	seen := map[string]bool{}
	for _, item := range array {
		m, _ := item.(map[string]any)
		f, err := prepareField(m, locale)
		if err != nil {
			return nil, fmt.Errorf("field %v: %w", m["key"], err)
		}
		if seen[f.Key] {
			return nil, fmt.Errorf("duplicate field %s", f.Key)
		}
		seen[f.Key] = true
		fields = append(fields, f)
	}
	return fields, nil
}
func prepareField(m map[string]any, locale string) (f Field, err error) {
	if f.Key, err = requiredString(m, "key"); err != nil {
		return f, err
	}
	if f.Kind, err = requiredString(m, "type"); err != nil {
		return f, err
	}
	title, err := textOr(m, "title", f.Key)
	if err != nil {
		return f, err
	}
	f.Title = Localized(title, locale)
	if f.Required, err = boolOr(m, "required", false); err != nil {
		return f, err
	}
	if f.Multiple, err = boolOr(m, "multiple", false); err != nil {
		return f, err
	}
	f.Mode = "file"
	if _, ok := m["mode"]; ok {
		if f.Mode, err = requiredString(m, "mode"); err != nil {
			return f, err
		}
		if f.Mode != "file" && f.Mode != "directory" {
			return f, fmt.Errorf("unknown file selection mode %s", f.Mode)
		}
	}
	if f.Kind != "file" {
		for _, key := range []string{"mode", "multiple", "extensions"} {
			if _, ok := m[key]; ok {
				return f, fmt.Errorf("%s applies only to file fields", key)
			}
		}
	}
	if v, ok := m["extensions"]; ok {
		if f.Mode != "file" {
			return f, fmt.Errorf("extensions cannot be used in directory mode")
		}
		if f.Extensions, err = stringList(v); err != nil {
			return f, err
		}
		for _, s := range f.Extensions {
			if len(s) < 2 || s[0] != '.' || strings.ContainsAny(s, "/\\") {
				return f, fmt.Errorf("invalid file extension %s", s)
			}
		}
	}
	switch f.Kind {
	case "select", "multiSelect":
		if f.Options, err = prepareChoices(m["options"], locale); err != nil {
			return f, err
		}
	case "input", "textarea", "number", "date", "bool", "file":
	default:
		return f, fmt.Errorf("unknown field type %s", f.Kind)
	}
	f.Value = m["value"]
	if f.Value == nil {
		f.Value = m["default"]
	}
	if f.Value == nil && (f.Multiple || f.Kind == "multiSelect") {
		f.Value = []any{}
	}
	return f, nil
}
func prepareChoices(source any, locale string) ([]Choice, error) {
	var options []Choice
	if items, ok := asList(source); ok {
		for _, v := range items {
			m, _ := v.(map[string]any)
			visible, err := boolOr(m, "when", true)
			if err != nil {
				return nil, fmt.Errorf("option: %w", err)
			}
			if !visible {
				continue
			}
			if err := validateText(m["label"]); err != nil {
				return nil, err
			}
			value, ok := m["value"]
			if !ok {
				return nil, fmt.Errorf("option is missing a value")
			}
			options = append(options, Choice{Localized(m["label"], locale), value})
		}
		return options, nil
	}
	m, _ := source.(map[string]any)
	rows, ok := asList(m["from"])
	if !ok {
		return nil, fmt.Errorf("options.from must be an array")
	}
	_, hasLabel := m["labelKey"]
	_, hasValue := m["valueKey"]
	if !hasLabel && !hasValue {
		for _, row := range rows {
			text, ok := row.(string)
			if !ok {
				return nil, fmt.Errorf("options.from must be an array of strings when labelKey and valueKey are omitted")
			}
			options = append(options, Choice{text, text})
		}
		return options, nil
	}
	labelKey, err := requiredString(m, "labelKey")
	if err != nil {
		return nil, err
	}
	valueKey, err := requiredString(m, "valueKey")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		label, _ := objectField(row, labelKey)
		text, ok := label.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be text", labelKey)
		}
		value, exists := objectField(row, valueKey)
		if !exists {
			return nil, fmt.Errorf("option is missing %s", valueKey)
		}
		options = append(options, Choice{text, value})
	}
	return options, nil
}
func Submit(fields []Field, data map[string]any) (map[string]any, error) {
	return SubmitLocalized(fields, data, "zh")
}

// SubmitLocalized 按界面语言返回输入提示，规则提供的字段标题和选项已在表单建立时解析。
func SubmitLocalized(fields []Field, data map[string]any, uiLocale string) (map[string]any, error) {
	output := map[string]any{}
	for _, f := range fields {
		value, ok := data[f.Key]
		if !ok {
			value = f.Value
		}
		v, err := f.validate(value, uiLocale)
		if err != nil {
			cause := fmt.Errorf(i18n.Text(uiLocale, "forms.validation.fieldError"), f.Key, err)
			return nil, &diagnosticError{cause: TraceError(cause), key: "forms.validation.diagnostic", args: []any{f.Key, f.Kind}}
		}
		output[f.Key] = v
	}
	return output, nil
}
func (f Field) validate(v any, uiLocale string) (any, error) {
	a, isList := asList(v)
	text, isText := v.(string)
	if f.Required && (v == nil || (isText && text == "") || (isList && len(a) == 0)) {
		return nil, errors.New(i18n.Text(uiLocale, "forms.validation.required"))
	}
	if v == nil {
		if f.Multiple || f.Kind == "multiSelect" {
			return []any{}, nil
		}
		return nil, nil
	}
	valid := true
	switch f.Kind {
	case "input", "textarea":
		valid = isText
	case "date":
		_, err := time.Parse("2006-01-02", text)
		valid = isText && (text == "" || err == nil)
	case "bool":
		_, valid = v.(bool)
	case "number":
		_, valid = number(v)
	case "select":
		valid = f.ChoiceIndex(v) >= 0
	case "multiSelect":
		valid = isList
		for _, item := range a {
			if f.ChoiceIndex(item) < 0 {
				valid = false
				break
			}
		}
	case "file":
		if f.Multiple {
			if !isList {
				return nil, errors.New(i18n.Text(uiLocale, "forms.validation.pathsExpected"))
			}
			out := make([]any, len(a))
			for i, v := range a {
				p, err := f.file(v, uiLocale)
				if err != nil {
					return nil, err
				}
				out[i] = p
			}
			return out, nil
		}
		if isText && text == "" {
			return nil, nil
		}
		return f.file(v, uiLocale)
	default:
		valid = false
	}
	if !valid {
		return nil, fmt.Errorf(i18n.Text(uiLocale, "forms.validation.invalidValue"), f.Kind, v)
	}
	return v, nil
}

// ChoiceValues 返回多选字段当前选中的原始值，兼容工具返回的具体切片类型。
func (f Field) ChoiceValues() []any {
	values, _ := asList(f.Value)
	return values
}

// ChoiceIndex 在引擎内比较原始值，避免选项经由浏览器时丢失整数精度。
func (f Field) ChoiceIndex(v any) int {
	for i, option := range f.Options {
		if equal(v, option.Value) {
			return i
		}
	}
	return -1
}
func (f Field) file(v any, uiLocale string) (string, error) {
	s, ok := v.(string)
	if !ok || s == "" {
		return "", errors.New(i18n.Text(uiLocale, "forms.validation.pathRequired"))
	}
	p, err := filepath.Abs(s)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if f.Mode == "directory" {
		if !info.IsDir() {
			return "", fmt.Errorf(i18n.Text(uiLocale, "forms.validation.notDirectory"), p)
		}
	} else {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf(i18n.Text(uiLocale, "forms.validation.notFile"), p)
		}
		if len(f.Extensions) > 0 {
			for _, suffix := range f.Extensions {
				if strings.HasSuffix(strings.ToLower(p), strings.ToLower(suffix)) {
					return p, nil
				}
			}
			return "", fmt.Errorf(i18n.Text(uiLocale, "forms.validation.extensionMismatch"), p)
		}
	}
	return p, nil
}
