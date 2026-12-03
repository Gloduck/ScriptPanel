package tools

import (
	"strings"
	"testing"
)

func TestRegistryExpansionUsesScopedDefinitions(t *testing.T) {
	lookup := func(scope, name string) (definition, error) {
		table := map[string]map[string]definition{
			"user":   {"EXAMPLE": {"%SYSTEMBASE%/user", true, true}},
			"system": {"SYSTEMBASE": {"system", false, true}, "PATH": {"systembin", false, true}},
		}
		return table[scope][name], nil
	}
	d := definition{"%Path%;%example%;%INHERITED%;%MISSING%", true, true}
	got, err := expandRegistryDefinition("user", "PATH", d, variables{"PATH": "live", "SYSTEMBASE": "live", "INHERITED": "live"}, lookup)
	if err != nil || got != "systembin;system/user;live;%MISSING%" {
		t.Fatalf("expanded registry value %q, %v", got, err)
	}
}

func TestRegistryEnvironmentPathModes(t *testing.T) {
	const raw = `%JAVA_HOME%\bin`
	const fixed = `C:\JDK\bin`
	for _, scope := range []string{"user", "system"} {
		t.Run(scope, func(t *testing.T) {
			old := definition{raw: fixed, expanded: true, exists: true}
			edit := func(mode string, old definition) definition {
				t.Helper()
				c, err := parseChange(Params{"mode": mode, "value": raw}, "PATH", false)
				if err != nil {
					t.Fatal(err)
				}
				next, err := c.updated(old)
				if err != nil {
					t.Fatal(err)
				}
				return next
			}
			next := edit("prepend", old)
			if !next.expanded || next.raw != raw+";"+fixed || edit("prepend", next) != next {
				t.Fatalf("重复前置后持久定义 %#v", next)
			}
			lookup := func(_, key string) (definition, error) {
				if key == "JAVA_HOME" {
					return definition{raw: `C:\JDK 2`, exists: true}, nil
				}
				return definition{}, nil
			}
			value, err := expandRegistryDefinition(scope, "PATH", next, nil, lookup)
			if err != nil || value != `C:\JDK 2\bin;`+fixed {
				t.Fatalf("展开结果 %q, %v", value, err)
			}
			removed := edit("remove", next)
			if removed.raw != fixed || edit("append", removed).raw != fixed+";"+raw {
				t.Fatalf("按原文移除后 %#v", removed)
			}
		})
	}
}

func TestRegistryPathEditsPreserveDefinitionType(t *testing.T) {
	for _, expanded := range []bool{false, true} {
		old := definition{raw: "", expanded: expanded, exists: true}
		appendItem, err := parseChange(Params{"mode": "append", "value": `C:\jdk\bin`}, "PATH", false)
		if err != nil {
			t.Fatal(err)
		}
		appended, err := appendItem.updated(old)
		if err != nil || appended != (definition{raw: `C:\jdk\bin`, expanded: expanded, exists: true}) {
			t.Fatalf("追加后的定义为 %#v，错误=%v", appended, err)
		}
		removeItem, err := parseChange(Params{"mode": "remove", "value": `c:\JDK\BIN`}, "PATH", false)
		if err != nil {
			t.Fatal(err)
		}
		removed, err := removeItem.updated(appended)
		if err != nil || removed != old {
			t.Fatalf("移除最后一项后定义为 %#v，错误=%v", removed, err)
		}
	}
}

func TestRegistryRemoveOnlySelectedScope(t *testing.T) {
	const key = "PATH"
	const bin = `C:\JDK\bin`
	for _, tc := range []struct {
		name, raw string
		expanded  bool
	}{
		{"REG_SZ", bin, false},
		{"REG_EXPAND_SZ", `%JAVA_HOME%\bin`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			r.environment["JAVA_HOME"] = `C:\JDK`
			r.environment[key] = `C:\System;` + bin + `;` + bin + `;C:\User`
			// Windows 将系统和用户 PATH 拼接后传给进程。这里模拟两段注册表原文。
			edit := func(scope, mode, stored string) {
				t.Helper()
				old := definition{raw: stored, expanded: tc.expanded, exists: true}
				c, err := parseChange(Params{"mode": mode, "value": tc.raw}, key, false)
				if err != nil {
					t.Fatal(err)
				}
				next, err := c.updated(old)
				if err != nil {
					t.Fatal(err)
				}
				items, err := r.editLivePath(c, old, scope)
				if err != nil {
					t.Fatal(err)
				}
				r.syncLive(scope, c, old, next, items, false)
			}
			edit("system", "prepend", `C:\System;`+tc.raw)
			edit("user", "remove", tc.raw+`;C:\User`)
			if got, want := r.environment[key], bin+`;C:\System;C:\User`; got != want {
				t.Fatalf("仅移除用户范围的一项后 PATH=%q，期望 %q", got, want)
			}
		})
	}
}

func TestRegistryPathAssignmentKeepsOtherScope(t *testing.T) {
	const key = "PATH"
	const system = `C:\System;C:\Windows`
	const user = `C:\User`
	const java = `C:\JDK\bin`
	const rawJava = `%JAVA_HOME%\bin`
	for _, tc := range []struct {
		name   string
		system definition
		user   definition
	}{
		{"newUserPath", definition{raw: system, exists: true}, definition{}},
		{"existingUserPath", definition{raw: system, exists: true}, definition{raw: user, exists: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			r.environment["JAVA_HOME"] = `C:\JDK`
			// 登录继承的合并值与注册表原文的大小写可能不同。
			r.environment[key] = `c:\system;c:\windows`
			if tc.user.exists {
				r.environment[key] += `;c:\user`
			}
			edit := func(scope, mode string, value any, old definition, want string) definition {
				t.Helper()
				c, err := parseChange(Params{"mode": mode, "value": value}, key, false)
				if err != nil {
					t.Fatal(err)
				}
				next, err := c.updated(old)
				if err != nil {
					t.Fatal(err)
				}
				var items []livePathItem
				if mode == "prepend" || mode == "append" {
					items, err = r.editLivePath(c, old, scope)
					if err != nil {
						t.Fatal(err)
					}
				}
				r.syncLive(scope, c, old, next, items, false)
				if got := r.environment[key]; !strings.EqualFold(got, want) {
					t.Fatalf("%s %s 后 PATH=%q，期望 %q", scope, mode, got, want)
				}
				return next
			}
			userDef := edit("user", "setExpanded", "", tc.user, system)
			if !userDef.exists || !userDef.expanded || userDef.raw != "" {
				t.Fatalf("空的用户 PATH 定义为 %#v", userDef)
			}
			userDef = edit("user", "prepend", rawJava, userDef, system+";"+java)
			systemDef := edit("system", "append", `C:\Extra`, tc.system, system+`;C:\Extra;`+java)
			systemDef = edit("system", "set", `C:\SystemNew`, systemDef, `C:\SystemNew;`+java)
			systemDef = edit("system", "set", nil, systemDef, java)
			systemDef = edit("system", "set", `C:\SystemAgain`, systemDef, `C:\SystemAgain;`+java)
			edit("user", "set", nil, userDef, systemDef.raw)
		})
	}
}
