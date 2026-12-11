package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
	"scriptpanel/internal/webui"
)

const webPoll = 150 * time.Millisecond

type webInstance struct {
	PID             int
	URL, ID, Config string
}

type webReply struct {
	Instance webInstance
	Error    string
}

func webLogPath() (string, error) {
	path, err := settings.DefaultPath()
	return filepath.Join(filepath.Dir(path), "scriptpanel-web.log"), err
}

// 同一用户可用多份配置运行独立实例；修改配置内容、监听端口或当前目录不会改变实例身份。
func webStateDir(config string) (string, error) {
	defaultPath, err := settings.DefaultPath()
	if err != nil {
		return "", err
	}
	if config == "" {
		config = defaultPath
	}
	config, err = filepath.Abs(config)
	if err != nil {
		return "", err
	}
	uid, err := webUserID()
	if err != nil {
		return "", err
	}
	key := config
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	digest := sha256.Sum256([]byte(uid + "\x00" + key))
	return filepath.Join(filepath.Dir(defaultPath), "cache", "web", hex.EncodeToString(digest[:])), nil
}

// 文件由操作系统锁定，进程异常退出时也会自动释放；锁文件始终保留以免不同进程打开不同的 inode。
func tryWebLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	locked, err := lockWebFile(f)
	if err != nil || !locked {
		f.Close()
		return nil, err
	}
	return f, nil
}

func waitWebLock(ctx context.Context, path string) (*os.File, error) {
	for {
		f, err := tryWebLock(path)
		if err != nil || f != nil {
			return f, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(webPoll):
		}
	}
}

func readWebInstance(dir string) (*webInstance, error) {
	f, err := tryWebLock(filepath.Join(dir, "instance.lock"))
	if err != nil {
		return nil, err
	}
	if f != nil {
		f.Close()
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "instance.json"))
	if err != nil {
		return nil, err
	}
	var info webInstance
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func runWeb(ctx context.Context, opts cliOptions, args []string, logger *logging.Logger) error {
	if opts.foreground {
		logger.Logf(logging.Info, "%s", settings.PrivilegeLabel("en"))
		return webui.Serve(ctx, opts.Config, opts.sourcesOverride(), logger, nil)
	}
	logPath, err := webLogPath()
	if err != nil {
		return err
	}
	if opts.webCommand == "logs" {
		return showWebLog(ctx, logPath, opts.follow, os.Stdout)
	}
	dir, err := webStateDir(opts.configFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// 序列化同一配置的命令，确保重启的停止与再次启动之间不会被另一个 start 抢占。
	command, err := waitWebLock(ctx, filepath.Join(dir, "command.lock"))
	if err != nil {
		return err
	}
	defer command.Close()
	current, err := readWebInstance(dir)
	if err != nil {
		return err
	}
	message := func(key string) string { return i18n.Text(opts.UILocale, "cli.web."+key) }
	switch opts.webCommand {
	case "status":
		if current == nil {
			fmt.Println(message("notRunning"))
			return nil
		}
		fmt.Printf("%s %s (PID %d)\n", message("running"), current.URL, current.PID)
		fmt.Printf("%s %s\n%s %s\n", message("config"), current.Config, message("log"), logPath)
		return nil
	case "stop", "restart":
		if current != nil {
			if err := os.WriteFile(filepath.Join(dir, "stop"), []byte(current.ID), 0600); err != nil {
				return err
			}
			// 工作进程等待回滚完成后才会释放 instance.lock。
			f, err := waitWebLock(ctx, filepath.Join(dir, "instance.lock"))
			if err != nil {
				return err
			}
			f.Close()
			fmt.Println(message("stopped"))
		} else if opts.webCommand == "stop" {
			fmt.Println(message("notRunning"))
		}
		if opts.webCommand == "stop" {
			return nil
		}
	default:
		if current != nil {
			fmt.Printf("%s %s (PID %d)\n", message("alreadyRunning"), current.URL, current.PID)
			return nil
		}
	}
	info, err := startWebWorker(ctx, args, logPath)
	if err != nil {
		return err
	}
	fmt.Printf("%s %s (PID %d)\n", message("running"), info.URL, info.PID)
	return nil
}

func startWebWorker(ctx context.Context, args []string, logPath string) (webInstance, error) {
	var result webReply
	executable, err := os.Executable()
	if err != nil {
		return result.Instance, err
	}
	output, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return result.Instance, err
	}
	defer output.Close()
	cmd := exec.Command(executable, append([]string{"__web-worker"}, args...)...)
	cmd.SysProcAttr = detachedProcess()
	cmd.Stderr = output
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return result.Instance, err
	}
	defer pipe.Close()
	if err := cmd.Start(); err != nil {
		return result.Instance, err
	}
	// 子进程仅用 stdout 回报一次启动结果。其余输出独立于调用终端。
	interrupt := context.AfterFunc(ctx, func() { pipe.Close() })
	err = json.NewDecoder(pipe).Decode(&result)
	interrupt()
	if err != nil {
		// 此处持有刚刚启动的子进程句柄，尚未收到它的就绪确认。
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return result.Instance, ctx.Err()
		}
		return result.Instance, fmt.Errorf("web worker exited before reporting readiness (see %s): %w", logPath, err)
	}
	if result.Error != "" {
		_ = cmd.Wait()
		return result.Instance, errors.New(result.Error)
	}
	return result.Instance, cmd.Process.Release()
}

func webWorker(args []string) int {
	if err := serveWebWorker(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = json.NewEncoder(os.Stdout).Encode(webReply{Error: err.Error()})
		return 1
	}
	return 0
}

func serveWebWorker(args []string) error {
	opts, err := parseOptions(args)
	if err != nil {
		return err
	}
	if opts.action != "web" {
		return errors.New("expected web command")
	}
	dir, err := webStateDir(opts.configFile)
	if err != nil {
		return err
	}
	lease, err := tryWebLock(filepath.Join(dir, "instance.lock"))
	if err != nil {
		return err
	}
	if lease == nil {
		return errors.New("web instance already running")
	}
	defer lease.Close()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	info := webInstance{PID: os.Getpid(), ID: hex.EncodeToString(nonce[:]), Config: opts.Config.SourcePath()}
	statePath, stopPath := filepath.Join(dir, "instance.json"), filepath.Join(dir, "stop")
	defer os.Remove(statePath)
	defer os.Remove(stopPath)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	logger := logging.New(os.Stderr, "ScriptPanel ", log.LstdFlags)
	if err := logger.SetLevel(opts.LogLevel); err != nil {
		return err
	}
	logger.Logf(logging.Info, "%s", settings.PrivilegeLabel("en"))
	return webui.Serve(ctx, opts.Config, opts.sourcesOverride(), logger, func(addr net.Addr) error {
		info.URL = "http://" + addr.String()
		data, err := json.Marshal(info)
		if err != nil {
			return err
		}
		if err := os.WriteFile(statePath, data, 0600); err != nil {
			return err
		}
		if err := json.NewEncoder(os.Stdout).Encode(webReply{Instance: info}); err != nil {
			return err
		}
		os.Stdout.Close()
		go func() {
			ticker := time.NewTicker(webPoll)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if data, err := os.ReadFile(stopPath); err == nil && string(data) == info.ID {
						cancel()
						return
					}
				}
			}
		}()
		return nil
	})
}
