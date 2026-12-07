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
		return nil, fmt.Errorf("parseXml requires a UTF-8 string or bytes")
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("XML must be UTF-8")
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
			return nil, fmt.Errorf("invalid XML: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if len(stack) == 0 && root != nil {
				return nil, fmt.Errorf("XML must have exactly one root element")
			}
			node := &xmlElement{name: t.Name.Local}
			for _, attr := range t.Attr {
				if attr.Name.Space == "xmlns" || attr.Name.Space == "" && attr.Name.Local == "xmlns" {
					continue
				}
				key := "@" + attr.Name.Local
				if _, exists := node.fields[key]; exists {
					return nil, fmt.Errorf("XML element %s has duplicate attribute local name %s", node.name, attr.Name.Local)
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
				return nil, fmt.Errorf("XML contains text outside its root element")
			}
		case xml.Directive:
			return nil, fmt.Errorf("parseXml does not support DTDs or other declarations")
		case xml.ProcInst:
			if strings.EqualFold(t.Target, "xml") && (!first || t.Target != "xml") {
				return nil, fmt.Errorf("the XML declaration must appear at the beginning")
			}
		}
		first = false
	}
	if root == nil {
		return nil, fmt.Errorf("XML is missing its root element")
	}
	return root, nil
}
