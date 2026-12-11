// Package i18n 根据界面语言选择软件自带的文案。
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"golang.org/x/text/language"
)

const fallback = "en"

//go:embed locales/*.json
var resources embed.FS

type Language struct {
	Locale string `json:"locale"`
	Name   string `json:"name"`
}

type catalog struct {
	languages []Language
	messages  map[string]map[string]string
	matcher   language.Matcher
}

func loadCatalog(files fs.FS) (*catalog, error) {
	paths, err := fs.Glob(files, "locales/*.json")
	if err != nil {
		return nil, err
	}
	c := &catalog{messages: make(map[string]map[string]string)}
	var tags []language.Tag
	for _, path := range paths {
		data, err := fs.ReadFile(files, path)
		if err != nil {
			return nil, err
		}
		var pack struct {
			Language
			Messages map[string]string `json:"messages"`
		}
		if err := json.Unmarshal(data, &pack); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		tag, err := language.Parse(pack.Locale)
		if err != nil || pack.Name == "" || len(pack.Messages) == 0 || c.messages[tag.String()] != nil {
			return nil, fmt.Errorf("%s: invalid interface language pack", path)
		}
		pack.Locale = tag.String()
		c.languages = append(c.languages, pack.Language)
		c.messages[pack.Locale] = pack.Messages
		tags = append(tags, tag)
	}
	if c.messages[fallback] == nil {
		return nil, fmt.Errorf("missing default interface language pack %s", fallback)
	}
	c.matcher = language.NewMatcher(tags)
	return c, nil
}

var software = func() *catalog {
	c, err := loadCatalog(resources)
	if err != nil {
		panic(err)
	}
	return c
}()

func Languages() []Language { return slices.Clone(software.languages) }

func (c *catalog) match(locales []string) string {
	var tags []language.Tag
	for _, value := range locales {
		name, _, _ := strings.Cut(strings.TrimSpace(value), ".")
		name, _, _ = strings.Cut(name, "@")
		tag, err := language.Parse(strings.ReplaceAll(name, "_", "-"))
		if err == nil && tag != language.Und {
			tags = append(tags, tag)
		}
	}
	if len(tags) > 0 {
		if _, idx, confidence := c.matcher.Match(tags...); confidence != language.No {
			return c.languages[idx].Locale
		}
	}
	return fallback
}

// Resolve 仅为空的界面偏好读取系统语言；规则使用独立的 locale。
func Resolve(preference string) string {
	if strings.TrimSpace(preference) != "" {
		return software.match([]string{preference})
	}
	return software.match(systemLocales())
}

func (c *catalog) text(locale, key string) string {
	messages := c.messages[locale]
	if messages == nil {
		messages = c.messages[c.match([]string{locale})]
	}
	if text := messages[key]; text != "" {
		return text
	}
	if text := c.messages[fallback][key]; text != "" {
		return text
	}
	return key
}

func Text(locale, key string) string { return software.text(locale, key) }

// Messages 将当前界面语言及英文回退文案交给浏览器，新增语言包无需修改网页代码。
func Messages(locale string) map[string]string {
	messages := maps.Clone(software.messages[fallback])
	for key, text := range software.messages[software.match([]string{locale})] {
		if text != "" {
			messages[key] = text
		}
	}
	return messages
}
