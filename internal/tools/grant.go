package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 同一进程的授权可能来自不同工作流。读、合并、写必须作为一次操作完成。
var grantMu sync.Mutex

func grantPathAccess(ctx context.Context, path string, p Params) (any, error) {
	to, err := str(p, "to")
	if err != nil {
		return nil, err
	}
	var username string
	switch to {
	case "user":
		username, err = str(p, "user")
		if err != nil || strings.TrimSpace(username) == "" {
			return nil, errors.New("user is required when to is user")
		}
	case "owner", "allUsers":
		if _, present := p["user"]; present {
			return nil, errors.New("user can only be specified when to is user")
		}
	default:
		return nil, fmt.Errorf("unknown permission target %q", to)
	}
	access, err := str(p, "access")
	if err != nil {
		return nil, err
	}
	var bits os.FileMode
	switch access {
	case "read":
		bits = 4
	case "readExecute":
		bits = 5
	case "readWrite":
		bits = 6
	case "readWriteExecute":
		bits = 7
	default:
		return nil, fmt.Errorf("unknown access permission %q", access)
	}
	recursive, err := boolParam(p, "recursive", false)
	if err != nil {
		return nil, err
	}
	target, err := newGrantTarget(ctx, to, username)
	if err != nil {
		return nil, fmt.Errorf("grant access to %s: %w", path, err)
	}
	changed, err := target.walk(ctx, nil, path, bits, recursive)
	if err != nil {
		return nil, err
	}
	return Params{"changed": changed}, nil
}

func (t *grantTarget) walk(ctx context.Context, parent *os.File, path string, bits os.FileMode, recursive bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	grantMu.Lock()
	file, changed, err := t.open(ctx, parent, path, bits, recursive)
	if err != nil {
		grantMu.Unlock()
		return false, &os.PathError{Op: "open permission target", Path: path, Err: err}
	}
	if file == nil {
		grantMu.Unlock()
		return changed, nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err == nil {
		switch {
		case grantLink(info):
		case !info.IsDir() && !info.Mode().IsRegular():
			err = errors.New("not a regular file or directory")
		default:
			var applied bool
			applied, err = t.apply(ctx, file, info, bits, parent != nil)
			changed = changed || applied
		}
	}
	grantMu.Unlock()
	if err != nil {
		return false, &os.PathError{Op: "grant access", Path: path, Err: err}
	}
	if !recursive || grantLink(info) || !info.IsDir() {
		return changed, nil
	}
	names, err := grantChildren(file)
	if err != nil {
		return false, &os.PathError{Op: "list permission targets", Path: path, Err: err}
	}
	for _, name := range names {
		childChanged, err := t.walk(ctx, file, filepath.Join(path, name), bits, true)
		if err != nil {
			return false, err
		}
		changed = changed || childChanged
	}
	return changed, nil
}
