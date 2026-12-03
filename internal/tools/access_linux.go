package tools

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	accessRead         = unix.R_OK
	accessWrite        = unix.W_OK
	accessSearch       = unix.X_OK
	accessAddFile      = unix.W_OK | unix.X_OK
	accessAddDirectory = accessAddFile
)

func effectiveAccess(path string, mode uint32) error {
	err := unix.Faccessat2(unix.AT_FDCWD, path, mode, unix.AT_EACCESS)
	// 旧内核没有 faccessat2。身份相同时让内核计算 ACL，避免仅按 mode 位推断。
	if errors.Is(err, unix.ENOSYS) && os.Getuid() == os.Geteuid() && os.Getgid() == os.Getegid() {
		return unix.Access(path, mode)
	}
	return err
}

func canReplaceProfile(path string, current os.FileInfo) (bool, error) {
	parentPath := filepath.Dir(path)
	const restricted = unix.STATX_ATTR_IMMUTABLE | unix.STATX_ATTR_APPEND
	parentOK, err := allowsRename(parentPath, 0, restricted)
	if err != nil || !parentOK || current == nil {
		return parentOK, err
	}
	targetOK, err := allowsRename(path, unix.AT_SYMLINK_NOFOLLOW, restricted|unix.STATX_ATTR_MOUNT_ROOT)
	if err != nil || !targetOK {
		return false, err
	}
	parent, err := os.Stat(parentPath)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return false, nil
		}
		return false, err
	}
	if parent.Mode()&os.ModeSticky == 0 {
		return true, nil
	}
	uid := uint32(os.Geteuid())
	if current.Sys().(*syscall.Stat_t).Uid == uid || parent.Sys().(*syscall.Stat_t).Uid == uid {
		return true, nil
	}
	// sticky 目录只有文件所有者、目录所有者或持有 CAP_FOWNER 的进程可以替换该文件。
	caps := [2]unix.CapUserData{}
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	err = unix.Capget(&header, &caps[0])
	return caps[0].Effective&(1<<unix.CAP_FOWNER) != 0, err
}

func canDeleteEntry(path string, entry os.FileInfo) (bool, error) {
	ok, err := allowed(filepath.Dir(path), accessWrite|accessSearch)
	if err != nil || !ok {
		return false, err
	}
	return canReplaceProfile(path, entry)
}

// 目录可写时，文件系统仍可通过 immutable、append-only 标志或挂载点禁止重命名。
func allowsRename(path string, flags int, forbidden uint64) (bool, error) {
	var st unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, flags, unix.STATX_BASIC_STATS, &st)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		return true, nil // 旧内核或文件系统只支持常规权限查询。
	}
	if errors.Is(err, os.ErrPermission) {
		return false, nil
	}
	if err != nil {
		return false, &os.PathError{Op: "statx", Path: path, Err: err}
	}
	return st.Attributes&st.Attributes_mask&forbidden == 0, nil
}

func allUsersExecuteBit(path string, info os.FileInfo) traverseResult {
	// 网络卷、用户态和特殊文件系统可能在 mode/本机 POSIX ACL 之外判权。
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return traverseUnknown
	}
	if !info.IsDir() && fs.Flags&unix.MS_NOEXEC != 0 {
		return traverseDenied
	}
	switch uint32(fs.Type) {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.F2FS_SUPER_MAGIC,
		unix.TMPFS_MAGIC, unix.RAMFS_MAGIC, unix.OVERLAYFS_SUPER_MAGIC, unix.SQUASHFS_MAGIC, unix.REISERFS_SUPER_MAGIC, unix.NILFS_SUPER_MAGIC:
	default:
		return traverseUnknown
	}
	acl, err := readAccessACL(path)
	if err != nil && !errors.Is(err, unix.EOPNOTSUPP) {
		return traverseUnknown
	}
	mode := modeTraverse(info.Mode())
	if len(acl) == 0 || mode == traverseDenied {
		return mode
	}
	// 扩展 ACL 下的 group 模式位只是 mask。即使 mask 允许，具名 ACL 与
	// owning group 条目自身也必须允许。部分组被限制时无法反推出普通账号的组关系。
	for _, entry := range acl {
		if entry.perm&1 == 0 {
			return traverseUnknown
		}
	}
	return traverseAllowed
}

// sticky 且全员可写的目录中，Linux protected_symlinks 可能按跟随者的 UID 拒绝解析。
func universallyFollowableLink(path string, link os.FileInfo) bool {
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return false
	}
	return parent.Mode()&os.ModeSticky == 0 || parent.Mode().Perm()&0002 == 0 ||
		parent.Sys().(*syscall.Stat_t).Uid == link.Sys().(*syscall.Stat_t).Uid
}
