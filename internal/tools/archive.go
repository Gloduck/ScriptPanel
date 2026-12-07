package tools

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"scriptpanel/internal/engine"
)

type archiveFormat int

const (
	plainTar archiveFormat = iota
	gzipTar
	zipFile
)

func formatOf(name string) (archiveFormat, error) {
	name = strings.ToLower(name)
	switch {
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		return gzipTar, nil
	case strings.HasSuffix(name, ".tar"):
		return plainTar, nil
	case strings.HasSuffix(name, ".zip"):
		return zipFile, nil
	default:
		return 0, fmt.Errorf("unsupported archive format %q", name)
	}
}

func paramText(p map[string]any, key string) (string, error) {
	s, ok := p[key].(string)
	if !ok || s == "" {
		return "", fmt.Errorf("%s must be a non-empty string", key)
	}
	return s, nil
}

type checkedReader struct {
	ctx context.Context
	r   io.Reader
}

func (r checkedReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

// 条目名使用统一的斜杠语法；链接可含 ..，展开时再逐段检查边界。
func archiveName(s string, link bool) (string, error) {
	if s == "" || strings.HasPrefix(s, "/") || strings.ContainsAny(s, "\\:\x00") {
		return "", fmt.Errorf("invalid archive path %q", s)
	}
	var parts []string
	for _, part := range strings.Split(s, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			if !link {
				return "", fmt.Errorf("archive path escapes the destination: %q", s)
			}
		default:
			if _, err := filepath.Localize(part); err != nil {
				return "", fmt.Errorf("invalid path segment %q: %w", part, err)
			}
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "/"), nil
}

const (
	archiveRegular = "file"
	archiveDir     = "directory"
	archiveSym     = "link"
	archiveHard    = "hardlink"
	archiveOther   = "other"
)

type archiveEntry struct {
	name, kind, target string
	mode               fs.FileMode
	size               int64
	zip                *zip.File
	tar                *tar.Header
}

func fileKind(mode fs.FileMode) string {
	switch {
	case mode.IsRegular():
		return archiveRegular
	case mode.IsDir():
		return archiveDir
	case mode&fs.ModeSymlink != 0:
		return archiveSym
	default:
		return archiveOther
	}
}
func tarKind(t byte) string {
	switch t {
	case tar.TypeReg, tar.TypeRegA, tar.TypeGNUSparse, tar.TypeCont:
		return archiveRegular
	case tar.TypeDir:
		return archiveDir
	case tar.TypeSymlink:
		return archiveSym
	case tar.TypeLink:
		return archiveHard
	default:
		return archiveOther
	}
}

type archiveVisit func(archiveEntry, func() (io.ReadCloser, error)) error

func visitArchive(ctx context.Context, source *os.File, format archiveFormat, setComment func(string) error, each archiveVisit) error {
	if format == zipFile {
		info, err := source.Stat()
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(source, info.Size())
		if err != nil {
			return err
		}
		if setComment != nil {
			if err = setComment(zr.Comment); err != nil {
				return err
			}
		}
		for _, f := range zr.File {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := each(archiveEntry{name: f.Name, kind: fileKind(f.Mode()), mode: f.Mode(), size: int64(f.UncompressedSize64), zip: f}, f.Open); err != nil {
				return err
			}
		}
		return nil
	}
	var reader io.Reader = checkedReader{ctx, source}
	if format == gzipTar {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return err
		}
		defer gz.Close()
		reader = gz
	}
	tr := tar.NewReader(reader)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := each(archiveEntry{name: h.Name, kind: tarKind(h.Typeflag), target: h.Linkname, mode: h.FileInfo().Mode(), size: h.Size, tar: h}, func() (io.ReadCloser, error) { return io.NopCloser(tr), nil }); err != nil {
			return err
		}
	}
	// 读完整个压缩成员以验证位于 TAR 结束块之后的 gzip CRC。
	if format == gzipTar {
		_, err := io.Copy(io.Discard, reader)
		return err
	}
	return nil
}

