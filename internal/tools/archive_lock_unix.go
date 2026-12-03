//go:build darwin || linux

package tools

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func openArchiveUpdate(path string) (*os.File, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err != nil {
		file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return file, false, nil
}
