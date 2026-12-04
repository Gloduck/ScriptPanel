package i18n

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"sort"
	"testing"
	"testing/fstest"
)

func TestBuiltInMessagePacksMatch(t *testing.T) {
	type pack struct{ Messages map[string]string }
	read := func(path string) pack {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var p pack
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Messages) == 0 {
			t.Fatalf("空语言包 %s", path)
		}
		return p
	}
	en, zh := read("locales/en.json"), read("locales/zh.json")
	verbs := regexp.MustCompile(`%(?:\[[0-9]+\])?[-+#0 ]*[0-9]*(?:\.[0-9]+)?[a-zA-Z%]`)
	for k, v := range en.Messages {
		chinese, ok := zh.Messages[k]
		if !ok || chinese == "" || v == "" {
			t.Errorf("缺少文本 %q", k)
			continue
		}
		if !reflect.DeepEqual(verbs.FindAllString(v, -1), verbs.FindAllString(chinese, -1)) {
			t.Errorf("%s 的格式占位符不一致：%q / %q", k, v, chinese)
		}
	}
	for k := range zh.Messages {
		if _, ok := en.Messages[k]; !ok {
			t.Errorf("英文包缺少 %q", k)
		}
	}
}

func TestAdditionalLanguageFallsBackToEnglish(t *testing.T) {
	files := fstest.MapFS{}
	for _, name := range []string{"en", "zh"} {
		path := "locales/" + name + ".json"
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = &fstest.MapFile{Data: data}
	}
	var english struct{ Messages map[string]string }
	if err := json.Unmarshal(files["locales/en.json"].Data, &english); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(english.Messages))
	for k := range english.Messages {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) < 2 {
		t.Fatal("基础语言包应提供至少两个文案")
	}
	translated, missing := keys[0], keys[1]
	data, err := json.Marshal(map[string]any{"locale": "fr", "name": "Français", "messages": map[string]string{translated: "Message de test"}})
	if err != nil {
		t.Fatal(err)
	}
	files["locales/fr.json"] = &fstest.MapFile{Data: data}
	catalog, err := loadCatalog(files)
	if err != nil {
		t.Fatal(err)
	}
	if got := catalog.match([]string{"fr_CA.UTF-8"}); got != "fr" {
		t.Fatalf("附加语言未参与系统语言匹配 %q", got)
	}
	if got := catalog.text("fr", translated); got != "Message de test" {
		t.Fatalf("未加载附加语言 %q", got)
	}
	if got := catalog.text("fr", missing); got != english.Messages[missing] {
		t.Fatalf("缺少键时没有使用英文 %q", got)
	}
}
