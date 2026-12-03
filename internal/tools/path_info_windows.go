package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func pathNotFound(err error) bool {
	// Windows 还把无法连接的网络路径归为 os.ErrNotExist，此处应保留网络错误。
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func resolvePathInfo(path string, entry os.FileInfo) (string, string, error) {
	name, err := windows.UTF16PtrFromString(windowsLongPath(path))
	if err != nil {
		return "", "", err
	}
	kind := fileKind(entry.Mode())
	if entry.Mode()&os.ModeIrregular != 0 {
		// Go 1.23 将目录联接标为 ModeIrregular，其他重解析点不一定是链接。
		var data windows.Win32finddata
		h, err := windows.FindFirstFile(name, &data)
		if err != nil {
			return "", "", &os.PathError{Op: "FindFirstFile", Path: path, Err: err}
		}
		windows.FindClose(h)
		if data.Reserved0 == windows.IO_REPARSE_TAG_MOUNT_POINT {
			kind = "link"
		}
	}

	// 打开最终目标，不请求读写数据权限。句柄路径也会解析父目录中的联接。
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if kind == "link" && pathNotFound(err) {
		return kind, "", nil
	}
	if err != nil {
		return "", "", &os.PathError{Op: "CreateFile", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	real, err := finalHandlePath(h)
	if err != nil {
		return "", "", &os.PathError{Op: "GetFinalPathNameByHandle", Path: path, Err: err}
	}
	return kind, real, nil
}

func finalHandlePath(h windows.Handle) (string, error) {
	var format uint32 // VOLUME_NAME_DOS
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), format)
		if format == 0 && errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			// 没有盘符的挂载卷使用其绝对卷 GUID 路径。
			format = 1 // VOLUME_NAME_GUID
			continue
		}
		if err != nil {
			return "", err
		}
		if n >= uint32(len(buf)) {
			buf = make([]uint16, n+1)
			continue
		}
		return displayFinalPath(windows.UTF16ToString(buf[:n])), nil
	}
}

func displayFinalPath(path string) string {
	ordinary, ok := strings.CutPrefix(path, `\\?\`)
	if !ok {
		return path
	}
	if unc, ok := strings.CutPrefix(ordinary, `UNC\`); ok {
		ordinary = `\\` + unc
	}
	if !filepath.IsAbs(ordinary) {
		return path // 卷 GUID 只能按扩展路径访问。
	}
	// DOS 会裁剪结尾的点、空格，并将 CON 等保留名解释为设备。
	// 这些真实条目必须保留扩展前缀，避免随后打开同名的其他文件。
	for _, part := range strings.Split(ordinary[len(filepath.VolumeName(ordinary)):], `\`) {
		if part != "" && (!filepath.IsLocal(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ")) {
			return path
		}
	}
	return ordinary
}
