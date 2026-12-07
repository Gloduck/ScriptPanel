// Package tools 提供每次运行独立的工具注册表、环境及临时目录。
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

type Params = map[string]any
type Tool func(context.Context, Params) (any, error)
type Runtime struct {
	// OnDownloadProgress 接收主文件已传输的字节数。总长未知时 total 为 -1。
	// done 等于 total 只代表字节已接收，校验及提交结果由步骤状态报告。
	OnDownloadProgress func(done, total int64)
	OnDiagnostic       func(logging.Level, string)
	temporary          []temporaryDir
	envEdits           []envEdit
	livePaths          map[string][]livePathItem
	profileHistory     profileHistory
	environment        map[string]string
	registry           map[string]Tool
}

func New() *Runtime {
	r := &Runtime{environment: initialEnvironment(), registry: map[string]Tool{}}
	groups := []struct {
		names []string
		call  func(context.Context, string, Params) (any, error)
	}{
		{[]string{"httpRequest", "downloadFile"}, r.httpTool},
		{[]string{"checkEnvAccess", "getEnv", "setEnv", "deleteEnv"}, r.envTool},
		{[]string{"runCommand", "commandExists"}, r.commandTool},
		{[]string{"createArchive", "listArchive", "removeArchiveEntries", "writeArchiveEntries", "extractArchive"}, archiveTool},
		{[]string{"getPathInfo", "checkPathAccess", "grantPathAccess", "createFile", "readFile", "updateFile", "deleteFile", "createDirectory", "createTempDirectory", "moveDirectory", "listDirectory", "deleteDirectory"}, r.fileTool},
	}
	for _, group := range groups {
		for _, name := range group.names {
			r.Register(name, func(ctx context.Context, p Params) (any, error) { return group.call(ctx, name, p) })
		}
	}
	r.Register("getSystemInfo", func(context.Context, Params) (any, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		isAdmin, err := settings.IsProcessElevated()
		if err != nil {
			return nil, fmt.Errorf("could not determine current process privileges: %w", err)
		}
		platform := runtime.GOOS
		if platform == "darwin" {
			platform = "macos"
		}
		arch := runtime.GOARCH
		switch arch {
		case "amd64":
			arch = "x64"
		case "arm64":
			arch = "aarch64"
		case "386":
			arch = "x86"
		}
		var libc any
		if runtime.GOOS == "linux" {
			libc = linuxLibc()
		}
		return Params{"userHome": home, "architecture": arch, "platform": platform, "libc": libc, "isAdmin": isAdmin}, nil
	})
	return r
}
func (r *Runtime) Register(name string, tool Tool) { r.registry[name] = tool }
func (r *Runtime) Call(ctx context.Context, name string, p Params) (any, error) {
	tool, ok := r.registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown tool %s", name)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result, err := tool(ctx, p)
	return result, engine.TraceError(err)
}

type temporaryDir struct {
	path     string
	identity os.FileInfo
}

func newTemporaryDir(parent string) (temporaryDir, error) {
	dir, err := os.MkdirTemp(parent, "scriptpanel-")
	if err != nil {
		return temporaryDir{}, err
	}
	stat, err := os.Lstat(dir)
	if err != nil {
		os.Remove(dir)
		return temporaryDir{}, err
	}
	return temporaryDir{dir, stat}, nil
}

func (r *Runtime) CleanupSuccess() error {
	var failures []error
	for i := len(r.temporary) - 1; i >= 0; i-- {
		item := r.temporary[i]
		current, err := os.Lstat(item.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		// 工作流可移动临时目录并复用原路径。只清理本次实际创建的目录。
		if !os.SameFile(current, item.identity) {
			continue
		}
		if err := os.RemoveAll(item.path); err != nil {
			failures = append(failures, err)
		}
	}
	r.temporary = nil
	return errors.Join(failures...)
}
func str(p Params, k string) (string, error) {
	s, ok := p[k].(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", k)
	}
	return s, nil
}
func pathParam(p Params, k string) (string, error) {
	s, err := str(p, k)
	if err != nil {
		return "", err
	}
	if s == "" {
		return "", fmt.Errorf("%s path is empty", k)
	}
	return filepath.Abs(s)
}
func boolParam(p Params, k string, def bool) (bool, error) {
	v, ok := p[k]
	if !ok {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean", k)
	}
	return b, nil
}
func withTimeout(ctx context.Context, p Params) (context.Context, context.CancelFunc, error) {
	v, ok := p["timeout"]
	if !ok {
		return ctx, func() {}, nil
	}
	var n int64
	var err error
	switch val := v.(type) {
	case int:
		n = int64(val)
	case int64:
		n = val
	case json.Number:
		n, err = val.Int64()
	case float64:
		n = int64(val)
		if float64(n) != val {
			err = errors.New("expected an integer")
		}
	default:
		n, err = strconv.ParseInt(fmt.Sprint(val), 10, 64)
		if _, ok := val.(string); ok {
			err = errors.New("expected an integer")
		}
	}
	if err != nil || n < 0 || n > int64((1<<63-1)/time.Millisecond) {
		return nil, nil, errors.New("timeout must be a non-negative integer in milliseconds within the supported range")
	}
	if n == 0 {
		return ctx, func() {}, nil
	}
	child, cancel := context.WithTimeout(ctx, time.Duration(n)*time.Millisecond)
	return child, cancel, nil
}
