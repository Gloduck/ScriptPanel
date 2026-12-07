package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"scriptpanel/internal/engine"
)

// freezeTemp 在内容写完并成功关闭后提交，避免留下截断文件。
func freezeTemp(file *os.File, dest string, overwrite bool) error {
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return atomicMove(file.Name(), dest, overwrite)
}

func writeContent(dest string, data []byte, overwrite, requireExisting bool) error {
	meta, err := os.Stat(dest)
	if err != nil && (requireExisting || !errors.Is(err, os.ErrNotExist)) {
		return err
	}
	if meta != nil && !meta.Mode().IsRegular() {
		return fmt.Errorf("destination is not a regular file: %s", dest)
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".scriptpanel-file-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if meta != nil {
		if err = f.Chmod(meta.Mode().Perm()); err != nil {
			return err
		}
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	return freezeTemp(f, dest, overwrite)
}

func (r *Runtime) fileTool(ctx context.Context, name string, p Params) (any, error) {
	if name == "createTempDirectory" {
		parent := ""
		if _, ok := p["parent"]; ok {
			var err error
			parent, err = pathParam(p, "parent")
			if err != nil {
				return nil, err
			}
			if err = os.MkdirAll(parent, 0755); err != nil {
				return nil, err
			}
		}
		dir, err := newTemporaryDir(parent)
		if err != nil {
			return nil, err
		}
		r.temporary = append(r.temporary, dir)
		return Params{"path": dir.path}, nil
	}
	if name == "moveDirectory" {
		from, err := pathParam(p, "source")
		if err != nil {
			return nil, err
		}
		dest, err := pathParam(p, "destination")
		if err != nil {
			return nil, err
		}
		meta, err := os.Lstat(from)
		if err != nil {
			return nil, err
		}
		if !meta.IsDir() {
			return nil, fmt.Errorf("%s is not a directory", from)
		}
		return Params{"path": dest}, atomicMove(from, dest, false)
	}
	path, err := pathParam(p, "path")
	if err != nil {
		return nil, err
	}
	switch name {
	case "getPathInfo":
		return getPathInfo(path)
	case "grantPathAccess":
		return grantPathAccess(ctx, path, p)
	case "checkPathAccess":
		recursive, err := boolParam(p, "recursive", false)
		if err != nil {
			return nil, err
		}
		subject := ""
		if _, present := p["traverseFor"]; present {
			subject, err = str(p, "traverseFor")
			if err != nil {
				return nil, err
			}
			if subject != "currentUser" && subject != "allUsers" {
				return nil, fmt.Errorf("unknown traverseFor value %q", subject)
			}
		}
		result, err := checkPathAccess(ctx, path, recursive)
		if err != nil {
			return nil, err
		}
		if subject == "" {
			return result, nil
		}
		var traversal traverseResult
		if subject == "currentUser" {
			traversal = currentPathTraverse(path)
		} else {
			traversal = allUsersPathTraverse(ctx, path)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result["canTraverse"] = traversal.value()
		if result["type"] == "file" {
			result["canExecute"] = fileExecutionAccess(path, subject, traversal).value()
		}
		return result, nil
	case "createFile", "updateFile":
		overwrite, err := boolParam(p, "overwrite", false)
		if err != nil {
			return nil, err
		}
		var data []byte
		switch v := p["content"].(type) {
		case []byte:
			data = v
		case string:
			data = []byte(v)
		default:
			return nil, errors.New("file content must be text or bytes")
		}
		return Params{"path": path}, writeContent(path, data, overwrite || name == "updateFile", name == "updateFile")
	case "readFile":
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if _, ok := p["encoding"]; ok {
			label, err := str(p, "encoding")
			if err != nil {
				return nil, err
			}
			text, err := engine.DecodeText(data, label)
			return Params{"content": text}, err
		}
		return Params{"content": data}, nil
	case "deleteFile", "deleteDirectory":
		meta, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return Params{"removed": false}, nil
		}
		if err != nil {
			return nil, err
		}
		if name == "deleteDirectory" {
			if !meta.IsDir() && meta.Mode()&os.ModeSymlink == 0 {
				return nil, fmt.Errorf("%s is not a directory", path)
			}
			recursive, err := boolParam(p, "recursive", false)
			if err != nil {
				return nil, err
			}
			if meta.IsDir() && recursive {
				return Params{"removed": true}, os.RemoveAll(path)
			}
		} else if meta.IsDir() {
			return nil, fmt.Errorf("%s is a directory", path)
		}
		return Params{"removed": true}, os.Remove(path)
	case "listDirectory":
		children, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		entries := make([]any, 0, len(children))
		for _, entry := range children {
			kind := "file"
			if entry.IsDir() {
				kind = "directory"
			} else if entry.Type()&os.ModeSymlink != 0 {
				kind = "link"
			}
			entries = append(entries, Params{"name": entry.Name(), "path": filepath.Join(path, entry.Name()), "type": kind})
		}
		return Params{"entries": entries}, nil
	case "createDirectory":
		return Params{"path": path}, os.MkdirAll(path, 0755)
	default:
		return nil, fmt.Errorf("unknown file tool %s", name)
	}
}

func getPathInfo(path string) (Params, error) {
	result := Params{"exists": false, "type": nil, "absolutePath": path, "realPath": nil}
	entry, err := os.Lstat(path)
	if pathNotFound(err) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	kind, real, err := resolvePathInfo(path, entry)
	if err != nil {
		return nil, err
	}
	result["exists"], result["type"] = true, kind
	if real != "" {
		result["realPath"] = real
	}
	return result, nil
}

func checkPathAccess(ctx context.Context, path string, recursive bool) (Params, error) {
	unknown := Params{"type": nil, "readable": false, "writable": false, "canCreateFile": false, "canCreateDirectory": false, "canDelete": false}
	entry, err := os.Lstat(path)
	if errors.Is(err, os.ErrPermission) {
		return unknown, nil
	}
	if err != nil {
		return nil, err
	}
	info := entry
	if entry.Mode()&os.ModeSymlink != 0 {
		info, err = os.Stat(path)
		if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
			// 目标无法访问时，链接本身仍然可以独立删除。
			unknown["canDelete"], err = canDeleteEntry(path, entry)
			return unknown, err
		}
		if err != nil {
			return nil, err
		}
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file or directory", path)
	}
	readable, writable, canCreateFile, err := pathPermissions(path, info.IsDir())
	if err != nil {
		return nil, err
	}
	canDelete, err := canDeletePath(ctx, path, entry, recursive)
	if err != nil && !errors.Is(err, os.ErrPermission) {
		return nil, err
	}
	result := Params{"type": "file", "readable": readable, "writable": writable, "canDelete": canDelete}
	if info.IsDir() {
		result["type"] = "directory"
		result["canCreateFile"] = canCreateFile
		result["canCreateDirectory"] = writable
	}
	return result, nil
}

func canDeletePath(ctx context.Context, path string, entry os.FileInfo, recursive bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if filepath.Dir(path) == path {
		return false, nil
	}
	allowed, err := canDeleteEntry(path, entry)
	if err != nil || !allowed || !entry.IsDir() {
		return allowed, err
	}
	if recursive {
		if ok, err := canTraverseDirectory(path); err != nil || !ok {
			return false, err
		}
	}
	dir, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	current, err := dir.Stat()
	if err != nil {
		return false, err
	}
	if !os.SameFile(entry, current) {
		return false, fmt.Errorf("directory changed during inspection: %s", path)
	}
	for {
		names, err := dir.Readdirnames(64)
		if err == io.EOF {
			return true, nil
		}
		if err != nil || !recursive {
			return false, err
		}
		for _, name := range names {
			child := filepath.Join(path, name)
			info, err := os.Lstat(child)
			if err != nil {
				return false, err
			}
			// Lstat 保留链接本身的类型，不会递归进入链接指向的目录。
			if ok, err := canDeletePath(ctx, child, info, true); err != nil || !ok {
				return false, err
			}
		}
	}
}
