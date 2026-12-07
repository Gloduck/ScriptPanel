package engine

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/language"
)

type builtin struct {
	name     string
	min, max int
	call     func([]Thunk) (any, error)
}

func (b builtin) Name() string { return b.name }
func (b builtin) Evaluate(args []Thunk) (any, error) {
	if len(args) < b.min || (b.max >= 0 && len(args) > b.max) {
		return nil, fmt.Errorf("%s: incorrect number of arguments", b.name)
	}
	return b.call(args)
}
func registerBuiltins(e *Expressions) {
	e.registerListExpressions()
	register := func(name string, min, max int, fn func([]any) (any, error)) {
		e.Register(builtin{name, min, max, func(args []Thunk) (any, error) {
			values := make([]any, len(args))
			for i, get := range args {
				v, err := get()
				if err != nil {
					return nil, err
				}
				values[i] = v
			}
			return fn(values)
		}})
	}
	stringsFn := func(name string, min, max int, fn func([]string) (any, error)) {
		register(name, min, max, func(v []any) (any, error) {
			args := make([]string, len(v))
			for i, x := range v {
				s, ok := x.(string)
				if !ok {
					return nil, fmt.Errorf("%s argument %d must be a string", name, i+1)
				}
				args[i] = s
			}
			return fn(args)
		})
	}
	e.Register(builtin{"if", 3, 3, func(a []Thunk) (any, error) {
		v, err := a[0]()
		if err != nil {
			return nil, err
		}
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("if condition must be a boolean")
		}
		if b {
			return a[1]()
		}
		return a[2]()
	}})
	e.Register(builtin{"coalesce", 2, 2, func(a []Thunk) (any, error) {
		v, err := a[0]()
		if err != nil || v != nil {
			return v, err
		}
		return a[1]()
	}})
	stringsFn("trim", 1, 1, func(a []string) (any, error) { return strings.TrimSpace(a[0]), nil })
	stringsFn("toLower", 1, 1, func(a []string) (any, error) { return cases.Lower(language.Und).String(a[0]), nil })
	stringsFn("toUpper", 1, 1, func(a []string) (any, error) { return cases.Upper(language.Und).String(a[0]), nil })
	stringsFn("toNumber", 1, 1, func(a []string) (any, error) { return parseDecimal(a[0]) })
	register("toString", 1, 1, func(a []any) (any, error) { return formatNumber(a[0]) })
	register("convertBase", 3, 3, convertBase)
	stringsFn("concat", 2, -1, func(a []string) (any, error) { return strings.Join(a, ""), nil })
	register("join", 2, 2, func(a []any) (any, error) {
		items, err := stringList(a[0])
		if err != nil {
			return nil, fmt.Errorf("join: %w", err)
		}
		separator, ok := a[1].(string)
		if !ok {
			return nil, fmt.Errorf("join separator must be a string")
		}
		return strings.Join(items, separator), nil
	})
	stringsFn("split", 2, 2, func(a []string) (any, error) {
		// 使用规则的数组表示，拆分结果可以直接作为工具的数组参数。
		parts, _ := asList(strings.Split(a[0], a[1]))
		return parts, nil
	})
	stringsFn("equalsIgnoreCase", 2, 2, func(a []string) (any, error) { return strings.EqualFold(a[0], a[1]), nil })
	stringsFn("contains", 2, 2, func(a []string) (any, error) { return strings.Contains(a[0], a[1]), nil })
	register("regexExtract", 2, 3, regexExtract)
	register("parseXml", 1, 1, func(a []any) (any, error) { return parseXML(a[0]) })
	register("typeOf", 1, 1, func(a []any) (any, error) { return valueType(a[0]) })
	register("toArray", 1, 1, func(a []any) (any, error) {
		if a[0] == nil {
			return []any{}, nil
		}
		if list, ok := asList(a[0]); ok {
			return list, nil
		}
		return []any{a[0]}, nil
	})
	register("distinct", 1, 1, distinctList)
	register("sort", 1, 3, sortList)
	stringsFn("stringLength", 1, 1, func(a []string) (any, error) { return utf8.RuneCountInString(a[0]), nil })
	register("listLength", 1, 1, func(a []any) (any, error) {
		l, ok := asList(a[0])
		if !ok {
			return nil, fmt.Errorf("listLength requires a list")
		}
		return len(l), nil
	})
	stringsFn("parseEndpoint", 1, 1, func(a []string) (any, error) { return parseEndpoint(a[0]), nil })
	register("toJson", 1, 1, func(a []any) (any, error) {
		data, err := json.Marshal(a[0])
		if err != nil {
			return nil, fmt.Errorf("toJson: %w", err)
		}
		return string(data), nil
	})
	register("parseJson", 1, 1, func(a []any) (any, error) {
		var data []byte
		switch v := a[0].(type) {
		case string:
			data = []byte(v)
		case []byte:
			data = v
		default:
			return nil, fmt.Errorf("parseJson requires text or bytes")
		}
		if !utf8.Valid(data) {
			return nil, fmt.Errorf("JSON must be UTF-8")
		}
		data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
		var value any
		if !json.Valid(data) {
			return nil, fmt.Errorf("invalid JSON")
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		return value, nil
	})
	stringsFn("encodeText", 2, 2, func(a []string) (any, error) { return EncodeText(a[0], a[1]) })
	register("decodeText", 2, 2, func(a []any) (any, error) {
		data, ok := a[0].([]byte)
		s, ok2 := a[1].(string)
		if !ok || !ok2 {
			return nil, fmt.Errorf("decodeText requires bytes and an encoding name")
		}
		return DecodeText(data, s)
	})
	stringsFn("pathJoin", 2, -1, func(a []string) (any, error) { return joinPath(a[0], a[1:]) })
	register("pathEquals", 3, 3, pathEquals)
	stringsFn("pathListContains", 3, 3, func(a []string) (any, error) {
		return pathListContains(a[0], a[1], a[2])
	})
	stringsFn("executableName", 2, 2, func(a []string) (any, error) {
		windows, err := platformWindows(a[0])
		if err != nil {
			return nil, err
		}
		name := a[1]
		base := strings.TrimLeft(path.Base(strings.ReplaceAll(name, "\\", "/")), ".")
		if windows && path.Ext(base) == "" {
			name += ".exe"
		}
		return name, nil
	})
	stringsFn("fileName", 2, -1, func(a []string) (any, error) {
		windows, err := platformWindows(a[0])
		if err != nil {
			return nil, err
		}
		p := a[1]
		if windows {
			p = strings.ReplaceAll(p, "\\", "/")
			if len(p) >= 2 && p[1] == ':' {
				p = p[2:]
			}
		}
		p = strings.TrimRight(p, "/")
		name := p[strings.LastIndexByte(p, '/')+1:]
		end := len(name)
		for _, s := range a[2:] {
			i := len(name) - len(s)
			if i >= 0 && i < end && strings.EqualFold(name[i:], s) {
				end = i
			}
		}
		return name[:end], nil
	})
}

