package shortcut

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"mvdan.cc/sh/v3/syntax"
)

func platformDirs() (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(home, "Applications"), filepath.Join(home, "Desktop"), nil
}
func nativeSuffix() string { return ".app" }
func nativeIcon(data []byte) (string, []byte, error) {
	// ic08 是 256×256 的 PNG；窗口预览和 Finder 图标使用同一张图。
	buf := new(bytes.Buffer)
	buf.WriteString("icns")
	_ = binary.Write(buf, binary.BigEndian, uint32(len(data)+16))
	buf.WriteString("ic08")
	_ = binary.Write(buf, binary.BigEndian, uint32(len(data)+8))
	buf.Write(data)
	return ".icns", buf.Bytes(), nil
}
func shellLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeNative(stage string, link nativeLink, pngData []byte) error {
	contents := filepath.Join(stage, "Contents")
	bin := filepath.Join(contents, "MacOS")
	if err := os.MkdirAll(bin, 0755); err != nil {
		return err
	}
	res := filepath.Join(contents, "Resources")
	if err := os.Mkdir(res, 0755); err != nil {
		return err
	}
	icon := ""
	var data []byte
	var err error
	if len(pngData) > 0 {
		_, data, err = nativeIcon(pngData)
	} else if link.Icon != "" {
		data, err = os.ReadFile(link.Icon)
	}
	if err != nil {
		return err
	}
	if len(data) > 0 {
		if err := os.WriteFile(filepath.Join(res, "rule.icns"), data, 0644); err != nil {
			return err
		}
		icon = "<key>CFBundleIconFile</key><string>rule.icns</string>"
	}
	info := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\"><dict><key>CFBundleName</key><string>" + xmlText(link.Name) + "</string><key>CFBundleExecutable</key><string>launch</string><key>CFBundlePackageType</key><string>APPL</string><key>ScriptPanelShortcut</key><true/><key>ScriptPanelRule</key><string>" + xmlText(link.RuleID) + "</string>" + icon + "</dict></plist>\n"
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(info), 0644); err != nil {
		return err
	}
	args := append([]string{link.Target}, link.Args...)
	for i := range args {
		args[i] = shellLiteral(args[i])
	}
	return os.WriteFile(filepath.Join(bin, "launch"), []byte("#!/bin/sh\nexec "+strings.Join(args, " ")+"\n"), 0755)
}