type archiveSource struct {
	name, path string
	info       fs.FileInfo
}

func sourcesFor(p map[string]any) ([]archiveSource, error) {
	entries, ok := p["entries"].([]any)
	if !ok {
		return nil, fmt.Errorf("entries must be an array")
	}
	var files []archiveSource
	used := map[string]bool{}
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		if !ok {
			return nil, errors.New("each entry must be a map")
		}
		source, err := paramText(item, "source")
		if err != nil {
			return nil, err
		}
		raw, err := paramText(item, "name")
		if err != nil {
			return nil, err
		}
		base, err := archiveName(raw, false)
		if err != nil {
			return nil, err
		}
		if base == "" {
			return nil, errors.New("entry name must not be empty")
		}
		err = filepath.WalkDir(source, func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(source, file)
			if err != nil {
				return err
			}
			name, err := archiveName(path.Join(base, filepath.ToSlash(rel)), false)
			if err != nil {
				return err
			}
			if used[name] {
				return fmt.Errorf("duplicate archive entry %q", name)
			}
			used[name] = true
			info, err := d.Info()
			if err != nil {
				return err
			}
			if fileKind(info.Mode()) == archiveOther {
				return fmt.Errorf("cannot archive special file %q", file)
			}
			files = append(files, archiveSource{name, file, info})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

type archiveOutput struct {
	zipped     *zip.Writer
	tarred     *tar.Writer
	compressed *gzip.Writer
}

func startArchive(out io.Writer, format archiveFormat) *archiveOutput {
	a := &archiveOutput{}
	if format == zipFile {
		a.zipped = zip.NewWriter(out)
		return a
	}
	if format == gzipTar {
		a.compressed = gzip.NewWriter(out)
		out = a.compressed
	}
	a.tarred = tar.NewWriter(out)
	return a
}
func (a *archiveOutput) close() error {
	if a.zipped != nil {
		return a.zipped.Close()
	}
	if err := a.tarred.Close(); err != nil {
		return err
	}
	if a.compressed != nil {
		return a.compressed.Close()
	}
	return nil
}
func (a *archiveOutput) copy(ctx context.Context, e archiveEntry, open func() (io.ReadCloser, error)) error {
	if a.zipped != nil {
		return a.zipped.Copy(e.zip)
	}
	h := *e.tar
	if h.Typeflag == tar.TypeGNUSparse {
		h.Typeflag = tar.TypeReg
		h.Format = tar.FormatPAX
	}
	if err := a.tarred.WriteHeader(&h); err != nil {
		return err
	}
	body, err := open()
	if err != nil {
		return err
	}
	defer body.Close()
	_, err = io.Copy(a.tarred, checkedReader{ctx, body})
	return err
}
func (a *archiveOutput) add(ctx context.Context, s archiveSource) error {
	var link string
	if s.info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(s.path)
		if err != nil {
			return err
		}
		link = filepath.ToSlash(target)
	}
	var w io.Writer
	if a.zipped != nil {
		h, err := zip.FileInfoHeader(s.info)
		if err != nil {
			return err
		}
		h.Name = s.name
		if s.info.IsDir() {
			h.Name += "/"
		} else if s.info.Mode().IsRegular() {
			h.Method = zip.Deflate
		}
		w, err = a.zipped.CreateHeader(h)
		if err != nil {
			return err
		}
		if link != "" {
			_, err = io.WriteString(w, link)
			return err
		}
	} else {
		h, err := tar.FileInfoHeader(s.info, link)
		if err != nil {
			return err
		}
		h.Name = s.name
		if err = a.tarred.WriteHeader(h); err != nil {
			return err
		}
		w = a.tarred
	}
	if !s.info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, checkedReader{ctx, f})
	return err
}

func validateTree(kinds map[string]string) error {
	for name := range kinds {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if k, ok := kinds[parent]; ok && k != archiveDir {
				return fmt.Errorf("archive parent path is not a directory: %q", parent)
			}
		}
	}
	return nil
}

