package shortcut

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/image/draw"
	"golang.org/x/sys/windows"
)

func platformDirs() (apps, desktop string, err error) {
	apps, err = windows.KnownFolderPath(windows.FOLDERID_Programs, windows.KF_FLAG_DONT_VERIFY)
	if err == nil {
		desktop, err = windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DONT_VERIFY)
	}
	return
}

func nativeSuffix() string { return ".lnk" }

const shortcutDescription = "ScriptPanel: "

type shellLink struct {
	Path, Target, Arguments, WorkDir, Icon, Description string
}

// PowerShell 只执行固定代码。路径和命令行始终通过 UTF-8 JSON 传入，保留原始字符。
func runLinkScript(script string, input any) ([]byte, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	const preamble = `
$ErrorActionPreference = 'Stop'
[Console]::InputEncoding = New-Object System.Text.UTF8Encoding($false)
[Console]::OutputEncoding = [Console]::InputEncoding
$data = ConvertFrom-Json -InputObject ([Console]::In.ReadToEnd())
$shell = New-Object -ComObject WScript.Shell
`
	// 仅传出原生错误码，PowerShell 的完整错误可能带有用户路径和启动参数。
	const reportError = `
} catch {
	[Console]::Error.Write(('HRESULT {0:X8}' -f $_.Exception.GetBaseException().HResult))
	exit 1
}
`
	var encoded []byte
	for _, unit := range utf16.Encode([]rune(preamble + "\ntry {\n" + script + reportError)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, unit)
	}
	exe := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(exe, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code, ok := strings.CutPrefix(strings.TrimSpace(string(exit.Stderr)), "HRESULT "); ok {
			if n, parseErr := strconv.ParseUint(code, 16, 32); parseErr == nil {
				if n>>16 == 0x8007 {
					return nil, fmt.Errorf("HRESULT 0x%08X: %w", n, syscall.Errno(n&0xffff))
				}
				return nil, fmt.Errorf("HRESULT 0x%08X: %w", n, err)
			}
		}
	}
	return out, err
}

func nativeLinks(dir string, recursive bool) ([]nativeLink, error) {
	var paths []string
	var collect func(string) error
	collect = func(parent string) error {
		entries, err := os.ReadDir(parent)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || parent != dir && errors.Is(err, os.ErrPermission) {
				return nil
			}
			return err
		}
		for _, entry := range entries {
			path := filepath.Join(parent, entry.Name())
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if entry.IsDir() {
				if recursive && entry.Type()&os.ModeIrregular == 0 && !strings.HasPrefix(entry.Name(), ".scriptpanel-shortcut-") {
					if err := collect(path); err != nil {
						return err
					}
				}
			} else if strings.EqualFold(filepath.Ext(path), nativeSuffix()) {
				paths = append(paths, path)
			}
		}
		return nil
	}
	if err := collect(dir); err != nil || len(paths) == 0 {
		return nil, err
	}
	// 一次 COM 会话读取所有快捷方式。读取损坏的单个入口不影响其余项。
	const read = `
foreach ($path in $data) {
	try {
		$link = $shell.CreateShortcut($path)
		$row = [PSCustomObject]@{
			Path = $path
			Target = [Environment]::ExpandEnvironmentVariables([string]$link.TargetPath)
			WorkDir = [Environment]::ExpandEnvironmentVariables([string]$link.WorkingDirectory)
			Arguments = $link.Arguments
			Icon = [Environment]::ExpandEnvironmentVariables([string]$link.IconLocation)
			Description = $link.Description
		}
		[Console]::Out.WriteLine((ConvertTo-Json -InputObject $row -Compress))
	} catch { continue }
}
`
	out, err := runLinkScript(read, paths)
	if err != nil {
		return nil, shortcutMessage("shortcut.read_link", err)
	}
	// 每个成功读取的入口输出一个 JSON 对象，不依赖 PowerShell 的单元素数组行为。
	dec := json.NewDecoder(bytes.NewReader(out))
	var result []nativeLink
	for {
		var item shellLink
		if err := dec.Decode(&item); err != nil {
			if err == io.EOF {
				break
			}
			return nil, shortcutMessage("shortcut.read_manifest", err)
		}
		// Windows 对命令行首项有特殊规则。加一个程序名再分解真实参数。
		args, err := windows.DecomposeCommandLine("program " + item.Arguments)
		if err != nil || item.Target == "" {
			continue
		}
		icon := item.Icon
		if path, index, ok := libraryIcon(icon); ok && index == 0 {
			icon = strings.Trim(path, "\"")
		}
		id, managed := strings.CutPrefix(item.Description, shortcutDescription)
		if !managed {
			id = ""
		}
		result = append(result, nativeLink{
			Path: item.Path, Name: strings.TrimSuffix(filepath.Base(item.Path), filepath.Ext(item.Path)),
			Target: item.Target, WorkDir: item.WorkDir, Args: args[1:],
			Icon: icon, Managed: managed, RuleID: id,
		})
	}
	return result, nil
}

