package shortcut

import (
	"bufio"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func platformDirs() (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	desktop := filepath.Join(home, "Desktop")
	if cfg, err := os.UserConfigDir(); err == nil {
		if data, err := os.ReadFile(filepath.Join(cfg, "user-dirs.dirs")); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
				if !ok || key != "XDG_DESKTOP_DIR" {
					continue
				}
				v, err := strconv.Unquote(strings.TrimSpace(val))
				if err == nil {
					if v == "$HOME" || v == "$HOME/" {
						desktop = ""
						break
					}
					if strings.HasPrefix(v, "$HOME/") {
						v = filepath.Join(home, v[6:])
					}
					if filepath.IsAbs(v) {
						desktop = filepath.Clean(v)
					}
				}
			}
		}
	}
	return filepath.Join(data, "applications"), desktop, nil
}

func nativeSuffix() string                           { return ".desktop" }
func nativeIcon(data []byte) (string, []byte, error) { return ".png", data, nil }

var desktopUnescape = strings.NewReplacer(`\\`, `\`, `\s`, " ", `\n`, "\n", `\t`, "\t", `\r`, "\r")
var desktopEscape = strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\t", `\t`, "\r", `\r`)

func execArg(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`", "%", "%%").Replace(s)
	return `"` + s + `"`
}

func desktopArgs(s string) ([]string, bool) {
	var result []string
	var word strings.Builder
	var quote rune
	started, escaped := false, false
	for _, r := range s {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
			started = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			started = true
		case r == ' ' || r == '\t':
			if started {
				result = append(result, strings.ReplaceAll(word.String(), "%%", "%"))
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if escaped || quote != 0 {
		return nil, false
	}
	if started {
		result = append(result, strings.ReplaceAll(word.String(), "%%", "%"))
	}
	return result, len(result) > 0
}

func readDesktop(path string) (nativeLink, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nativeLink{}, false
	}
	defer f.Close()
	var link nativeLink
	var command, kind string
	active := false
	sc := bufio.NewScanner(io.LimitReader(f, 1024*1024))
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if strings.HasPrefix(line, "[") {
			active = line == "[Desktop Entry]"
			continue
		}
		if !active {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = desktopUnescape.Replace(v)
		switch k {
		case "Type":
			kind = v
		case "Name":
			link.Name = v
		case "Exec":
			command = v
		case "Path":
			link.WorkDir = v
		case "Icon":
			link.Icon = v
		case "X-ScriptPanel-Shortcut":
			link.Managed = v == "true"
		case "X-ScriptPanel-Rule":
			link.RuleID = v
		}
	}
	args, ok := desktopArgs(command)
	if sc.Err() != nil || kind != "Application" || !ok {
		return nativeLink{}, false
	}
	link.Path, link.Target, link.Args = path, args[0], args[1:]
	if link.Name == "" {
		link.Name = strings.TrimSuffix(filepath.Base(path), ".desktop")
	}
	return link, true
}

func nativeLinks(dir string, recursive bool) ([]nativeLink, error) {
	var links []nativeLink
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) || (path != dir && os.IsPermission(err)) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if path != dir && (!recursive || strings.HasPrefix(d.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".desktop") {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if l, ok := readDesktop(path); ok {
			links = append(links, l)
		}
		return nil
	})
	return links, err
}

func writeNative(stage string, link nativeLink, _ []byte) error {
	if strings.IndexFunc(link.RuleID, func(r rune) bool { return r == '\n' || r == '\r' }) >= 0 {
		return shortcutMessage("shortcut.invalid_rule_id")
	}
	args := append([]string{link.Target}, link.Args...)
	for i := range args {
		args[i] = execArg(args[i])
	}
	data := "[Desktop Entry]\nType=Application\nName=" + desktopEscape.Replace(link.Name) + "\nExec=" + desktopEscape.Replace(strings.Join(args, " ")) + "\nTerminal=false\nX-ScriptPanel-Shortcut=true\nX-ScriptPanel-Rule=" + desktopEscape.Replace(link.RuleID) + "\n"
	if link.Icon != "" {
		data += "Icon=" + desktopEscape.Replace(link.Icon) + "\n"
	}
	if link.WorkDir != "" {
		data += "Path=" + desktopEscape.Replace(link.WorkDir) + "\n"
	}
	return os.WriteFile(stage, []byte(data), 0755)
}

func publishNative(staged, dst string, desktop bool) error {
	if err := publishFile(staged, dst); err != nil {
		return err
	}
	if !desktop {
		return nil
	}
	path := dst
	// GNOME 允许在支持 GIO 元数据的桌面设置“允许启动”；其他桌面使用可执行位。
	if command, err := exec.LookPath("gio"); err == nil {
		_ = exec.Command(command, "set", "-t", "string", path, "metadata::trusted", "true").Run()
	}
	return nil
}
