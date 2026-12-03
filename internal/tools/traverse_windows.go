package tools

import (
	"errors"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openTraverseDirectory(path string, access uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(windowsLongPath(path))
	if err != nil {
		return windows.InvalidHandle, err
	}
	// OVERLAPPED 避免隐式申请 SYNCHRONIZE，只检查指定的访问位。
	return windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
}

func localTraverseVolume(handle windows.Handle) bool {
	// 网络共享没有本机卷 GUID；服务端令牌和共享层权限均不能从本机推断。
	const volumeNameGUID = 1
	buf := make([]uint16, 256)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], uint32(len(buf)), volumeNameGUID)
		if err != nil {
			return false
		}
		if n < uint32(len(buf)) {
			return strings.HasPrefix(windows.UTF16ToString(buf[:n]), `\\?\Volume{`)
		}
		buf = make([]uint16, n+1)
	}
}

func tokenBypassesTraverse() traverseResult {
	name, err := windows.UTF16PtrFromString("SeChangeNotifyPrivilege")
	if err != nil {
		return traverseUnknown
	}
	var luid windows.LUID
	if err = windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return traverseUnknown
	}
	token := windows.GetCurrentThreadEffectiveToken()
	var size uint32
	err = windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &size)
	if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || size == 0 {
		return traverseUnknown
	}
	buf := make([]byte, size)
	if err = windows.GetTokenInformation(token, windows.TokenPrivileges, &buf[0], size, &size); err != nil {
		return traverseUnknown
	}
	privs := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
	for _, p := range privs.AllPrivileges() {
		if p.Luid == luid && p.Attributes&windows.SE_PRIVILEGE_ENABLED != 0 {
			return traverseAllowed
		}
	}
	return traverseDenied
}

func currentPathTraverse(path string) traverseResult {
	// Stat 已由系统沿路径抵达目标。目录还需检查能否继续穿过该目录。
	info, err := os.Stat(path)
	if err != nil {
		return traverseLookupError(err)
	}
	if !info.IsDir() {
		return traverseAllowed
	}
	handle, err := openTraverseDirectory(path, windows.FILE_TRAVERSE)
	if err == nil {
		windows.CloseHandle(handle)
		return traverseAllowed
	}
	if !errors.Is(err, os.ErrPermission) {
		return traverseUnknown
	}
	handle, err = openTraverseDirectory(path, 0)
	if err != nil {
		return traverseUnknown
	}
	defer windows.CloseHandle(handle)
	if !localTraverseVolume(handle) {
		return traverseUnknown
	}
	return tokenBypassesTraverse()
}

func allUsersExecuteBit(path string, info os.FileInfo) traverseResult {
	handle, err := openTraverseDirectory(path, windows.READ_CONTROL)
	if err != nil {
		return traverseUnknown
	}
	defer windows.CloseHandle(handle)
	if !localTraverseVolume(handle) {
		return traverseUnknown
	}
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return traverseUnknown
	}
	acl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && acl == nil {
		return traverseAllowed
	}
	if err != nil {
		return traverseUnknown
	}
	possibleUserGrant := false
	for i := uint16(0); i < acl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
			return traverseUnknown
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE && ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
			return traverseUnknown
		}
		if ace.Mask&(windows.FILE_TRAVERSE|windows.GENERIC_EXECUTE|windows.GENERIC_ALL) == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		everyone := sid.IsWellKnown(windows.WinWorldSid) || sid.IsWellKnown(windows.WinAuthenticatedUserSid)
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			// 穿越目录可能有特权豁免，执行文件没有这项豁免。
			if !info.IsDir() && everyone && !possibleUserGrant {
				return traverseDenied
			}
			return traverseUnknown
		}
		if everyone {
			return traverseAllowed
		}
		if !info.IsDir() && !possibleUserGrant && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			// 仅对单个账号的授权不能覆盖所有普通用户；组成员关系不确定时返回未知。
			_, _, kind, err := sid.LookupAccount("")
			possibleUserGrant = err != nil || kind != windows.SidTypeUser && kind != windows.SidTypeComputer
		}
	}
	if !info.IsDir() && !possibleUserGrant {
		return traverseDenied
	}
	return traverseUnknown
}

// Windows 的重解析和符号链接策略可能随本机、远端及账号而异。
func universallyFollowableLink(string, os.FileInfo) bool { return false }
