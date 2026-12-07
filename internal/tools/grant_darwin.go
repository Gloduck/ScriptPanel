package tools

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const grantOpenFlag = unix.O_EVTONLY | unix.O_NONBLOCK

type grantTarget struct {
	to      string
	account *user.User
	uuids   map[string][16]byte
}

func newGrantTarget(_ context.Context, to, name string) (*grantTarget, error) {
	t := &grantTarget{to: to, uuids: make(map[string][16]byte)}
	if to == "user" {
		var err error
		t.account, err = user.Lookup(name)
		if err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (t *grantTarget) uuid(ctx context.Context, uid string) ([16]byte, error) {
	if guid, ok := t.uuids[uid]; ok {
		return guid, nil
	}
	var guid [16]byte
	out, err := exec.CommandContext(ctx, "/usr/bin/dsmemberutil", "getuuid", "-u", uid).Output()
	if err != nil {
		return guid, fmt.Errorf("look up UUID for UID %s: %w", uid, err)
	}
	decoded, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(string(out)), "-", ""))
	if err != nil || len(decoded) != len(guid) {
		return guid, fmt.Errorf("unrecognized UUID for UID %s", uid)
	}
	copy(guid[:], decoded)
	t.uuids[uid] = guid
	return guid, nil
}

// sys/kauth.h 的 kauth_filesec 包含 44 字节头部，之后是最多 128 个 kauth_ace。
const (
	macACLHeader   = 44
	macACESize     = 24
	macACLMagic    = 0x012cc16d
	macPermit      = 1
	macDeny        = 2
	macInheritOnly = 1 << 8
	macRead        = 1 << 1
	macWrite       = 1 << 2
	macExec        = 1 << 3
	macAppend      = 1 << 5
	macDeleteChild = 1 << 6
)

var macEveryone = [16]byte{0xab, 0xcd, 0xef, 0xab, 0xcd, 0xef, 0xab, 0xcd, 0xef, 0xab, 0xcd, 0xef, 0, 0, 0, 12}

// 常规授权固定在已打开的对象上。mode 000 可能连 O_EVTONLY 也无法打开，
// 此时相对于父目录句柄操作元数据，并禁止跟随最后一个路径分量的链接。
type macGrantFile struct {
	fd   int
	name *byte
}

func (f macGrantFile) aclAttr(write bool, data []byte) error {
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	var errno syscall.Errno
	if f.name == nil {
		call := uintptr(unix.SYS_FGETATTRLIST)
		if write {
			call = unix.SYS_FSETATTRLIST
		}
		_, _, errno = syscall.Syscall6(call, uintptr(f.fd), uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, 0)
	} else {
		call := uintptr(unix.SYS_GETATTRLISTAT)
		if write {
			call = unix.SYS_SETATTRLISTAT
		}
		_, _, errno = syscall.Syscall6(call, uintptr(f.fd), uintptr(unsafe.Pointer(f.name)), uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), unix.FSOPT_NOFOLLOW)
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func (t *grantTarget) open(ctx context.Context, parent *os.File, path string, bits os.FileMode, recursive bool) (*os.File, bool, error) {
	file, err := openGrantFile(parent, path)
	if !errors.Is(err, unix.EACCES) {
		return file, false, err
	}
	dirfd, name := grantLocation(parent, path)
	var st unix.Stat_t
	if err = unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, false, err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return nil, false, nil
	case unix.S_IFDIR, unix.S_IFREG:
	default:
		return nil, false, errors.New("not a regular file or directory")
	}
	ptr, err := unix.BytePtrFromString(name)
	if err != nil {
		return nil, false, err
	}
	changed, err := t.applyMac(ctx, macGrantFile{fd: dirfd, name: ptr}, st.Uid, st.Mode, bits, parent != nil)
	if err != nil || !recursive || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, changed, err
	}
	file, err = openGrantFile(parent, path)
	return file, changed, err
}

