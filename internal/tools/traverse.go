package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type traverseResult uint8

const (
	traverseUnknown traverseResult = iota
	traverseAllowed
	traverseDenied
)

func (result traverseResult) value() any {
	if result == traverseUnknown {
		return nil
	}
	return result == traverseAllowed
}

func traverseLookupError(err error) traverseResult {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
		return traverseDenied
	}
	return traverseUnknown
}

func traverseRoot(path string) string {
	return filepath.VolumeName(path) + string(filepath.Separator)
}

func traverseParts(path string) []string {
	return strings.FieldsFunc(filepath.ToSlash(path[len(filepath.VolumeName(path)):]), func(c rune) bool { return c == '/' })
}

func fileExecutionAccess(path, subject string, traversal traverseResult) traverseResult {
	if traversal == traverseDenied {
		return traverseDenied
	}
	if subject == "currentUser" {
		ok, err := currentFileExecute(path)
		if err != nil {
			return traverseUnknown
		}
		if !ok {
			return traverseDenied
		}
		return traversal
	}
	// 穿越检查已涵盖链接两端。执行权限取实际文件，避免把链接自己的权限当成目标权限。
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return traverseLookupError(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return traverseLookupError(err)
	}
	if !info.Mode().IsRegular() {
		return traverseDenied
	}
	if permission := allUsersExecuteBit(target, info); permission != traverseAllowed {
		return permission
	}
	return traversal
}

// 按系统查找路径的次序逐级检查。直接检查 EvalSymlinks 的结果会遗漏到达链接
// 所需的权限；提前清理链接目标中的 .. 也会跳过必须先进入的目录。
func allUsersPathTraverse(ctx context.Context, path string) traverseResult {
	current, pending := traverseRoot(path), traverseParts(path)
	// 先接受内核对悬空链接和符号链接层数限制的判断。
	if _, err := os.Stat(path); err != nil && traverseLookupError(err) == traverseDenied {
		return traverseDenied
	}
	result := traverseAllowed
	links := 0
	for {
		if ctx.Err() != nil {
			return traverseUnknown
		}
		info, err := os.Lstat(current)
		if err != nil {
			return traverseLookupError(err)
		}
		if grantLink(info) {
			if !universallyFollowableLink(current, info) {
				result = traverseUnknown
			}
			link, err := os.Readlink(current)
			if err != nil {
				return traverseUnknown
			}
			links++
			if links > 255 {
				return traverseUnknown
			}
			switch {
			case filepath.IsAbs(link):
				current = traverseRoot(link)
			case filepath.VolumeName(link) != "":
				return traverseUnknown // Windows 盘符相对路径需要对应驱动器的当前目录。
			case len(link) > 0 && os.IsPathSeparator(link[0]):
				current = traverseRoot(current)
			default:
				current = filepath.Dir(current)
			}
			pending = append(traverseParts(link), pending...)
			continue
		}
		if !info.IsDir() {
			if len(pending) > 0 {
				return traverseDenied
			}
			return result
		}
		switch allUsersExecuteBit(current, info) {
		case traverseDenied:
			return traverseDenied
		case traverseUnknown:
			result = traverseUnknown
		}
		if len(pending) == 0 {
			return result
		}
		current = filepath.Join(current, pending[0])
		pending = pending[1:]
	}
}
