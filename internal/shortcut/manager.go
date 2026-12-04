// Package shortcut 扫描和管理当前用户的系统启动入口。
package shortcut

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/settings"
)

const (
	Applications = "applications"
	Desktop      = "desktop"
	Main         = "main"
	Rule         = "rule"
)

type Entry struct {
	ID, Name, Kind, Source, RuleID, Location, Path string
	original                                       nativeLink
}

type Manager struct {
	Executable, DataDir, ApplicationsDir, DesktopDir string
}

type nativeLink struct {
	Path, Name, Target, WorkDir, Icon, RuleID string
	Args                                      []string
	Managed                                   bool
	previous                                  *nativeLink
}

func Open() (*Manager, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	config, err := settings.DefaultPath()
	if err != nil {
		return nil, err
	}
	apps, desktop, err := platformDirs()
	if err != nil {
		return nil, err
	}
	return &Manager{Executable: exe, DataDir: filepath.Join(filepath.Dir(config), "cache", "icons"), ApplicationsDir: apps, DesktopDir: desktop}, nil
}

func equalPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (m *Manager) matches(link nativeLink) bool {
	target := link.Target
	if target == "" {
		return false
	}
	if !filepath.IsAbs(target) {
		if filepath.Base(target) == target {
			if p, err := exec.LookPath(target); err == nil {
				target = p
			}
		}
		if !filepath.IsAbs(target) && link.WorkDir != "" {
			target = filepath.Join(link.WorkDir, target)
		}
	}
	if equalPath(target, m.Executable) {
		return true
	}
	a, e1 := os.Stat(target)
	b, e2 := os.Stat(m.Executable)
	if e1 == nil && e2 == nil && os.SameFile(a, b) {
		return true
	}
	// 带有面板标记的入口在软件搬家后仍可从管理页修复或移除。
	return link.Managed && os.IsNotExist(e1)
}

func launchKind(link nativeLink) (kind, source string) {
	var single bool
	for i := 0; i < len(link.Args); i++ {
		key, value, inline := strings.Cut(link.Args[i], "=")
		if key == "--single-window" || key == "-single-window" {
			single, _ = strconv.ParseBool(value)
			single = !inline || single
		}
		if key != "-rules" && key != "--rules" {
			continue
		}
		if !inline && i+1 < len(link.Args) {
			i++
			value = link.Args[i]
		}
		source = value
	}
	if source != "" && !filepath.IsAbs(source) && !strings.ContainsAny(source, "?") && !strings.Contains(source, "://") && link.WorkDir != "" {
		local := filepath.Join(link.WorkDir, source)
		if _, err := os.Stat(local); err == nil || strings.HasPrefix(source, ".") || strings.EqualFold(filepath.Ext(source), ".yaml") || strings.EqualFold(filepath.Ext(source), ".yml") {
			source = local
		}
	}
	// --rules 也可以指定完整面板的目录或仓库。保留原参数，不把它误当成单文件规则。
	if single || engine.IsSingleRuleSource(source) {
		return Rule, source
	}
	return Main, ""
}

