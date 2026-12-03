package engine

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

type xmlElement struct {
	name   string
	fields map[string]any
	text   strings.Builder
}

func (e *xmlElement) add(name string, value any) {
	if e.fields == nil {
		e.fields = map[string]any{}
	}
	switch prior := e.fields[name].(type) {
	case nil:
		e.fields[name] = value
	case []any:
		e.fields[name] = append(prior, value)
	default:
		e.fields[name] = []any{prior, value}
	}
}

func (e *xmlElement) value() any {
	text := e.text.String()
	if len(e.fields) == 0 {
		return text
	}
	if strings.Trim(text, " \t\r\n") != "" {
		e.fields["#text"] = text
	}
	return e.fields
}

func parseXML(body any) (any, error) {
	var data []byte
	switch body := body.(type) {
	case string:
		data = []byte(body)
	case []byte:
		data = body
	default:
		return nil, fmt.Errorf("parseXml 需要 UTF-8 字符串或字节")
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("XML 需要 UTF-8")
	}
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	var root map[string]any
	var stack []*xmlElement
	first := true
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("无效 XML: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if len(stack) == 0 && root != nil {
				return nil, fmt.Errorf("XML 只能有一个根元素")
			}
			node := &xmlElement{name: t.Name.Local}
			for _, attr := range t.Attr {
				if attr.Name.Space == "xmlns" || attr.Name.Space == "" && attr.Name.Local == "xmlns" {
					continue
				}
				key := "@" + attr.Name.Local
				if _, exists := node.fields[key]; exists {
					return nil, fmt.Errorf("XML 元素 %s 的属性 %s 本地名重复", node.name, attr.Name.Local)
				}
				node.add(key, attr.Value)
			}
			stack = append(stack, node)
		case xml.EndElement:
			last := len(stack) - 1
			node := stack[last]
			stack = stack[:last]
			if last == 0 {
				root = map[string]any{node.name: node.value()}
			} else {
				stack[last-1].add(node.name, node.value())
			}
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			} else if len(bytes.Trim(t, " \t\r\n")) != 0 {
				return nil, fmt.Errorf("XML 根元素外含有文本")
			}
		case xml.Directive:
			return nil, fmt.Errorf("parseXml 不支持 DTD 或其他声明")
		case xml.ProcInst:
			if strings.EqualFold(t.Target, "xml") && (!first || t.Target != "xml") {
				return nil, fmt.Errorf("XML 声明必须位于开头")
			}
		}
		first = false
	}
	if root == nil {
		return nil, fmt.Errorf("XML 缺少根元素")
	}
	return root, nil
}
