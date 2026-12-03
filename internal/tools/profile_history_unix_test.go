//go:build linux || darwin

package tools

import (
	"context"
	"os"
	"strings"
	"testing"

	"scriptpanel/internal/engine"
)

func TestUndoRetainsLegacyInheritedPathFilter(t *testing.T) {
	legacy := emptyManaged()
	legacy.paths["PATH"] = &relativePath{Remove: []string{"/inherited/omitted"}}
	original := "# login settings\n" + legacy.block()
	file := sandboxProfile(t, original)
	r := New()
	ctx := context.Background()
	first, err := r.Call(ctx, "getEnv", Params{"name": "PATH"})
	if err != nil || first.(Params)["rawValue"] != "$PATH" || first.(Params)["isExpanded"] != true {
		t.Fatalf("unexpected previous definition: %v, %v", first, err)
	}
	setTestEnv(t, ctx, r, "user", "PATH", "append", "/new")
	restoreTestEnv(t, engine.RollbackContext(ctx), r, "user", "PATH", first.(Params))
	got, err := os.ReadFile(file)
	if err != nil || string(got) != original {
		t.Fatalf("profile after inverse: %s (%v)", got, err)
	}
	// 同样的文本用作正向声明时，重新展开当前值并移除旧的继承过滤器。
	setTestEnv(t, ctx, r, "user", "PATH", "set", "/alternate")
	setTestEnv(t, ctx, r, "user", "PATH", "setExpanded", "$PATH")
	data, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(data), "/inherited/omitted") || r.environment["PATH"] != "/alternate" {
		t.Fatalf("forward declaration unexpectedly restored filter: %q, %v", data, err)
	}

}

func TestReadPreviouslyGeneratedPathTemplate(t *testing.T) {
	// 该样例由修复前的 Linux 发行版生成，独立于目前的 shell 生成函数。
	block, err := os.ReadFile("testdata/legacy-path-template.profile")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "# 手写配置\nexport SDK_ROOT=/old\n"
	const suffix = "# 保留此注释\n"
	original := prefix + string(block) + suffix
	file := sandboxProfile(t, original)
	r := New()
	ctx := context.Background()
	out, err := r.Call(ctx, "getEnv", Params{"name": "PATH"})
	if err != nil || !strings.HasPrefix(out.(Params)["value"].(string), "/old/bin:") {
		t.Fatalf("读取旧 profile：%#v, %v", out, err)
	}
	_, err = r.Call(ctx, "setEnv", Params{"name": "SDK_ROOT", "value": "/new"})
	if err != nil {
		t.Fatal(err)
	}
	upgraded, err := readProfile(file)
	if err != nil || upgraded.external() != prefix+suffix {
		t.Fatalf("修改旧 profile 后外部文本未保留, %v", err)
	}
	edited := strings.Replace(original, " _sp_unwrap() {", " # custom\n _sp_unwrap() {", 1)
	if err := os.WriteFile(file, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Call(ctx, "setEnv", Params{"name": "SDK_ROOT", "value": "/third"}); err == nil {
		t.Fatal("应保护被人工改动过的旧管理区块")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != edited {
		t.Fatalf("拒绝写入后 profile=%q, %v", data, err)
	}
}
