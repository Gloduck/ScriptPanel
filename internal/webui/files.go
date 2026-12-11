package webui

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
)

// 只列出服务进程可见的文件名和目录，选择结果仍由引擎校验。
func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	dir, err := filepath.Abs(r.URL.Query().Get("path"))
	if err != nil {
		s.directoryError(w, "picker.path_inaccessible", err)
		return
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		s.directoryError(w, "picker.folder_unreadable", err)
		return
	}
	type entry struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		Directory bool   `json:"directory"`
	}
	entries := make([]entry, 0, len(list))
	for _, file := range list {
		name := filepath.Join(dir, file.Name())
		directory := file.IsDir()
		if file.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(name)
			if err != nil {
				continue
			}
			directory = info.IsDir()
			if !directory && !info.Mode().IsRegular() {
				continue
			}
		} else if !directory && !file.Type().IsRegular() {
			continue
		}
		entries = append(entries, entry{Name: file.Name(), Path: name, Directory: directory})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Directory && !entries[j].Directory })
	roots := []map[string]string{}
	for _, root := range volumeRoots() {
		roots = append(roots, map[string]string{"name": root, "path": root})
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}
	reply(w, map[string]any{"path": dir, "parent": parent, "roots": roots, "entries": entries})
}

// 服务端日志保留系统错误和调用栈；用户输入的目录名可能包含敏感信息。
func (s *Server) directoryError(w http.ResponseWriter, key string, err error) {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	s.log.Logf(logging.Warn, "Could not access the selected directory: %s", engine.DiagnosticLogText(engine.TraceError(err)))
	s.problem(w, http.StatusBadRequest, key)
}
