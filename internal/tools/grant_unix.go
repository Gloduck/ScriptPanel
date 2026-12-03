//go:build linux || darwin

package tools

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func grantLocation(parent *os.File, path string) (int, string) {
	dirfd, name := unix.AT_FDCWD, path
	if parent != nil {
		dirfd, name = int(parent.Fd()), filepath.Base(path)
	}
	return dirfd, name
}

func openGrantFile(parent *os.File, path string) (*os.File, error) {
	dirfd, name := grantLocation(parent, path)
	fd, err := unix.Openat(dirfd, name, grantOpenFlag|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func grantLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func grantChildren(file *os.File) ([]string, error) {
	fd, err := unix.Openat(int(file.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), file.Name())
	defer dir.Close()
	return dir.Readdirnames(-1)
}

func unixGrantBits(mode, bits os.FileMode, child bool) os.FileMode {
	if mode.IsDir() {
		return bits | 1
	}
	if child && mode.Perm()&0111 == 0 {
		return bits &^ 1
	}
	return bits
}
