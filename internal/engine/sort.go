package engine

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
)

// 预先拆开各数字段，比较长度和字面值即可处理任意长度的十进制版本。
func versionParts(version string) ([]string, error) {
	parts := strings.Split(version, ".")
	for i, part := range parts {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return nil, fmt.Errorf("a version must contain dot-separated decimal numbers")
		}
		parts[i] = strings.TrimLeft(part, "0")
	}
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts, nil
}

func compareVersions(a, b []string) int {
	return slices.CompareFunc(a, b, func(x, y string) int {
		if len(x) != len(y) {
			return cmp.Compare(len(x), len(y))
		}
		return strings.Compare(x, y)
	})
}

func sortList(args []any) (any, error) {
	list, ok := asList(args[0])
	if !ok {
		return nil, fmt.Errorf("sort requires a list")
	}
	order, mode := "asc", "text"
	if len(args) >= 2 {
		order, _ = args[1].(string)
		if order != "asc" && order != "desc" {
			return nil, fmt.Errorf("sort order must be asc or desc")
		}
	}
	if len(args) == 3 {
		mode, _ = args[2].(string)
		if mode != "text" && mode != "number" && mode != "version" {
			return nil, fmt.Errorf("sort mode must be text, number or version")
		}
	}
	type item struct {
		value   any
		text    string
		version []string
		number  float64
	}
	items := make([]item, len(list))
	for i, value := range list {
		entry := &items[i]
		entry.value = value
		if mode == "number" {
			n, ok := number(value)
			if !ok || math.IsInf(n, 0) || math.IsNaN(n) {
				return nil, fmt.Errorf("sort item %d must be a finite number", i+1)
			}
			entry.number = n
			continue
		}
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("sort item %d must be a string", i+1)
		}
		entry.text = text
		if mode == "version" {
			var err error
			entry.version, err = versionParts(text)
			if err != nil {
				return nil, fmt.Errorf("sort item %d: %w", i+1, err)
			}
		}
	}
	slices.SortStableFunc(items, func(a, b item) int {
		if order == "desc" {
			a, b = b, a
		}
		switch mode {
		case "number":
			return numericOrder(a.value, b.value, a.number, b.number)
		case "version":
			return compareVersions(a.version, b.version)
		default:
			return strings.Compare(a.text, b.text)
		}
	})
	result := make([]any, len(items))
	for i, entry := range items {
		result[i] = entry.value
	}
	return result, nil
}