func (m *Manager) List() ([]Entry, error) {
	var entries []Entry
	seen := make(map[string]bool)
	for _, loc := range []struct{ kind, dir string }{{Applications, m.ApplicationsDir}, {Desktop, m.DesktopDir}} {
		if loc.dir == "" {
			continue
		}
		links, err := nativeLinks(loc.dir, loc.kind == Applications)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			if seen[link.Path] || !m.matches(link) {
				continue
			}
			seen[link.Path] = true
			kind, source := launchKind(link)
			entry := Entry{ID: link.Path, Path: link.Path, Name: link.Name, Location: loc.kind, Kind: kind, Source: source, original: link}
			if kind == Rule {
				entry.RuleID = link.RuleID
			}
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Name == entries[j].Name {
			return entries[i].Path < entries[j].Path
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

func (m *Manager) Lookup(id string) (Entry, error) {
	entries, err := m.List()
	if err != nil {
		return Entry{}, err
	}
	for _, e := range entries {
		if equalPath(e.Path, id) {
			return e, nil
		}
	}
	return Entry{}, os.ErrNotExist
}

func (m *Manager) Save(e Entry, iconPNG []byte) (Entry, error) {
	e.Name = strings.TrimSpace(e.Name)
	if e.Name == "" || !filepath.IsLocal(e.Name) || e.Name == "." || strings.ContainsAny(e.Name, "/\\") || strings.IndexFunc(e.Name, unicode.IsControl) >= 0 {
		return Entry{}, shortcutMessage("shortcut.name_invalid")
	}
	if e.Kind == "" {
		e.Kind = Main
		if e.Source != "" || e.RuleID != "" {
			e.Kind = Rule
		}
	}
	var old Entry
	if e.ID != "" {
		var err error
		old, err = m.Lookup(e.ID)
		if err != nil {
			return Entry{}, err
		}
		if old.Kind != e.Kind {
			return Entry{}, shortcutMessage("shortcut.type_changed")
		}
	}
	switch e.Kind {
	case Main:
		if e.Source != "" || e.RuleID != "" {
			return Entry{}, shortcutMessage("shortcut.main_has_rule")
		}
	case Rule:
		// 仅改名称、图标或位置时，保留手工入口的相对路径、仓库简写及原始参数。
		if old.ID != "" && e.Source == old.Source {
			break
		}
		if e.Source == "" || strings.IndexFunc(e.Source, unicode.IsControl) >= 0 {
			return Entry{}, shortcutMessage("shortcut.rule_required")
		}
		if !filepath.IsAbs(e.Source) {
			if _, err := engine.GitHubSource(e.Source); err != nil || !strings.HasPrefix(e.Source, "https://") {
				return Entry{}, shortcutMessage("shortcut.rule_source_required")
			}
		}
	default:
		return Entry{}, shortcutMessage("shortcut.type_invalid")
	}
	dir := m.ApplicationsDir
	switch e.Location {
	case Desktop:
		dir = m.DesktopDir
	case Applications:
	default:
		return Entry{}, shortcutMessage("shortcut.location_invalid")
	}
	if dir == "" {
		return Entry{}, shortcutMessage("shortcut.location_disabled")
	}
	dst := filepath.Join(dir, e.Name+nativeSuffix())
	if e.ID != "" {
		// 更新已有的手工入口时保留自定义文件名和开始菜单的子目录。
		if e.Name == old.Name && e.Location == old.Location && strings.EqualFold(filepath.Ext(old.Path), nativeSuffix()) {
			dst = old.Path
		}
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return Entry{}, err
	}
	if _, err := os.Lstat(dst); err == nil && (old.ID == "" || !equalPath(dst, old.Path)) {
		return Entry{}, shortcutMessage("shortcut.name_exists", dst)
	} else if err != nil && !os.IsNotExist(err) {
		return Entry{}, err
	}
	link := nativeLink{Path: dst, Name: e.Name, Target: m.Executable, RuleID: e.RuleID, Managed: true, Args: launchArgs(old, e), WorkDir: filepath.Dir(m.Executable)}
	if old.ID != "" {
		link.previous = &old.original
		link.WorkDir = old.original.WorkDir
		if old.original.Managed && link.WorkDir != "" {
			if _, err := os.Stat(link.WorkDir); os.IsNotExist(err) {
				link.WorkDir = filepath.Dir(m.Executable)
			}
		}
	}
	if iconPNG == nil && old.ID != "" {
		link.Icon = old.original.Icon
	}
	if len(iconPNG) > 0 && runtime.GOOS != "darwin" {
		ext, data, err := nativeIcon(iconPNG)
		if err != nil {
			return Entry{}, err
		}
		link.Icon, err = m.cacheIcon(ext, data)
		if err != nil {
			return Entry{}, shortcutMessage("shortcut.icon_cache_failed", m.DataDir, err)
		}
	}
	stage, err := os.MkdirTemp(filepath.Dir(dst), ".scriptpanel-shortcut-")
	if err != nil {
		return Entry{}, err
	}
	keepBackup := false
	defer func() {
		if !keepBackup {
			os.RemoveAll(stage)
		}
	}()
	newPath := filepath.Join(stage, "new"+nativeSuffix())
	if err = writeNative(newPath, link, iconPNG); err != nil {
		return Entry{}, err
	}
	// 同目录暂存旧入口，更新失败时还原；同名的其他程序入口不能被覆盖。
	var backup string
	if old.ID != "" && equalPath(old.Path, dst) {
		backup = filepath.Join(stage, "previous"+nativeSuffix())
		if err = os.Rename(old.Path, backup); err != nil {
			return Entry{}, err
		}
	}
	if err = publishNative(newPath, dst, e.Location == Desktop); err != nil {
		if backup != "" {
			if restore := publishNative(backup, dst, e.Location == Desktop); restore != nil {
				keepBackup = true
				return Entry{}, shortcutMessage("shortcut.restore_failed", backup, errors.Join(err, restore))
			}
		}
		return Entry{}, err
	}
	if old.ID != "" && backup == "" {
		if err = m.Remove(old.ID); err != nil {
			os.RemoveAll(dst)
			return Entry{}, err
		}
	}
	e.ID, e.Path = dst, dst
	return e, nil
}

func launchArgs(old, next Entry) []string {
	if old.ID == "" {
		if next.Kind == Rule {
			return []string{"--single-window", "--rules", next.Source}
		}
		return nil
	}
	if old.Source == next.Source {
		return old.original.Args
	}
	args := append([]string(nil), old.original.Args...)
	hasRules := false
	for i := 0; i < len(args); i++ {
		key, _, inline := strings.Cut(args[i], "=")
		if key == "-rules" || key == "--rules" {
			hasRules = true
			if inline {
				args[i] = key + "=" + next.Source
			} else if i+1 < len(args) {
				i++
				args[i] = next.Source
			} else {
				args = append(args, next.Source)
			}
		}
	}
	if !hasRules {
		args = append([]string{"--rules", next.Source}, args...)
	}
	return args
}

func publishFile(staged, dst string) error {
	// 两者位于同一个目录树；硬链接独占发布完整文件。FAT 等不支持硬链接时独占复制。
	if err := os.Link(staged, dst); err == nil || os.IsExist(err) {
		return err
	}
	data, err := os.ReadFile(staged)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	err = errors.Join(writeErr, f.Close())
	if err != nil {
		os.Remove(dst)
	}
	return err
}

func (m *Manager) Remove(id string) error {
	e, err := m.Lookup(id)
	if err != nil {
		return err
	}
	// 仅 .app 是目录；其余入口（含 Finder 替身和符号链接）只删除文件本身。
	if runtime.GOOS == "darwin" && strings.EqualFold(filepath.Ext(e.Path), ".app") {
		return os.RemoveAll(e.Path)
	}
	return os.Remove(e.Path)
}

func (m *Manager) cacheIcon(ext string, data []byte) (string, error) {
	dst := filepath.Join(m.DataDir, fmt.Sprintf("%x%s", sha256.Sum256(data), ext))
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, data) {
		return dst, nil
	}
	if err := os.MkdirAll(m.DataDir, 0755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(m.DataDir, ".icon-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err = errors.Join(writeErr, f.Close()); err != nil {
		return "", err
	}
	if err = os.Chmod(f.Name(), 0644); err != nil {
		return "", err
	}
	if err = os.Rename(f.Name(), dst); err != nil {
		return "", err
	}
	return dst, nil
}