func regexExtract(args []any) (any, error) {
	text, textOK := args[0].(string)
	pattern, patternOK := args[1].(string)
	if !textOK || !patternOK {
		return nil, fmt.Errorf("regexExtract text and pattern must be strings")
	}
	re, err := regexp.CompilePOSIX(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid regexExtract pattern: %w", err)
	}
	group := 0
	if len(args) == 3 {
		n, ok := number(args[2])
		if !ok || n < 0 || n != math.Trunc(n) {
			return nil, fmt.Errorf("regexExtract group must be a nonnegative integer")
		}
		if n > float64(re.NumSubexp()) {
			return nil, fmt.Errorf("regexExtract group is outside the range 0..%d", re.NumSubexp())
		}
		group = int(n)
	}
	match := re.FindStringSubmatchIndex(text)
	if match == nil || match[2*group] < 0 {
		return nil, nil
	}
	return text[match[2*group]:match[2*group+1]], nil
}

func platformWindows(s string) (bool, error) {
	switch s {
	case "windows":
		return true, nil
	case "linux", "macos":
		return false, nil
	default:
		return false, fmt.Errorf("unknown platform %s", s)
	}
}

func pathEquals(args []any) (any, error) {
	platform, ok := args[0].(string)
	if !ok {
		return nil, fmt.Errorf("pathEquals platform must be a string")
	}
	windows, err := platformWindows(platform)
	if err != nil {
		return nil, err
	}
	var paths [2]string
	for i, value := range args[1:] {
		if value == nil {
			continue
		}
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("pathEquals paths must be strings or null")
		}
		if s != "" {
			paths[i], _ = joinPath(platform, []string{s})
		}
	}
	if paths[0] == "" || paths[1] == "" {
		return false, nil
	}
	return paths[0] == paths[1] || windows && strings.EqualFold(paths[0], paths[1]), nil
}

// 只匹配列表中明写的项。含变量标记的路径保留拼法，避免整理 .. 时跨过引用。
func pathListContains(platform, list, item string) (bool, error) {
	windows, err := platformWindows(platform)
	if err != nil || item == "" {
		return false, err
	}
	separator, marker := ":", "$"
	if windows {
		separator, marker = ";", "%"
	}
	normalized := func(value string) string {
		if strings.Contains(value, marker) {
			return value
		}
		clean, _ := joinPath(platform, []string{value})
		return clean
	}
	want := normalized(item)
	for _, part := range strings.Split(list, separator) {
		if part == "" {
			continue
		}
		got := normalized(part)
		if got == want || windows && strings.EqualFold(got, want) {
			return true, nil
		}
	}
	return false, nil
}

