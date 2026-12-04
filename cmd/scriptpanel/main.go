package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
	"scriptpanel/internal/tools"
)

type inputLine struct {
	text string
	err  error
}
type terminal struct {
	log                 *logging.Logger
	answers             map[string]map[string]any
	lines               chan inputLine
	lang                string
	interactiveProgress bool
	showingProgress     bool
}

func (t *terminal) read(ctx context.Context) (string, error) {
	if t.lines == nil {
		t.lines = make(chan inputLine)
		go func() {
			defer close(t.lines)
			reader := bufio.NewReader(os.Stdin)
			for {
				text, err := reader.ReadString('\n')
				if text != "" {
					select {
					case t.lines <- inputLine{text: strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")}:
					case <-ctx.Done():
						return
					}
				}
				if err != nil {
					if err != io.EOF {
						select {
						case t.lines <- inputLine{err: err}:
						case <-ctx.Done():
						}
					}
					return
				}
			}
		}()
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case l, ok := <-t.lines:
		if !ok {
			return "", context.Canceled
		}
		return l.text, l.err
	}
}

func (t *terminal) label(zh, en string) string {
	if strings.HasPrefix(strings.ToLower(t.lang), "zh") {
		return zh
	}
	return en
}

var inlineBreaks = strings.NewReplacer("\r\n", ", ", "\n", ", ", "\r", ", ")

func (t *terminal) showField(f engine.Field, index, total int) {
	fmt.Fprintf(os.Stderr, "\n[%d/%d] %s", index+1, total, inlineBreaks.Replace(f.Title))
	if f.Value != nil {
		fmt.Fprintf(os.Stderr, " | %s %s", t.label("默认值", "Default"), inlineBreaks.Replace(fmt.Sprint(f.Value)))
	}
	var hint string
	switch f.Kind {
	case "textarea":
		hint = t.label("单独输入 . 后回车结束", "Enter . on its own line to finish")
	case "bool":
		hint = t.label("输入 y 或 n。", "Enter y or n.")
	case "select":
		hint = t.label("输入选项序号。", "Enter an option number.")
	case "multiSelect":
		hint = t.label("用英文逗号分隔选项序号，如 1,2。", "Separate option numbers with commas, e.g. 1,2.")
	case "file":
		if f.Multiple {
			hint = t.label("输入一个路径或 JSON 路径数组。", "Enter one path or a JSON array of paths.")
		}
	}
	if hint != "" {
		fmt.Fprintf(os.Stderr, " | %s %s", t.label("提示", "Hint"), hint)
	}
	fmt.Fprintln(os.Stderr)
	for i, choice := range f.Options {
		fmt.Fprintf(os.Stderr, "    %d. %s\n", i+1, inlineBreaks.Replace(choice.Label))
	}
}

func (t *terminal) readMultiline(ctx context.Context, f engine.Field) (any, error) {
	var lines []string
	for {
		line, err := t.read(ctx)
		if err != nil {
			return nil, err
		}
		if line == "." {
			return strings.Join(lines, "\n"), nil
		}
		if len(lines) == 0 && line == "" {
			return f.Value, nil
		}
		lines = append(lines, line)
		fmt.Fprint(os.Stderr, "  > ")
	}
}

func (t *terminal) field(ctx context.Context, f engine.Field) (any, error) {
	fmt.Fprint(os.Stderr, "  > ")
	if f.Kind == "textarea" {
		return t.readMultiline(ctx, f)
	}
	line, err := t.read(ctx)
	if err != nil {
		return nil, err
	}
	if line == "" {
		return f.Value, nil
	}
	option := func(s string) (any, error) {
		i, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || i < 1 || i > len(f.Options) {
			return nil, errors.New("选项序号无效")
		}
		return f.Options[i-1].Value, nil
	}
	switch f.Kind {
	case "bool":
		switch strings.ToLower(line) {
		case "y", "yes", "true", "1":
			return true, nil
		case "n", "no", "false", "0":
			return false, nil
		}
		return nil, errors.New("请输入 y 或 n")
	case "number":
		if i, err := strconv.ParseInt(line, 10, 64); err == nil {
			return i, nil
		}
		return strconv.ParseFloat(line, 64)
	case "select":
		return option(line)
	case "multiSelect":
		values := []any{}
		for _, s := range strings.Split(line, ",") {
			v, err := option(s)
			if err != nil {
				return nil, err
			}
			values = append(values, v)
		}
		return values, nil
	case "file":
		if f.Multiple {
			if !strings.HasPrefix(line, "[") {
				return []any{line}, nil
			}
			var values []any
			err := json.Unmarshal([]byte(line), &values)
			return values, err
		}
	}
	return line, nil
}

func (t *terminal) Form(ctx context.Context, id, title string, fields []engine.Field) (map[string]any, error) {
	if t.answers != nil {
		return engine.Submit(fields, t.answers[id])
	}
	fmt.Fprintf(os.Stderr, "\n[%s] %s", t.label("表单", "Form"), inlineBreaks.Replace(title))
	for _, f := range fields {
		if f.Value != nil {
			fmt.Fprintf(os.Stderr, " | %s %s", t.label("提示", "Hint"), t.label("首行回车可沿用默认值", "Press Enter on the first line to keep the default"))
			break
		}
	}
	fmt.Fprintln(os.Stderr)
	values := map[string]any{}
	for i, f := range fields {
		t.showField(f, i, len(fields))
		for {
			value, err := t.field(ctx, f)
			if errors.Is(err, context.Canceled) {
				return nil, err
			}
			if err == nil {
				var normalized map[string]any
				normalized, err = engine.Submit([]engine.Field{f}, map[string]any{f.Key: value})
				if err == nil {
					values[f.Key] = normalized[f.Key]
					break
				}
			}
			fmt.Fprintf(os.Stderr, "  %s  %v\n", t.label("错误", "Error"), err)
		}
	}
	return values, nil
}
func (t *terminal) Progress(id, title, status string) {
	if t.showingProgress {
		fmt.Fprintln(os.Stderr)
		t.showingProgress = false
	}
	t.log.Logf(logging.Debug, "步骤 %s (%s)", id, status)
}

func (t *terminal) downloadProgress(done, total int64) {
	if !t.log.Enabled(logging.Info) {
		return
	}
	label := "Downloaded"
	if strings.HasPrefix(strings.ToLower(t.lang), "zh") {
		label = "已下载"
	}
	message := fmt.Sprintf("%s %d B", label, done)
	if total >= 0 {
		percent := 100.0
		if total > 0 {
			percent = float64(done) * 100 / float64(total)
		}
		message = fmt.Sprintf("%s %d / %d B (%.1f%%)", label, done, total, percent)
	}
	if t.interactiveProgress {
		fmt.Fprintf(os.Stderr, "\r%s", message)
		t.showingProgress = true
	} else {
		t.log.Logf(logging.Info, "%s", message)
	}
}

var errReported = errors.New("command failed")

func execute(args []string) error {
	cliLog := logging.New(os.Stderr, "", 0)
	if len(args) == 0 {
		cfg, err := settings.Load()
		if err != nil {
			return err
		}
		if err := cliLog.SetLevel(cfg.LogLevel); err != nil {
			return err
		}
		cliLog.Logf(logging.Info, "%s", settings.PrivilegeLabel(cfg.Lang))
		help("")
		return nil
	}
	opts, err := parseOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		help(opts.action)
		return nil
	}
	if err != nil {
		return err
	}
	if err := cliLog.SetLevel(opts.LogLevel); err != nil {
		return err
	}
	cliLog.Logf(logging.Info, "%s", settings.PrivilegeLabel(opts.Lang))
	sources := opts.Sources()
	if opts.rules != nil {
		sources = nil
		if *opts.rules != "" {
			sources = []string{*opts.rules}
		}
	}
	if len(sources) == 0 {
		message := "No rule source selected. Use --rules or set ruleDirectory or githubRepository in the configuration file."
		if strings.HasPrefix(strings.ToLower(opts.Lang), "zh") {
			message = "尚未选择规则来源。请使用 --rules 指定，或在配置文件中设置 ruleDirectory 或 githubRepository。"
		}
		if opts.action == "run" {
			return errors.New(message)
		}
		fmt.Fprintln(os.Stderr, message)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	access := engine.GitHubAccess{Token: opts.GitHubToken, Proxy: opts.GitHubProxy, ProxyPrivate: opts.GitHubProxyPrivate}
	loaded := access.LoadSources(ctx, sources)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	level := logging.Warn
	if loaded.Loaded == 0 {
		level = logging.Error
	}
	for _, issue := range loaded.Issues {
		cliLog.Logf(level, "加载规则: %s", engine.DiagnosticText(issue))
	}
	if loaded.Loaded == 0 {
		return errReported
	}
	for _, rule := range loaded.Rules {
		if opts.action == "list" {
			fmt.Printf("%s  %s\n", rule.ID, engine.Localized(rule.Title, opts.Lang))
			for _, group := range rule.FunctionGroups() {
				label := group.Name
				if label == "" {
					label = "Default"
					if strings.HasPrefix(strings.ToLower(opts.Lang), "zh") {
						label = "默认组"
					}
				}
				fmt.Printf("  %s\n", label)
				for _, f := range group.Functions {
					fmt.Printf("    %s  %s\n", f.ID, engine.Localized(f.Title, opts.Lang))
				}
			}
			continue
		}
		if rule.ID != opts.toolID {
			continue
		}
		for _, f := range rule.Functions {
			if f.ID == opts.functionID {
				if opts.dryRun {
					printPreview(f, rule.Templates, opts.Lang)
					return nil
				}
				stderrInfo, _ := os.Stderr.Stat()
				ui := &terminal{lang: opts.Lang, log: cliLog, interactiveProgress: stderrInfo != nil && stderrInfo.Mode()&os.ModeCharDevice != 0}
				if opts.answerFile != "" {
					data, err := os.ReadFile(opts.answerFile)
					if err != nil {
						return err
					}
					if err = json.Unmarshal(data, &ui.answers); err != nil {
						return fmt.Errorf("%s: %w", opts.answerFile, err)
					}
					if ui.answers == nil {
						return fmt.Errorf("%s: 答案文件必须是 JSON 对象", opts.answerFile)
					}
				}
				native := tools.New()
				native.OnDownloadProgress = ui.downloadProgress
				native.OnDiagnostic = func(level logging.Level, message string) { cliLog.Logf(level, "%s", message) }
				cliLog.Logf(logging.Info, "开始功能 %s", f.ID)
				result := engine.Run(ctx, f, opts.Lang, ui, native)
				for _, msg := range result.Diagnostics {
					cliLog.Logf(logging.Error, "%s", msg)
				}
				cliLog.Logf(logging.Info, "结束功能 %s (%s)", f.ID, result.Status)
				if result.Status != "success" {
					if result.Message == "" {
						return errReported
					}
					return fmt.Errorf("%s: %s", result.Status, result.Message)
				}
				fmt.Println(result.Message)
				return nil
			}
		}
	}
	if opts.action == "run" {
		return fmt.Errorf("当前平台找不到功能 %s/%s", opts.toolID, opts.functionID)
	}
	return nil
}
func main() {
	if err := execute(os.Args[1:]); err != nil {
		if !errors.Is(err, errReported) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