// 只解析直接启动程序的字面量命令。扫描用户自建启动器时不会运行其中的脚本。
func macCommand(src []byte) []string {
	if !bytes.HasPrefix(src, []byte("#!")) {
		return nil
	}
	f, err := syntax.NewParser().Parse(bytes.NewReader(src), "")
	if err != nil || len(f.Stmts) != 1 {
		return nil
	}
	call, ok := f.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok {
		return nil
	}
	var args []string
	for _, word := range call.Args {
		var b strings.Builder
		for _, part := range word.Parts {
			switch p := part.(type) {
			case *syntax.Lit:
				for i := 0; i < len(p.Value); i++ {
					if p.Value[i] == '\\' && i+1 < len(p.Value) {
						i++
					}
					b.WriteByte(p.Value[i])
				}
			case *syntax.SglQuoted:
				b.WriteString(p.Value)
			case *syntax.DblQuoted:
				for _, part := range p.Parts {
					v, ok := part.(*syntax.Lit)
					if !ok {
						return nil
					}
					b.WriteString(strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`).Replace(v.Value))
				}
			default:
				return nil
			}
		}
		args = append(args, b.String())
	}
	if len(args) > 0 && args[0] == "exec" {
		args = args[1:]
	}
	return args
}

type bundleInfo struct {
	CFBundleName, CFBundleExecutable, CFBundleIconFile, ScriptPanelRule string
	ScriptPanelShortcut                                                 bool
}

func readBundle(path string) (bundleInfo, error) {
	var info bundleInfo
	raw, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", "--", filepath.Join(path, "Contents", "Info.plist")).Output()
	if err != nil {
		return info, err
	}
	err = json.Unmarshal(raw, &info)
	return info, err
}

func bundleTarget(path string) string {
	if !strings.EqualFold(filepath.Ext(path), ".app") {
		return path
	}
	info, err := readBundle(path)
	if err != nil || !filepath.IsLocal(info.CFBundleExecutable) {
		return ""
	}
	return filepath.Join(path, "Contents", "MacOS", info.CFBundleExecutable)
}

func readLauncher(path string) (nativeLink, bool) {
	info, err := readBundle(path)
	if err != nil || filepath.Base(info.CFBundleExecutable) != info.CFBundleExecutable {
		return nativeLink{}, false
	}
	file, err := os.Open(filepath.Join(path, "Contents", "MacOS", info.CFBundleExecutable))
	if err != nil {
		return nativeLink{}, false
	}
	defer file.Close()
	var magic [2]byte
	if _, err = io.ReadFull(file, magic[:]); err != nil || string(magic[:]) != "#!" {
		return nativeLink{}, false
	}
	tail, err := io.ReadAll(io.LimitReader(file, 32769))
	if err != nil || len(tail) > 32768 {
		return nativeLink{}, false
	}
	args := macCommand(append(magic[:], tail...))
	if len(args) == 0 {
		return nativeLink{}, false
	}
	if filepath.Base(args[0]) == "open" && len(args) >= 3 && args[1] == "-a" {
		target := args[2]
		args = args[3:]
		if len(args) > 0 && args[0] == "--args" {
			args = args[1:]
		}
		args = append([]string{target}, args...)
	}
	l := nativeLink{Path: path, Name: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), Target: bundleTarget(args[0]), Args: args[1:], Managed: info.ScriptPanelShortcut, RuleID: info.ScriptPanelRule}
	if info.CFBundleIconFile != "" && filepath.Base(info.CFBundleIconFile) == info.CFBundleIconFile {
		icon := info.CFBundleIconFile
		if filepath.Ext(icon) == "" {
			icon += ".icns"
		}
		l.Icon = filepath.Join(path, "Contents", "Resources", icon)
	}
	return l, true
}

func nativeLinks(dir string, recursive bool) ([]nativeLink, error) {
	var links []nativeLink
	var aliasCandidates []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) || (path != dir && os.IsPermission(err)) {
				return nil
			}
			return err
		}
		if path == dir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if target, err := filepath.EvalSymlinks(path); err == nil {
				links = append(links, nativeLink{Path: path, Name: d.Name(), Target: bundleTarget(target)})
			}
			return nil
		}
		if d.IsDir() {
			if strings.EqualFold(filepath.Ext(path), ".app") {
				if l, ok := readLauncher(path); ok {
					links = append(links, l)
				}
				return fs.SkipDir
			}
			if !recursive || strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
		} else if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".") {
			aliasCandidates = append(aliasCandidates, path)
		}
		return nil
	})
	if err != nil || len(aliasCandidates) == 0 {
		return links, err
	}
	// Finder 替身使用 Foundation 读取，禁止挂载卷或显示解析交互。
	const resolveAliases = `ObjC.import('Foundation');function run(argv){let out=[];for(let p of argv){let u=$.NSURL.fileURLWithPath(p);let a=$.NSURL.URLByResolvingAliasFileAtURLOptionsError(u,768,null);if(a && !a.isNil()){let target=ObjC.unwrap(a.path);if(target && target!==p)out.push([p,target]);}}return JSON.stringify(out);}`
	for i := 0; i < len(aliasCandidates); i += 64 {
		args := append([]string{"-l", "JavaScript", "-e", resolveAliases, "--"}, aliasCandidates[i:min(i+64, len(aliasCandidates))]...)
		raw, err := exec.Command("/usr/bin/osascript", args...).Output()
		if err != nil {
			continue
		}
		var pairs [][2]string
		if err = json.Unmarshal(raw, &pairs); err != nil {
			return nil, fmt.Errorf("读取 Finder 替身失败：%w", err)
		}
		for _, pair := range pairs {
			links = append(links, nativeLink{Path: pair[0], Name: filepath.Base(pair[0]), Target: bundleTarget(pair[1])})
		}
	}
	return links, nil
}

func publishNative(staged, dst string, _ bool) error {
	return unix.RenamexNp(staged, dst, unix.RENAME_EXCL)
}