func readMacACL(file macGrantFile) ([]byte, error) {
	buf := make([]byte, 12+macACLHeader+128*macACESize)
	if err := file.aclAttr(false, buf); err != nil {
		return nil, err
	}
	// 返回缓冲区在 attrreference_t 前还有四字节的总长度。
	length := int(binary.NativeEndian.Uint32(buf))
	start := 4 + int(binary.NativeEndian.Uint32(buf[4:]))
	size := int(binary.NativeEndian.Uint32(buf[8:]))
	if size == 0 && length >= 12 {
		return nil, nil
	}
	if length > len(buf) || start < 12 || size < macACLHeader || start+size > length {
		return nil, errors.New("invalid macOS access ACL")
	}
	acl := buf[start : start+size]
	count := binary.NativeEndian.Uint32(acl[36:])
	if binary.NativeEndian.Uint32(acl) == macACLMagic && count == 0xffffffff && size == macACLHeader {
		return nil, nil
	} // KAUTH_FILESEC_NOACL
	if binary.NativeEndian.Uint32(acl) != macACLMagic || size != macACLHeader+int(count)*macACESize {
		return nil, errors.New("unrecognized macOS access ACL")
	}
	return acl, nil
}

func (t *grantTarget) apply(ctx context.Context, file *os.File, info os.FileInfo, bits os.FileMode, child bool) (bool, error) {
	st := info.Sys().(*syscall.Stat_t)
	return t.applyMac(ctx, macGrantFile{fd: int(file.Fd())}, st.Uid, st.Mode, bits, child)
}

func (t *grantTarget) applyMac(ctx context.Context, file macGrantFile, ownerUID uint32, rawMode uint16, bits os.FileMode, child bool) (bool, error) {
	mode := os.FileMode(rawMode & 0777)
	if rawMode&unix.S_IFMT == unix.S_IFDIR {
		mode |= os.ModeDir
	}
	bits = unixGrantBits(mode, bits, child)
	uid := strconv.FormatUint(uint64(ownerUID), 10)
	owner := t.to == "owner" || t.account != nil && t.account.Uid == uid
	modeGrant := owner || t.to == "allUsers"
	acl, err := readMacACL(file)
	if err != nil && !(modeGrant && errors.Is(err, unix.ENOTSUP)) {
		return false, err
	}
	want := uint32(macRead)
	if bits&1 != 0 {
		want |= macExec
	}
	if bits&2 != 0 {
		want |= macWrite | macAppend
		if mode.IsDir() {
			want |= macDeleteChild
		}
	}
	// owner/allUsers 的授予写入权限位。若有扩展 ACL，先检查对该对象生效的拒绝条目。
	target := macEveryone
	if !modeGrant || owner && len(acl) > macACLHeader {
		if t.account != nil {
			uid = t.account.Uid
		}
		target, err = t.uuid(ctx, uid)
		if err != nil {
			return false, err
		}
	}
	missing := want
	for pos := macACLHeader; pos < len(acl); pos += macACESize {
		entry := acl[pos : pos+macACESize]
		guid := [16]byte(entry[:16])
		flags := binary.NativeEndian.Uint32(entry[16:])
		rights := binary.NativeEndian.Uint32(entry[20:])
		if flags&macInheritOnly != 0 {
			continue
		}
		if guid != target && guid != macEveryone {
			continue
		}
		switch flags & 0xf {
		case macDeny:
			if rights&missing != 0 {
				return false, errors.New("an existing deny ACE conflicts with the requested access")
			}
		case macPermit:
			missing &^= rights
		}
	}
	if modeGrant {
		if owner {
			bits <<= 6
		} else {
			bits *= 0111
		}
		if mode.Perm()&bits == bits {
			return false, nil
		}
		permissions := uint32(rawMode&07777) | uint32(bits)
		if file.name == nil {
			err = unix.Fchmod(file.fd, permissions)
		} else {
			err = unix.Fchmodat(file.fd, unix.BytePtrToString(file.name), permissions, unix.AT_SYMLINK_NOFOLLOW)
		}
		return err == nil, err
	}
	if missing == 0 {
		return false, nil
	}
	if acl == nil {
		acl = make([]byte, macACLHeader)
		binary.NativeEndian.PutUint32(acl, macACLMagic)
	}
	// 仅增加针对当前对象的 allow，保留既有 ACE 的顺序和继承标志。
	acl = append(acl, target[:]...)
	acl = binary.NativeEndian.AppendUint32(acl, macPermit)
	acl = binary.NativeEndian.AppendUint32(acl, missing)
	binary.NativeEndian.PutUint32(acl[36:], uint32((len(acl)-macACLHeader)/macACESize))
	data := binary.NativeEndian.AppendUint32(nil, 8)
	data = binary.NativeEndian.AppendUint32(data, uint32(len(acl)))
	data = append(data, acl...)
	err = file.aclAttr(true, data)
	return err == nil, err
}
