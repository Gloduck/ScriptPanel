package tools

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/user"
	"slices"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const grantOpenFlag = unix.O_PATH

// linux/posix_acl.h 和 linux/posix_acl_xattr.h 的磁盘格式，小端序。
const (
	aclOwner uint16 = 1 << iota
	aclUser
	aclGroupObj
	aclGroup
	aclMask
	aclOther
)
const (
	accessACL             = "system.posix_acl_access"
	aclUndefinedID uint32 = 0xffffffff
)

type aclEntry struct {
	tag, perm uint16
	id        uint32
}

type grantTarget struct {
	to     string
	uid    uint32
	groups map[uint32]bool
}

func newGrantTarget(_ context.Context, to, name string) (*grantTarget, error) {
	t := &grantTarget{to: to}
	if to != "user" {
		return t, nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	id, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	t.uid = uint32(id)
	groups, err := u.GroupIds()
	if err != nil {
		return nil, err
	}
	t.groups = make(map[uint32]bool, len(groups))
	for _, group := range groups {
		id, err := strconv.ParseUint(group, 10, 32)
		if err != nil {
			return nil, err
		}
		t.groups[uint32(id)] = true
	}
	return t, nil
}

func (t *grantTarget) open(_ context.Context, parent *os.File, path string, _ os.FileMode, _ bool) (*os.File, bool, error) {
	file, err := openGrantFile(parent, path)
	return file, false, err
}

func (t *grantTarget) apply(_ context.Context, file *os.File, info os.FileInfo, bits os.FileMode, child bool) (bool, error) {
	// O_PATH 即使当前 mode 为 000 也能固定对象。procfs 的描述符链接指向该 inode。
	path := "/proc/self/fd/" + strconv.FormatUint(uint64(file.Fd()), 10)
	st := info.Sys().(*syscall.Stat_t)
	bits = unixGrantBits(info.Mode(), bits, child)
	if t.to == "owner" || t.to == "user" && st.Uid == t.uid {
		return grantLinuxMode(path, info, bits<<6)
	}
	acl, err := readAccessACL(path)
	if errors.Is(err, unix.EOPNOTSUPP) && t.to == "allUsers" {
		// 无 POSIX 扩展 ACL 的文件系统仍有原生的 owner/group/other 权限位。
		acl, err = nil, nil
	}
	if err != nil {
		return false, err
	}
	if acl == nil && t.to == "allUsers" {
		return grantLinuxMode(path, info, bits*0111)
	}
	if acl == nil {
		mode := uint16(info.Mode().Perm())
		acl = []aclEntry{{aclOwner, mode >> 6, aclUndefinedID}, {aclGroupObj, mode >> 3 & 7, aclUndefinedID}, {aclOther, mode & 7, aclUndefinedID}}
	}
	original := slices.Clone(acl)
	if t.to == "allUsers" {
		for i := range acl {
			acl[i].perm |= uint16(bits)
		}
	} else {
		acl = t.grantUserACL(acl, uint16(bits), st.Gid)
	}
	if slices.Equal(original, acl) {
		return false, nil
	}
	data := binary.LittleEndian.AppendUint32(nil, 2)
	for _, entry := range acl {
		data = binary.LittleEndian.AppendUint16(data, entry.tag)
		data = binary.LittleEndian.AppendUint16(data, entry.perm)
		data = binary.LittleEndian.AppendUint32(data, entry.id)
	}
	err = unix.Setxattr(path, accessACL, data, 0)
	return err == nil, err
}

func grantLinuxMode(path string, info os.FileInfo, bits os.FileMode) (bool, error) {
	if info.Mode().Perm()&bits == bits {
		return false, nil
	}
	err := os.Chmod(path, info.Mode()|bits)
	return err == nil, err
}

func readAccessACL(path string) ([]aclEntry, error) {
	// 大部分文件没有访问 ACL，仅在存在时分配其所需空间。
	size, err := unix.Getxattr(path, accessACL, nil)
	if errors.Is(err, unix.ENODATA) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data := make([]byte, size)
	size, err = unix.Getxattr(path, accessACL, data)
	if err != nil {
		return nil, err
	}
	if size < 4 || size > len(data) || size%8 != 4 || binary.LittleEndian.Uint32(data) != 2 {
		return nil, errors.New("unrecognized POSIX access ACL")
	}
	var acl []aclEntry
	for pos := 4; pos < size; pos += 8 {
		entry := aclEntry{binary.LittleEndian.Uint16(data[pos:]), binary.LittleEndian.Uint16(data[pos+2:]), binary.LittleEndian.Uint32(data[pos+4:])}
		acl = append(acl, entry)
	}
	if len(acl) < 3 || acl[0].tag != aclOwner || acl[len(acl)-1].tag != aclOther {
		return nil, errors.New("incomplete POSIX access ACL")
	}
	return acl, nil
}

func (t *grantTarget) grantUserACL(acl []aclEntry, bits uint16, gid uint32) []aclEntry {
	var groupBits, owningGroupBits uint16
	var member, groupCoversRequest bool
	var mask uint16 = 7
	userIndex, maskIndex := -1, -1
	for i, entry := range acl {
		switch entry.tag {
		case aclMask:
			mask, maskIndex = entry.perm, i
		case aclUser:
			if entry.id == t.uid {
				userIndex = i
			}
		case aclGroupObj, aclGroup:
			group := entry.id
			if entry.tag == aclGroupObj {
				group, owningGroupBits = gid, entry.perm
			}
			if t.groups[group] {
				member, groupBits = true, groupBits|entry.perm
				groupCoversRequest = groupCoversRequest || entry.perm&bits == bits
			}
		}
	}
	// 新建具名条目会取代该用户原先来自组或 other 的访问权。
	effective := acl[len(acl)-1].perm
	if member {
		effective = groupBits & mask
	}
	if userIndex >= 0 {
		effective = acl[userIndex].perm & mask
	}
	// Linux 要求同时读写时，单个匹配组条目必须能满足整次访问。
	if effective&bits == bits && (userIndex >= 0 || !member || groupCoversRequest) {
		return acl
	}
	needed := bits | effective
	if maskIndex == -1 {
		maskIndex = len(acl) - 1
		mask = owningGroupBits
		acl = slices.Insert(acl, maskIndex, aclEntry{aclMask, mask, aclUndefinedID})
	}
	// 扩大 mask 会意外释放非目标条目的隐藏权限，只清除本次即将放开的位。
	widen := needed &^ mask
	for i, entry := range acl {
		if i != userIndex && (entry.tag == aclUser || entry.tag == aclGroupObj || entry.tag == aclGroup) {
			acl[i].perm &^= widen
		}
	}
	acl[maskIndex].perm |= needed
	if userIndex >= 0 {
		acl[userIndex].perm |= needed
		return acl
	}
	i := 1
	for i < len(acl) && acl[i].tag == aclUser && acl[i].id < t.uid {
		i++
	}
	return slices.Insert(acl, i, aclEntry{aclUser, needed, t.uid})
}
