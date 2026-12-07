package tools

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func regLocation(scope string) (registry.Key, string) {
	if scope == "user" {
		return registry.CURRENT_USER, "Environment"
	}
	return registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
}
func registryValue(key registry.Key, name string) (definition, error) {
	raw, kind, err := key.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return definition{}, nil
	}
	if err != nil {
		return definition{}, err
	}
	return definition{raw, kind == registry.EXPAND_SZ, true}, nil
}
func readRegistryDefinition(scope, name string) (definition, error) {
	hive, path := regLocation(scope)
	key, err := registry.OpenKey(hive, path, registry.READ)
	if errors.Is(err, registry.ErrNotExist) {
		return definition{}, nil
	}
	if err != nil {
		return definition{}, err
	}
	defer key.Close()
	return registryValue(key, name)
}

func readPersistent(scope, name string) (definition, definition, error) {
	stored, err := readRegistryDefinition(scope, name)
	if err != nil || !stored.expanded {
		return stored, stored, err
	}
	visible, err := expandRegistryDefinition(scope, name, stored, initialEnvironment(), readRegistryDefinition)
	return stored, definition{raw: visible, exists: true}, err
}

func expandRegistryDefinition(scope, name string, stored definition, inherited variables, lookup func(scope, name string) (definition, error)) (string, error) {
	// 先解析相同注册表范围的依赖，再查系统范围，最后使用继承值。
	// 同名引用（例如用户 PATH 中的 %PATH%）跳过正在展开的声明。
	type reference struct{ scope, name string }
	seen := map[reference]bool{}
	resolved := map[reference]string{}
	var expand func(reference, definition) (string, error)
	expand = func(key reference, value definition) (string, error) {
		if cached, ok := resolved[key]; ok {
			return cached, nil
		}
		seen[key] = true
		defer delete(seen, key)
		env := variables{}
		for _, token := range windowsReference.FindAllString(value.raw, -1) {
			ref := referenceName(token)
			if _, ok := env[ref]; ok {
				continue
			}
			if v, ok := inherited[ref]; ok {
				env[ref] = v
			}
			for _, scope := range []string{key.scope, "system"} {
				child := reference{scope, ref}
				if seen[child] {
					continue
				}
				d, err := lookup(scope, ref)
				if scope != key.scope && errors.Is(err, os.ErrPermission) {
					break
				}
				if err != nil {
					return "", err
				}
				if d.exists {
					v := d.raw
					if d.expanded {
						v, err = expand(child, d)
						if err != nil {
							return "", err
						}
					}
					env[ref] = v
					break
				}
				if scope == "system" {
					break
				}
			}
		}
		resolved[key] = value.value(env)
		return resolved[key], nil
	}
	return expand(reference{scope, envKey(name)}, stored)
}

var (
	ktm                 = windows.NewLazySystemDLL("ktmw32.dll")
	newTransaction      = ktm.NewProc("CreateTransaction")
	commitTransaction   = ktm.NewProc("CommitTransaction")
	regCreateTransacted = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyTransactedW")
	sendSettingChange   = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
)

type profileHistory struct{}

func (r *Runtime) commitPersistent(scope string, c change, original, next definition, rollback bool) error {
	tx, _, e := newTransaction.Call(0, 0, 0, 0, 0, 0, 0)
	if windows.Handle(tx) == windows.InvalidHandle {
		return e
	}
	// 在事务内确认旧值及其注册表类型后再替换。
	defer windows.CloseHandle(windows.Handle(tx))
	hive, path := regLocation(scope)
	sub, _ := windows.UTF16PtrFromString(path)
	var key registry.Key
	status, _, _ := regCreateTransacted.Call(uintptr(hive), uintptr(unsafe.Pointer(sub)), 0, 0, 0, registry.READ|registry.WRITE, 0, uintptr(unsafe.Pointer(&key)), 0, tx, 0)
	if status != 0 {
		return windows.Errno(status)
	}
	defer key.Close()
	stored, err := registryValue(key, c.k)
	if err != nil {
		return err
	}
	if stored != original {
		return errors.New("environment configuration changed concurrently; retry the operation")
	}
	if !next.exists {
		err = key.DeleteValue(c.k)
	} else if next.expanded {
		err = key.SetExpandStringValue(c.k, next.raw)
	} else {
		err = key.SetStringValue(c.k, next.raw)
	}
	if err != nil {
		return err
	}
	if ok, _, e := commitTransaction.Call(tx); ok == 0 {
		return e
	}
	const (
		hwndBroadcast         = 0xffff
		wmSettingChange       = 0x001a
		smtoAbortIfHung       = 0x0002
		notificationTimeoutMS = 1000
	)
	env, _ := windows.UTF16PtrFromString("Environment")
	// 注册表事务已经提交。即使收件窗口超时，写入也已生效，因此忽略刷新通知的返回值。
	sendSettingChange.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(env)), smtoAbortIfHung, notificationTimeoutMS, 0)
	return nil
}