// Windows 的图标位置可指定 DLL/EXE 中的资源序号；编辑手工入口时保留该序号。
func libraryIcon(location string) (string, int, bool) {
	i := strings.LastIndexByte(location, ',')
	if i < 0 {
		return "", 0, false
	}
	index, err := strconv.Atoi(strings.TrimSpace(location[i+1:]))
	return location[:i], index, err == nil
}

func writeNative(stagePath string, link nativeLink, iconPNG []byte) error {
	words := make([]string, len(link.Args))
	for i, arg := range link.Args {
		words[i] = windows.EscapeArg(arg)
	}
	item := struct {
		shellLink
		SetTarget, SetArgs, SetWorkDir, SetIcon, SetDescription bool
	}{
		shellLink: shellLink{Path: stagePath, Target: link.Target, Arguments: strings.Join(words, " "),
			WorkDir: link.WorkDir, Icon: link.Icon, Description: shortcutDescription + link.RuleID},
		SetTarget: true, SetArgs: len(words) != 0, SetWorkDir: link.WorkDir != "", SetIcon: link.Icon != "", SetDescription: true,
	}
	if old := link.previous; old != nil {
		// 在原生 .lnk 的副本上修改字段，保留热键、窗口状态和未编辑的图标资源位置。
		data, err := os.ReadFile(old.Path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(stagePath, data, 0600); err != nil {
			return err
		}
		item.SetTarget = !equalPath(link.Target, old.Target)
		item.SetArgs = !slices.Equal(link.Args, old.Args)
		item.SetWorkDir = link.WorkDir != old.WorkDir
		item.SetDescription = old.Managed && link.RuleID != old.RuleID
		item.SetIcon = iconPNG != nil
		if !item.SetTarget && !item.SetArgs && !item.SetWorkDir && !item.SetDescription && !item.SetIcon {
			return nil
		}
		if item.SetIcon && link.Icon == "" {
			item.Icon = link.Target // 显式恢复使用目标程序的默认图标。
		}
	}
	if _, _, ok := libraryIcon(item.Icon); !ok && item.Icon != "" {
		item.Icon += ",0"
	}
	const write = `
$link = $shell.CreateShortcut($data.Path)
if ($data.SetTarget) { $link.TargetPath = $data.Target }
if ($data.SetArgs) { $link.Arguments = $data.Arguments }
if ($data.SetWorkDir) { $link.WorkingDirectory = $data.WorkDir }
if ($data.SetDescription) { $link.Description = $data.Description }
if ($data.SetIcon) { $link.IconLocation = $data.Icon }
$link.Save()
`
	_, err := runLinkScript(write, item)
	return err
}

func nativeIcon(data []byte) (string, []byte, error) {
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", nil, err
	}
	width, height := config.Width, config.Height
	if max(width, height) > 256 {
		src, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return "", nil, err
		}
		largest := max(width, height)
		width, height = max(1, width*256/largest), max(1, height*256/largest)
		thumb := image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.CatmullRom.Scale(thumb, thumb.Bounds(), src, src.Bounds(), draw.Src, nil)
		var out bytes.Buffer
		if err := png.Encode(&out, thumb); err != nil {
			return "", nil, err
		}
		data = out.Bytes()
	}
	// 单图 ICO 的目录位于 6 字节头部之后；宽/高 256 在目录中表示为 0。
	header := make([]byte, 22)
	header[2], header[4] = 1, 1
	header[6], header[7], header[10], header[12] = byte(width), byte(height), 1, 32
	binary.LittleEndian.PutUint32(header[14:], uint32(len(data)))
	binary.LittleEndian.PutUint32(header[18:], uint32(len(header)))
	return ".ico", append(header, data...), nil
}

func publishNative(staged, dst string, _ bool) error { return publishFile(staged, dst) }
