package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"scriptpanel/internal/engine"
)

func (r *Runtime) lookup(name, cwd string) (string, bool) {
	if name == "" {
		return "", false
	}
	names := []string{name}
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		names = nil
		ext := r.environment["PATHEXT"]
		if ext == "" {
			ext = ".COM;.EXE;.BAT;.CMD"
		}
		for _, e := range strings.Split(ext, ";") {
			e = strings.TrimPrefix(strings.TrimSpace(e), ".")
			if strings.Trim(e, ". ") != "" && !strings.ContainsAny(e, `\/:*?"<>|`) {
				names = append(names, name+"."+e)
			}
		}
	}
	dirs := filepath.SplitList(r.environment["PATH"])
	if filepath.IsAbs(name) || filepath.Base(name) != name {
		dirs = []string{""}
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
		for _, n := range names {
			file := n
			if !filepath.IsAbs(n) {
				file = filepath.Join(dir, n)
			}
			m, e := os.Stat(file)
			if e == nil && m.Mode().IsRegular() && (runtime.GOOS == "windows" || m.Mode().Perm()&0111 != 0) {
				return file, true
			}
		}
	}
	return "", false
}
func (r *Runtime) commandTool(ctx context.Context, name string, p Params) (any, error) {
	c, err := str(p, "command")
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if _, ok := p["cwd"]; ok {
		cwd, err = pathParam(p, "cwd")
		if err != nil {
			return nil, err
		}
	}
	executable, ok := r.lookup(c, cwd)
	if name == "commandExists" {
		var value any
		if ok {
			value = executable
		}
		return Params{"exists": ok, "path": value}, nil
	}
	if !ok {
		return nil, fmt.Errorf("command %q not found in PATH", c)
	}
	var args []string
	if raw, ok := p["args"]; ok {
		a, ok := raw.([]any)
		if !ok {
			return nil, errors.New("args must be an array of strings")
		}
		for _, v := range a {
			s, ok := v.(string)
			if !ok {
				return nil, errors.New("each argument must be a string")
			}
			args = append(args, s)
		}
	}
	ctx, cancel, err := withTimeout(ctx, p)
	if err != nil {
		return nil, err
	}
	defer cancel()
	env := make([]string, 0, len(r.environment))
	for k, v := range r.environment {
		env = append(env, k+"="+v)
	}
	// 子进程和它的后代可同时写两个流，临时文件避免等待管道 EOF 造成阻塞。
	out, err := os.CreateTemp("", "scriptpanel-stdout-*")
	if err != nil {
		return nil, err
	}
	defer func() { out.Close(); os.Remove(out.Name()) }()
	diagnostic, err := os.CreateTemp("", "scriptpanel-stderr-*")
	if err != nil {
		return nil, err
	}
	defer func() { diagnostic.Close(); os.Remove(diagnostic.Name()) }()
	cmd, err := processCommand(executable, args, env)
	if err != nil {
		return nil, err
	}
	cmd.Dir = cwd
	cmd.Stdout = out
	cmd.Stderr = diagnostic
	err = managedRun(ctx, cmd)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	stderr, readErr := os.ReadFile(diagnostic.Name())
	if readErr != nil {
		return nil, readErr
	}
	if err != nil {
		// 正常退出时由规则判断退出码。启动失败或信号终止仍属于工具错误。
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ProcessState == nil || !exit.Exited() {
			return nil, engine.WithDiagnostic(fmt.Errorf("%s: %w: %s", c, err, stderr), fmt.Sprintf("runCommand %s: %v", filepath.Base(executable), err))
		}
	}
	stdout, err := os.ReadFile(out.Name())
	if err != nil {
		return nil, err
	}
	return Params{"exitCode": cmd.ProcessState.ExitCode(), "stdout": string(stdout), "stderr": string(stderr)}, nil
}
