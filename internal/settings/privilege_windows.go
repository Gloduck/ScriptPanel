package settings

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func IsProcessElevated() (bool, error) {
	// 使用进程令牌的实际提升状态，以便正确区分 UAC 提升前后的权限。
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer token.Close()
	var level, returned uint32
	err := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&level)), uint32(unsafe.Sizeof(level)), &returned)
	return level != 0, err
}
