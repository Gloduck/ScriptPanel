package tools

import (
	"encoding/binary"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// Darwin 的 sys/unistd.h 定义了细分的 ACL 权限：目录中新增文件和子目录可分别授权。
const (
	accessRead         = 1 << 9  // _READ_OK
	accessWrite        = 1 << 10 // _WRITE_OK
	accessSearch       = 1 << 11 // _EXECUTE_OK
	accessDelete       = 1 << 12 // _DELETE_OK
	accessAddFile      = accessWrite | accessSearch
	accessAddDirectory = 1<<13 | accessSearch // _APPEND_OK | _EXECUTE_OK
)

func effectiveAccess(path string, mode uint32) error {
	return unix.Faccessat(unix.AT_FDCWD, path, mode, unix.AT_EACCESS)
}

func canReplaceProfile(path string, current os.FileInfo) (bool, error) {
	if current == nil {
		return true, nil
	}
	return allowed(path, accessDelete)
}

func canDeleteEntry(path string, _ os.FileInfo) (bool, error) {
	err := unix.Faccessat(unix.AT_FDCWD, path, accessDelete, unix.AT_EACCESS|unix.AT_SYMLINK_NOFOLLOW)
	return accessResult(path, err)
}

func allUsersExecuteBit(path string, info os.FileInfo) traverseResult {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil || fs.Flags&unix.MNT_LOCAL == 0 || fs.Flags&unix.MNT_IGNORE_OWNERSHIP != 0 {
		return traverseUnknown
	}
	if !info.IsDir() && fs.Flags&unix.MNT_NOEXEC != 0 {
		return traverseDenied
	}
	name, err := unix.BytePtrFromString(path)
	if err != nil {
		return traverseUnknown
	}
	acl, err := readMacACL(macGrantFile{fd: unix.AT_FDCWD, name: name})
	if err != nil && !errors.Is(err, unix.ENOTSUP) {
		return traverseUnknown
	}
	for pos := macACLHeader; pos < len(acl); pos += macACESize {
		entry := acl[pos : pos+macACESize]
		flags := binary.NativeEndian.Uint32(entry[16:])
		rights := binary.NativeEndian.Uint32(entry[20:])
		if flags&macInheritOnly != 0 {
			continue
		}
		// KAUTH_ACE_GENERIC_ALL 和 GENERIC_EXECUTE 可能包括 search。
		if rights&(1<<21|1<<22) != 0 {
			return traverseUnknown
		}
		if rights&macExec == 0 {
			continue
		}
		// 有关 search 的具名 ACE 需要目标账号与组身份，只有 Everyone 能直接定论。
		if [16]byte(entry[:16]) != macEveryone {
			return traverseUnknown
		}
		switch flags & 0xf {
		case macPermit:
			return traverseAllowed
		case macDeny:
			return traverseDenied
		default:
			return traverseUnknown
		}
	}
	return modeTraverse(info.Mode())
}

func universallyFollowableLink(string, os.FileInfo) bool { return true }
