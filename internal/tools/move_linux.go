package tools

import (
	"golang.org/x/sys/unix"
	"os"
)

func atomicMove(source, dest string, overwrite bool) error {
	if overwrite {
		return os.Rename(source, dest)
	}
	return unix.Renameat2(unix.AT_FDCWD, source, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE)
}