// 分离盘符/共享根再整理分段，因而可在 Linux 上计算 Windows 的 UNC 路径。
func joinPath(platform string, parts []string) (string, error) {
	windows, err := platformWindows(platform)
	if err != nil {
		return "", err
	}
	prefix := ""
	var components []string
	rooted := false
	for _, part := range parts {
		if windows {
			part = strings.ReplaceAll(part, "\\", "/")
			if strings.HasPrefix(part, "//") {
				p := strings.SplitN(strings.TrimLeft(part, "/"), "/", 3)
				prefix = "//" + p[0]
				if len(p) > 1 {
					prefix += "/" + p[1]
				}
				rooted = true
				components = nil
				part = ""
				if len(p) > 2 {
					part = p[2]
				}
			} else if len(part) >= 2 && part[1] == ':' && ((part[0] >= 'a' && part[0] <= 'z') || (part[0] >= 'A' && part[0] <= 'Z')) {
				if !strings.EqualFold(prefix, part[:2]) {
					rooted = false
					components = nil
				}
				prefix, part = part[:2], part[2:]
			}
		}
		if strings.HasPrefix(part, "/") {
			rooted = true
			components = nil
		}
		for _, s := range strings.Split(part, "/") {
			switch s {
			case "", ".":
				continue
			case "..":
				if n := len(components); n > 0 && components[n-1] != ".." {
					components = components[:n-1]
					continue
				}
				if rooted {
					continue
				}
			}
			components = append(components, s)
		}
	}
	p := prefix
	if rooted && (!strings.HasPrefix(prefix, "//") || len(components) > 0) {
		p += "/"
	}
	p += strings.Join(components, "/")
	if p == "" {
		p = "."
	}
	if windows {
		p = strings.ReplaceAll(p, "/", "\\")
	}
	return p, nil
}
func charset(label string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(label), "_", "-"))
}
func EncodeText(text, label string) ([]byte, error) {
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("input is not valid text")
	}
	switch charset(label) {
	case "utf-8", "utf8":
		return []byte(text), nil
	case "ascii", "us-ascii", "latin1", "latin-1", "iso-8859-1":
		limit := rune(255)
		if strings.Contains(charset(label), "ascii") {
			limit = 127
		}
		out := make([]byte, 0, len(text))
		for _, c := range text {
			if c > limit {
				return nil, fmt.Errorf("%q cannot be encoded in %s", c, label)
			}
			out = append(out, byte(c))
		}
		return out, nil
	case "utf-16", "utf-16le", "utf-16be":
		var order binary.ByteOrder = binary.LittleEndian
		if charset(label) == "utf-16be" {
			order = binary.BigEndian
		}
		units := utf16.Encode([]rune(text))
		out := make([]byte, 2*len(units))
		for i, c := range units {
			order.PutUint16(out[2*i:], c)
		}
		if charset(label) == "utf-16" {
			out = append([]byte{0xff, 0xfe}, out...)
		}
		return out, nil
	}
	enc, err := htmlindex.Get(label)
	if err != nil || enc == nil {
		return nil, fmt.Errorf("unknown encoding %q", label)
	}
	return enc.NewEncoder().Bytes([]byte(text))
}
func DecodeText(data []byte, label string) (string, error) {
	switch charset(label) {
	case "utf-8", "utf8":
		if !utf8.Valid(data) {
			return "", fmt.Errorf("invalid UTF-8 bytes")
		}
		return string(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})), nil
	case "ascii", "us-ascii", "latin1", "latin-1", "iso-8859-1":
		seven := strings.Contains(charset(label), "ascii")
		var out strings.Builder
		for _, c := range data {
			if seven && c > 127 {
				return "", fmt.Errorf("invalid ASCII bytes")
			}
			out.WriteRune(rune(c))
		}
		return out.String(), nil
	case "utf-16", "utf-16le", "utf-16be":
		var order binary.ByteOrder = binary.LittleEndian
		if charset(label) == "utf-16be" {
			order = binary.BigEndian
		}
		if charset(label) == "utf-16" && bytes.HasPrefix(data, []byte{0xfe, 0xff}) {
			order = binary.BigEndian
		}
		if len(data)%2 != 0 {
			return "", fmt.Errorf("invalid UTF-16 byte count")
		}
		if len(data) >= 2 && order.Uint16(data) == 0xfeff {
			data = data[2:]
		}
		units := make([]uint16, len(data)/2)
		for i := range units {
			units[i] = order.Uint16(data[2*i:])
		}
		for i := 0; i < len(units); i++ {
			c := units[i]
			if c < 0xd800 || c > 0xdfff {
				continue
			}
			if c >= 0xdc00 || i+1 >= len(units) || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
				return "", fmt.Errorf("invalid UTF-16 surrogate pair")
			}
			i++
		}
		return string(utf16.Decode(units)), nil
	}
	enc, err := htmlindex.Get(label)
	if err != nil || enc == nil {
		return "", fmt.Errorf("unknown encoding %q", label)
	}
	out, err := enc.NewDecoder().Bytes(data)
	if err != nil {
		return "", err
	}
	if bytes.Contains(out, []byte(string(utf8.RuneError))) {
		check, err := enc.NewEncoder().Bytes(out)
		if err != nil || !bytes.Equal(check, data) {
			return "", fmt.Errorf("invalid %s bytes", label)
		}
	}
	return string(out), nil
}