// 在旧归档本身加锁。若等锁期间已有提交，重新打开目标以读取最新版本。
func lockCurrentArchive(ctx context.Context, path string) (*os.File, fs.FileInfo, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		file, busy, err := openArchiveUpdate(path)
		if err != nil {
			return nil, nil, err
		}
		if !busy {
			info, e := file.Stat()
			if e != nil {
				file.Close()
				return nil, nil, e
			}
			current, e := os.Stat(path)
			if e != nil {
				file.Close()
				return nil, nil, e
			}
			if os.SameFile(info, current) {
				return file, info, nil
			}
			file.Close()
			continue
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func editArchive(ctx context.Context, tool, file string, format archiveFormat, p map[string]any) (any, error) {
	create, removing := tool == "createArchive", tool == "removeArchiveEntries"
	overwrite, err := boolParam(p, "overwrite", false)
	if err != nil {
		return nil, err
	}
	var additions []archiveSource
	remove := map[string]bool{}
	removed := []any{}
	if removing {
		names, ok := p["names"].([]any)
		if !ok {
			return nil, errors.New("names must be an array")
		}
		for _, v := range names {
			s, ok := v.(string)
			if !ok {
				return nil, errors.New("each name must be a string")
			}
			remove[s] = true
		}
	} else {
		additions, err = sourcesFor(p)
		if err != nil {
			return nil, err
		}
	}
	requested := file
	var old *os.File
	var existing fs.FileInfo
	if create {
		if _, err = os.Lstat(file); err == nil {
			return nil, fmt.Errorf("destination archive already exists: %q", file)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	} else {
		file, err = filepath.EvalSymlinks(file)
		if err != nil {
			return nil, err
		}
		old, existing, err = lockCurrentArchive(ctx, file)
		if err != nil {
			return nil, err
		}
		defer old.Close()
	}
	if removing {
		found := errors.New("matched")
		scanErr := visitArchive(ctx, old, format, nil, func(e archiveEntry, _ func() (io.ReadCloser, error)) error {
			if remove[e.name] {
				return found
			}
			return nil
		})
		if scanErr == nil {
			return map[string]any{"removed": removed}, nil
		}
		if !errors.Is(scanErr, found) {
			return nil, scanErr
		}
		if _, err = old.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".scriptpanel-archive-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	dst := startArchive(tmp, format)
	kinds := map[string]string{}
	for _, s := range additions {
		kinds[s.name] = fileKind(s.info.Mode())
	}
	newKinds := map[string]string{}
	for k, v := range kinds {
		newKinds[k] = v
	}
	if old != nil {
		var setComment func(string) error
		if dst.zipped != nil {
			setComment = dst.zipped.SetComment
		}
		err = visitArchive(ctx, old, format, setComment, func(e archiveEntry, open func() (io.ReadCloser, error)) error {
			if remove[e.name] {
				removed = append(removed, e.name)
				return nil
			}
			key, err := archiveName(e.name, false)
			if err != nil {
				return err
			}
			if kind, found := newKinds[key]; found {
				if kind == archiveDir && e.kind == archiveDir {
					return nil
				}
				if !overwrite || kind == archiveDir || e.kind == archiveDir {
					return fmt.Errorf("archive entry already exists: %q", e.name)
				}
				return nil
			}
			kinds[key] = e.kind
			return dst.copy(ctx, e, open)
		})
		if err != nil {
			return nil, err
		}
	}
	if err = validateTree(kinds); err != nil {
		return nil, err
	}
	for _, s := range additions {
		if err = dst.add(ctx, s); err != nil {
			return nil, err
		}
	}
	if err = dst.close(); err != nil {
		return nil, err
	}
	if !create {
		if err = tmp.Chmod(existing.Mode().Perm()); err != nil {
			return nil, err
		}
	}
	if err = tmp.Sync(); err != nil {
		return nil, err
	}
	if err = tmp.Close(); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if create {
		err = atomicMove(tmp.Name(), file, false)
	} else {
		latest, e := os.Lstat(file)
		if e != nil {
			return nil, e
		}
		if !os.SameFile(existing, latest) || existing.Size() != latest.Size() || !existing.ModTime().Equal(latest.ModTime()) {
			return nil, errors.New("archive changed during editing")
		}
		err = atomicMove(tmp.Name(), file, true)
	}
	if err != nil {
		return nil, err
	}
	if removing {
		return map[string]any{"removed": removed}, nil
	}
	return map[string]any{"path": requested}, nil
}

type extractNode struct {
	kind, target, data string
	mode               fs.FileMode
	explicit           bool
}

func spoolNodes(ctx context.Context, src *os.File, format archiveFormat, stage string) (map[string]extractNode, error) {
	nodes := map[string]extractNode{}
	err := visitArchive(ctx, src, format, nil, func(e archiveEntry, open func() (io.ReadCloser, error)) error {
		name, err := archiveName(e.name, false)
		if err != nil {
			return err
		}
		if name == "" {
			if e.kind != archiveDir {
				return errors.New("archive root must be a directory")
			}
			return nil
		}
		if prev, ok := nodes[name]; ok && (prev.kind != archiveDir || e.kind != archiveDir) {
			return fmt.Errorf("duplicate entry %q", name)
		}
		n := extractNode{kind: e.kind, mode: e.mode, explicit: true}
		switch e.kind {
		case archiveRegular:
			body, err := open()
			if err != nil {
				return err
			}
			defer body.Close()
			n.data = filepath.Join(stage, fmt.Sprint(len(nodes)))
			dst, err := os.OpenFile(n.data, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			count, err := io.Copy(dst, checkedReader{ctx, body})
			closeErr := dst.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			if count != e.size {
				return io.ErrUnexpectedEOF
			}
		case archiveHard, archiveSym:
			target := e.target
			if e.zip != nil {
				body, err := open()
				if err != nil {
					return err
				}
				defer body.Close()
				data, err := io.ReadAll(io.LimitReader(body, 65537))
				if err != nil {
					return err
				}
				if len(data) > 65536 {
					return errors.New("link target is too long")
				}
				target = string(data)
			}
			n.target, err = archiveName(target, e.kind == archiveSym)
			if err != nil {
				return err
			}
			if n.target == "" {
				n.target = "."
			}
		case archiveDir:
		default:
			return fmt.Errorf("cannot extract special entry %q", e.name)
		}
		nodes[name] = n
		return nil
	})
	return nodes, err
}

func extractTree(nodes map[string]extractNode, strip bool) (map[string]extractNode, error) {
	top := ""
	multiple := false
	for name := range nodes {
		root, _, _ := strings.Cut(name, "/")
		if top == "" {
			top = root
		} else if root != top {
			multiple = true
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if n, ok := nodes[parent]; ok {
				if n.kind != archiveDir {
					return nil, fmt.Errorf("archive parent path is not a directory: %q", parent)
				}
				break
			}
			nodes[parent] = extractNode{kind: archiveDir}
		}
	}
	if !strip || multiple || nodes[top].kind != archiveDir {
		return nodes, nil
	}
	out := map[string]extractNode{}
	for name, node := range nodes {
		if name == top {
			continue
		}
		if node.kind == archiveHard {
			target, ok := strings.CutPrefix(node.target, top+"/")
			if !ok {
				return nil, fmt.Errorf("hard link target escapes the top-level directory: %q", node.target)
			}
			node.target = target
		}
		out[strings.TrimPrefix(name, top+"/")] = node
	}
	return out, nil
}

func diskPath(root, name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
func lookupEntry(nodes map[string]extractNode, root, name string) (extractNode, error) {
	if name == "." || name == "" {
		return extractNode{kind: archiveDir}, nil
	}
	if n, ok := nodes[name]; ok {
		return n, nil
	}
	src := diskPath(root, name)
	info, err := os.Lstat(src)
	if err != nil {
		return extractNode{}, err
	}
	n := extractNode{kind: fileKind(info.Mode())}
	if n.kind == archiveSym {
		target, err := os.Readlink(src)
		if err != nil {
			return n, err
		}
		n.target = filepath.ToSlash(target)
	}
	return n, nil
}

// 逐段解析，包括符号链接后面的 ..，避免先清理路径改变实际指向。
func resolveTarget(nodes map[string]extractNode, root, base, target string, hops *int) (string, error) {
	for _, part := range strings.Split(target, "/") {
		dir, err := lookupEntry(nodes, root, base)
		if err != nil {
			return "", err
		}
		if dir.kind != archiveDir {
			return "", fmt.Errorf("link traverses a non-directory: %q", base)
		}
		switch part {
		case "", ".":
			continue
		case "..":
			if base == "." || base == "" {
				return "", errors.New("link escapes the destination directory")
			}
			base = path.Dir(base)
		default:
			base = path.Join(base, part)
			node, err := lookupEntry(nodes, root, base)
			if err != nil {
				return "", err
			}
			if node.kind == archiveSym || node.kind == archiveHard {
				*hops++
				if *hops > 40 {
					return "", fmt.Errorf("link cycle or too many links at %q", base)
				}
				next := node.target
				if filepath.IsAbs(filepath.FromSlash(next)) {
					rel, err := filepath.Rel(root, filepath.FromSlash(next))
					if err != nil || !filepath.IsLocal(rel) {
						return "", errors.New("link escapes the destination directory")
					}
					base = "."
					next = filepath.ToSlash(rel)
				} else if node.kind == archiveSym {
					base = path.Dir(base)
				} else {
					base = "."
				}
				base, err = resolveTarget(nodes, root, base, next, hops)
				if err != nil {
					return "", err
				}
			}
		}
	}
	return base, nil
}

func publishRegular(ctx context.Context, node extractNode, dest string, overwrite bool, journal *extractionJournal) error {
	f, err := os.Open(node.data)
	if err != nil {
		return err
	}
	defer f.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".scriptpanel-extract-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = io.Copy(tmp, checkedReader{ctx, f}); err != nil {
		return err
	}
	if err = tmp.Chmod(node.mode.Perm()); err != nil {
		return err
	}
	var identity fs.FileInfo
	if journal != nil {
		// 在发布前从文件句柄取身份，发布失败时无需登记。
		identity, err = tmp.Stat()
		if err != nil {
			return err
		}
	}
	if err = freezeTemp(tmp, dest, overwrite); err != nil {
		return err
	}
	return journal.record(dest, identity)
}

// 只记录本次成功创建的条目。按树保存身份，父目录被替换时跳过整棵子树。
type extractedEntry struct {
	path     string
	identity fs.FileInfo
	children []*extractedEntry
}

type extractionJournal struct {
	root    *extractedEntry
	entries map[string]*extractedEntry
}

func newExtractionJournal(dest string) (*extractionJournal, error) {
	info, err := os.Lstat(dest)
	if err != nil {
		return nil, err
	}
	if info.Mode().Type() != os.ModeDir {
		return nil, fmt.Errorf("destination is not a regular directory: %q", dest)
	}
	real, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return nil, err
	}
	dir, err := os.Open(real)
	if err != nil {
		return nil, err
	}
	identity, err := dir.Stat()
	if err == nil {
		_, err = dir.Readdirnames(1)
		if err == nil {
			err = fmt.Errorf("destination directory is not empty: %q", dest)
		} else if errors.Is(err, io.EOF) {
			err = nil
		}
	}
	dir.Close()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, identity) {
		return nil, fmt.Errorf("destination directory changed: %q", dest)
	}
	root := &extractedEntry{path: real, identity: identity}
	return &extractionJournal{root, map[string]*extractedEntry{real: root}}, nil
}

func (j *extractionJournal) record(name string, info fs.FileInfo) error {
	if j == nil {
		return nil
	}
	if info == nil {
		var err error
		info, err = os.Lstat(name)
		if err != nil {
			return err
		}
		// Windows 的 Lstat 会延迟读取文件标识，必须在路径仍属于本次解压时取到它。
		if !os.SameFile(info, info) {
			return fmt.Errorf("cannot verify the identity of the created entry %q", name)
		}
	}
	entry := &extractedEntry{path: name, identity: info}
	parent := j.entries[filepath.Dir(name)]
	parent.children = append(parent.children, entry)
	j.entries[name] = entry
	return nil
}

func (j *extractionJournal) check(name string) error {
	if j == nil {
		return nil
	}
	for {
		entry := j.entries[name]
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if entry == nil || !os.SameFile(info, entry.identity) {
			return fmt.Errorf("destination entry changed during extraction: %q", name)
		}
		if entry == j.root {
			return nil
		}
		name = filepath.Dir(name)
	}
}

func (entry *extractedEntry) undo(keepRoot bool) error {
	info, err := os.Lstat(entry.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !os.SameFile(info, entry.identity) {
		return err
	}
	// 归档可包含只读目录，先恢复遍历和删除子条目所需的权限。
	mode := info.Mode().Perm()
	widen := !keepRoot && len(entry.children) > 0 && mode&0300 != 0300
	if widen {
		if err := os.Chmod(entry.path, mode|0300); err != nil {
			return err
		}
	}
	var failures []error
	for i := len(entry.children) - 1; i >= 0; i-- {
		if err := entry.children[i].undo(false); err != nil {
			failures = append(failures, err)
		}
	}
	if !keepRoot {
		err := os.Remove(entry.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			// 已有外部新增的文件时保留目录，并还原其权限。
			if !info.IsDir() || !errors.Is(err, os.ErrExist) {
				failures = append(failures, err)
			}
			if widen {
				failures = append(failures, os.Chmod(entry.path, mode))
			}
		}
	}
	return errors.Join(failures...)
}

func extractTo(ctx context.Context, src *os.File, format archiveFormat, p map[string]any) (result any, err error) {
	destKey := "destination"
	_, empty := p["emptyDestination"]
	if empty {
		if _, hasDest := p["destination"]; hasDest {
			return nil, errors.New("destination and emptyDestination are mutually exclusive")
		}
		destKey = "emptyDestination"
	}
	dest, err := paramText(p, destKey)
	if err != nil {
		return nil, err
	}
	overwrite, err := boolParam(p, "overwrite", false)
	if err != nil {
		return nil, err
	}
	if empty && overwrite {
		return nil, errors.New("overwrite cannot be true with emptyDestination")
	}
	strip, err := boolParam(p, "stripRoot", false)
	if err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp("", "scriptpanel-archive-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	nodes, err := spoolNodes(ctx, src, format, stage)
	if err != nil {
		return nil, err
	}
	nodes, err = extractTree(nodes, strip)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(dest)
	if err != nil {
		return nil, err
	}
	var journal *extractionJournal
	var root string
	if empty {
		journal, err = newExtractionJournal(abs)
		if err != nil {
			return nil, err
		}
		root = journal.root.path
		undo := func() error { return journal.root.undo(true) }
		defer func() {
			if err != nil {
				if cleanupErr := undo(); cleanupErr != nil {
					err = errors.Join(err, cleanupErr)
				}
			} else {
				engine.OnStepRollback(ctx, undo)
			}
		}()
	} else {
		if err = os.MkdirAll(dest, 0755); err != nil {
			return nil, err
		}
		root, err = filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(nodes))
	for name := range nodes {
		names = append(names, name)
	}
	sort.Strings(names)
	type linkPlan struct {
		name, target string
		hops         int
	}
	var links []linkPlan
	for _, name := range names {
		node := nodes[name]
		destination := diskPath(root, name)
		info, err := os.Lstat(destination)
		if err == nil {
			if empty || node.kind == archiveDir && !info.IsDir() || node.kind != archiveDir && (!overwrite || info.IsDir()) {
				return nil, fmt.Errorf("destination already exists: %q", destination)
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if node.kind == archiveSym || node.kind == archiveHard {
			base := "."
			if node.kind == archiveSym {
				base = path.Dir(name)
			}
			hops := 0
			target, err := resolveTarget(nodes, root, base, node.target, &hops)
			if err != nil {
				return nil, fmt.Errorf("invalid link %q: %w", name, err)
			}
			n, err := lookupEntry(nodes, root, target)
			if err != nil {
				return nil, err
			}
			if n.kind != archiveRegular && (node.kind == archiveHard || n.kind != archiveDir) {
				return nil, fmt.Errorf("invalid link target %q", target)
			}
			links = append(links, linkPlan{name, target, hops})
		}
	}
	var dirs []string
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		node := nodes[name]
		destination := diskPath(root, name)
		if err = journal.check(filepath.Dir(destination)); err != nil {
			return nil, err
		}
		switch node.kind {
		case archiveDir:
			err = os.Mkdir(destination, 0755)
			if err == nil {
				if err = journal.record(destination, nil); err != nil {
					return nil, err
				}
				if node.explicit {
					dirs = append(dirs, name)
				}
			} else if !empty && os.IsExist(err) {
				if info, e := os.Lstat(destination); e != nil || !info.IsDir() {
					return nil, fmt.Errorf("destination is not a directory: %q", destination)
				}
			} else {
				return nil, err
			}
		case archiveRegular:
			if err = publishRegular(ctx, node, destination, overwrite, journal); err != nil {
				return nil, err
			}
		}
	}
	// Windows 建立目录链接时会查询目标类型，先创建被引用的链接。
	sort.SliceStable(links, func(i, j int) bool { return links[i].hops < links[j].hops })
	for _, link := range links {
		name, target := link.name, link.target
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		node := nodes[name]
		dest := diskPath(root, name)
		makeLink := func(p string) error {
			if node.kind == archiveHard {
				return os.Link(diskPath(root, target), p)
			}
			return os.Symlink(filepath.FromSlash(node.target), p)
		}
		if !overwrite {
			if err = journal.check(filepath.Dir(dest)); err != nil {
				return nil, err
			}
			if err = journal.check(diskPath(root, target)); err != nil {
				return nil, err
			}
			if err = makeLink(dest); err != nil {
				return nil, err
			}
			if err = journal.record(dest, nil); err != nil {
				return nil, err
			}
			continue
		}
		// 临时链接和最终链接必须同目录，确保相对目标解释一致。
		reservation, err := os.CreateTemp(filepath.Dir(dest), ".scriptpanel-link-*")
		if err != nil {
			return nil, err
		}
		tempLink := reservation.Name()
		closeErr := reservation.Close()
		if err = os.Remove(tempLink); err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if err = makeLink(tempLink); err != nil {
			return nil, err
		}
		err = atomicMove(tempLink, dest, true)
		if err != nil {
			os.Remove(tempLink)
			return nil, err
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err = journal.check(diskPath(root, dirs[i])); err != nil {
			return nil, err
		}
		if err = os.Chmod(diskPath(root, dirs[i]), nodes[dirs[i]].mode.Perm()); err != nil {
			return nil, err
		}
	}
	if empty && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return map[string]any{"path": root}, nil
}

func archiveTool(ctx context.Context, name string, p map[string]any) (any, error) {
	file, err := paramText(p, "path")
	if err != nil {
		return nil, err
	}
	format, err := formatOf(file)
	if err != nil {
		return nil, err
	}
	switch name {
	case "createArchive", "removeArchiveEntries", "writeArchiveEntries":
		return editArchive(ctx, name, file, format, p)
	case "extractArchive", "listArchive":
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if name == "extractArchive" {
			return extractTo(ctx, f, format, p)
		}
		entries := []any{}
		err = visitArchive(ctx, f, format, nil, func(e archiveEntry, _ func() (io.ReadCloser, error)) error {
			entries = append(entries, map[string]any{"name": e.name, "type": e.kind})
			return nil
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"entries": entries}, nil
	default:
		return nil, fmt.Errorf("unknown archive tool %q", name)
	}
}
