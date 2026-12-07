package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type grantTarget struct {
	sid *windows.SID // nil 时逐项取所有者。
}

func newGrantTarget(_ context.Context, to, name string) (*grantTarget, error) {
	var sid *windows.SID
	var err error
	switch to {
	case "user":
		var kind uint32
		sid, _, kind, err = windows.LookupSID("", name)
		if err == nil && kind != windows.SidTypeUser {
			return nil, fmt.Errorf("%q is not a user account", name)
		}
	case "allUsers":
		sid, err = windows.CreateWellKnownSid(windows.WinAuthenticatedUserSid)
	}
	return &grantTarget{sid}, err
}

func (t *grantTarget) open(_ context.Context, parent *os.File, path string, _ os.FileMode, _ bool) (*os.File, bool, error) {
	var h windows.Handle
	var err error
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	if parent == nil {
		var p *uint16
		p, err = windows.UTF16PtrFromString(windowsLongPath(path))
		if err == nil {
			h, err = windows.CreateFile(p, windows.MAXIMUM_ALLOWED, share, nil, windows.OPEN_EXISTING,
				windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_OVERLAPPED, 0)
		}
	} else {
		// 相对于父目录句柄打开子项，目录在遍历期间移走也不会跟随替换进来的链接。
		var name *windows.NTUnicodeString
		name, err = windows.NewNTUnicodeString(filepath.Base(path))
		if err == nil {
			attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: name}
			attrs.Length = uint32(unsafe.Sizeof(attrs))
			var status windows.IO_STATUS_BLOCK
			err = windows.NtCreateFile(&h, windows.MAXIMUM_ALLOWED, &attrs, &status, nil,
				0, share, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
		}
	}
	if err != nil {
		return nil, false, err
	}
	return os.NewFile(uintptr(h), path), false, nil
}

func grantLink(info os.FileInfo) bool {
	return info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

var reopenGrantFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

func grantChildren(file *os.File) ([]string, error) {
	// 父句柄可能在本次授权前并无列目录权限，按对象重新申请枚举所需的访问权。
	h, _, err := reopenGrantFile.Call(file.Fd(), windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if windows.Handle(h) == windows.InvalidHandle {
		return nil, err
	}
	dir := os.NewFile(h, file.Name())
	defer dir.Close()
	return dir.Readdirnames(-1)
}

func checkWindowsACLVolume(file *os.File) error {
	var flags uint32
	err := windows.GetVolumeInformationByHandle(windows.Handle(file.Fd()), nil, 0, nil, nil, &flags, nil, 0)
	if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		// 部分网络文件系统只支持按挂载路径查询卷信息。
		name, e := windows.UTF16PtrFromString(windowsLongPath(file.Name()))
		if e != nil {
			return e
		}
		path := make([]uint16, 32768)
		if err = windows.GetVolumePathName(name, &path[0], uint32(len(path))); err == nil {
			err = windows.GetVolumeInformation(&path[0], nil, 0, nil, nil, &flags, nil, 0)
		}
	}
	if err != nil {
		return err
	}
	if flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return errors.New("file system does not support persistent ACLs")
	}
	return nil
}

func (t *grantTarget) apply(_ context.Context, file *os.File, info os.FileInfo, bits os.FileMode, _ bool) (bool, error) {
	h := windows.Handle(file.Fd())
	if err := checkWindowsACLVolume(file); err != nil {
		return false, err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	acl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && acl == nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	target := t.sid
	if target == nil {
		target, _, err = sd.Owner()
		if err != nil {
			return false, err
		}
		if target == nil {
			return false, errors.New("file has no owner SID")
		}
	}
	want := windows.ACCESS_MASK(windows.FILE_GENERIC_READ)
	if bits&1 != 0 || info.IsDir() {
		want |= windows.FILE_GENERIC_EXECUTE
	}
	if bits&2 != 0 {
		want |= windows.FILE_GENERIC_WRITE
		if info.IsDir() {
			want |= 0x40 // FILE_DELETE_CHILD
		}
	}
	for i := uint16(0); i < acl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
			return false, err
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE && ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(target) && !sid.IsWellKnown(windows.WinWorldSid) {
			continue
		}
		mask := ace.Mask
		if mask&windows.GENERIC_ALL != 0 {
			mask |= 0x1ff // 所有文件专用访问位。
		}
		if mask&(windows.GENERIC_READ|windows.GENERIC_ALL) != 0 {
			mask |= windows.FILE_GENERIC_READ
		}
		if mask&(windows.GENERIC_WRITE|windows.GENERIC_ALL) != 0 {
			mask |= windows.FILE_GENERIC_WRITE
		}
		if mask&(windows.GENERIC_EXECUTE|windows.GENERIC_ALL) != 0 {
			mask |= windows.FILE_GENERIC_EXECUTE
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE && mask&want != 0 {
			return false, errors.New("an existing deny ACE conflicts with the requested access")
		}
		want &^= mask
		if want == 0 {
			return false, nil
		}
	}
	entry := windows.EXPLICIT_ACCESS{AccessPermissions: want, AccessMode: windows.GRANT_ACCESS,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(target)}}
	merged, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, acl)
	runtime.KeepAlive(target)
	if err != nil {
		return false, err
	}
	// 使用 MAXIMUM_ALLOWED 打开的句柄时，SetSecurityInfo 只写当前对象，不向子项传播原有 ACE。
	err = windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, merged, nil)
	return err == nil, err
}
