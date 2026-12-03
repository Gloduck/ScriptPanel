package tools

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func windowsPermission(err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrPermission), errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD),
		errors.Is(err, windows.ERROR_NETWORK_ACCESS_DENIED), errors.Is(err, windows.ERROR_WRITE_PROTECT):
		return false, nil
	default:
		return false, err
	}
}

func windowsLongPath(path string) string {
	// 调用者已传入清理后的绝对路径。兼容尚未启用长路径的 Windows。
	if len(path) >= 248 && !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`) {
		if strings.HasPrefix(path, `\\`) {
			path = `\\?\UNC\` + path[2:]
		} else {
			path = `\\?\` + path
		}
	}
	return path
}

func currentFileExecute(path string) (bool, error) {
	return windowsPathAccess(path, windows.FILE_EXECUTE, windows.FILE_FLAG_OVERLAPPED)
}

func windowsPathAccess(path string, access, flags uint32) (bool, error) {
	name, err := windows.UTF16PtrFromString(windowsLongPath(path))
	if err != nil {
		return false, err
	}
	// 仅申请指定访问权，不请求删除处置或更改文件属性。
	h, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	if err != nil {
		return windowsPermission(err)
	}
	return true, windows.CloseHandle(h)
}

func pathPermissions(path string, directory bool) (readable, writable, canCreateFile bool, err error) {
	var flags uint32
	if directory {
		flags = windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	// Windows 的同一访问位在目录上表示列出目录、创建文件、创建子目录。
	readable, err = windowsPathAccess(path, windows.FILE_READ_DATA, flags)
	if err != nil {
		return
	}
	modify, err := windowsPathAccess(path, windows.FILE_WRITE_DATA, flags)
	if err != nil || !directory {
		return readable, modify, false, err
	}
	writable, err = windowsPathAccess(path, windows.FILE_APPEND_DATA, flags)
	return readable, writable, modify, err
}

func canDeleteEntry(path string, entry os.FileInfo) (bool, error) {
	access := uint32(windows.DELETE)
	if entry.Mode().IsRegular() && entry.Mode().Perm()&0200 == 0 {
		// os.Remove 删除只读文件前需要先清除其只读属性。
		access |= windows.FILE_WRITE_ATTRIBUTES
	}
	return windowsPathAccess(path, access, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
}

func canTraverseDirectory(path string) (bool, error) {
	return windowsPathAccess(path, windows.FILE_LIST_DIRECTORY, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
}

func registryPermission(hive registry.Key, path string, access uint32) (bool, error) {
	key, err := registry.OpenKey(hive, path, access)
	if err != nil {
		return windowsPermission(err)
	}
	return true, key.Close()
}

func persistentEnvAccess(scope string) (readable, writable bool, err error) {
	return registryEnvAccess(regLocation(scope))
}

func registryEnvAccess(hive registry.Key, path string) (readable, writable bool, err error) {
	// 与读取和事务提交实际请求的访问掩码一致，检查过程中不读取任何变量值。
	readable, err = registryPermission(hive, path, registry.READ)
	if errors.Is(err, os.ErrNotExist) {
		// 尚无环境键时读取返回空集。设置变量需要能在父键下创建它。
		parent := ""
		if i := strings.LastIndexByte(path, '\\'); i >= 0 {
			parent = path[:i]
		} else {
			// RegOpenKeyEx 打开预定义根键的空路径会直接返回根句柄，无法判断权限。
			user, err := windows.GetCurrentProcessToken().GetTokenUser()
			if err != nil {
				_, err = windowsPermission(err)
				return true, false, err
			}
			hive, parent = registry.USERS, user.User.Sid.String()
		}
		writable, err = registryPermission(hive, parent, registry.CREATE_SUB_KEY)
		return true, writable, err
	}
	if err != nil || !readable {
		return false, false, err
	}
	writable, err = registryPermission(hive, path, registry.READ|registry.WRITE)
	return readable, writable, err
}
