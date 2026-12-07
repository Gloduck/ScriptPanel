//go:build linux || darwin

package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func allowed(path string, mode uint32) (bool, error) {
	return accessResult(path, effectiveAccess(path, mode))
}

func canTraverseDirectory(path string) (bool, error) {
	return allowed(path, accessSearch)
}

func currentFileExecute(path string) (bool, error) {
	return allowed(path, accessSearch)
}

func accessResult(path string, err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, unix.EROFS) {
		return false, nil
	}
	return false, &os.PathError{Op: "access", Path: path, Err: err}
}

func pathPermissions(path string, directory bool) (readable, writable, canCreateFile bool, err error) {
	readable, err = allowed(path, accessRead)
	if err != nil {
		return
	}
	if !directory {
		writable, err = allowed(path, accessWrite)
		return
	}
	canCreateFile, err = allowed(path, accessAddFile)
	if err != nil || accessAddFile == accessAddDirectory {
		return readable, canCreateFile, canCreateFile, err
	}
	writable, err = allowed(path, accessAddDirectory)
	return
}

func persistentEnvAccess(scope string) (readable, writable bool, err error) {
	path, err := profilePath(scope)
	if err != nil {
		return false, false, err
	}
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		// 写入器在真实目标旁创建临时文件。悬空链接可读作空配置，但无法提交。
		path, err = filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) {
			return true, false, nil
		}
		if err == nil {
			info, err = os.Stat(path)
		}
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		// getEnv 将尚未创建的配置读作空环境。
		readable = true
	case errors.Is(err, os.ErrPermission):
		return false, false, nil
	case err != nil:
		return false, false, err
	case !info.Mode().IsRegular():
		return false, false, fmt.Errorf("environment configuration %s is not a regular file", path)
	default:
		readable, err = allowed(path, accessRead)
		if err != nil || !readable {
			return false, false, err
		}
	}
	writable, err = canCommitProfile(path, info)
	return readable, writable, err
}

func canCommitProfile(path string, current os.FileInfo) (bool, error) {
	parent := filepath.Dir(path)
	add, err := allowed(parent, accessAddFile)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !add {
		return false, err
	}
	// 更新通过同目录 rename 提交，原文件自身不必有写权限。
	replace, err := canReplaceProfile(path, current)
	if err != nil || !replace {
		return false, err
	}
	// 没有锁文件时写入器会创建它。已有锁文件必须能以 O_RDWR 打开。
	lock := path + ".scriptpanel.lock"
	info, err := os.Stat(lock)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return true, nil
	case errors.Is(err, os.ErrPermission):
		return false, nil
	case err != nil:
		return false, err
	case !info.Mode().IsRegular():
		return false, nil
	}
	return allowed(lock, accessRead|accessWrite)
}

func currentPathTraverse(path string) traverseResult {
	// 内核在解析整个路径时已使用当前进程的有效身份检查每一级 search，
	// 包括符号链接的源与目标路径。到达普通文件不需要文件本身的执行权限。
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		err = effectiveAccess(path, accessSearch)
	}
	switch {
	case err == nil:
		return traverseAllowed
	case errors.Is(err, os.ErrPermission):
		return traverseDenied
	default:
		return traverseLookupError(err)
	}
}

func modeTraverse(mode os.FileMode) traverseResult {
	switch {
	case mode.Perm()&0111 == 0111:
		return traverseAllowed
	case mode.Perm()&0001 == 0:
		return traverseDenied
	default:
		// 已开放 other，但无法断言普通账号是否匹配受限的 owner/group。
		return traverseUnknown
	}
}
