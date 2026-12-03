//go:build linux || darwin

package tools

import (
	"errors"
	"os"
	"path/filepath"
)

func pathNotFound(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}

func resolvePathInfo(path string, entry os.FileInfo) (kind, real string, err error) {
	kind = fileKind(entry.Mode())
	real, err = filepath.EvalSymlinks(path)
	if kind == "link" && pathNotFound(err) {
		return kind, "", nil
	}
	return kind, real, err
}
