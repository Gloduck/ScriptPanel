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
	"syscall"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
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

func (t *terminal) label(key string) string {
	return i18n.Text(t.lang, key)
}

var inlineBreaks = strings.NewReplacer("\r\n", ", ", "\n", ", ", "\r", ", ")

func (t *terminal) showField(f engine.Field, index, total int) {
	fmt.Fprintf(os.Stderr, "\n[%d/%d] %s", index+1, total, inlineBreaks.Replace(f.Title))
	if f.Value != nil {
		fmt.Fprintf(os.Stderr, " | %s %s", t.label("cli.form.defaultValue"), inlineBreaks.Replace(fmt.Sprint(f.Value)))
	}
	var hint string
	switch f.Kind {
	case "textarea":
		hint = t.label("cli.form.finishMultiline")
	case "bool":
		hint = t.label("cli.form.enterBoolean")
	case "select":
		hint = t.label("cli.form.chooseOptionNumber")
	case "multiSelect":
		hint = t.label("cli.form.chooseMultipleOptionNumbers")
	case "file":
		if f.Multiple {
			hint = t.label("cli.form.enterPaths")
		}
	}
	if hint != "" {
		fmt.Fprintf(os.Stderr, " | %s %s", t.label("cli.form.hint"), hint)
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
			return nil, errors.New(t.label("cli.form.invalidOptionNumber"))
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
		return nil, errors.New(t.label("cli.form.invalidBoolean"))
	case "number":
		if i, err := strconv.ParseInt(line, 10, 64); err == nil {
			return i, nil
		}
		value, err := strconv.ParseFloat(line, 64)
		if err != nil {
			return nil, errors.New(t.label("cli.form.invalidNumber"))
		}
		return value, nil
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
			if err := json.Unmarshal([]byte(line), &values); err != nil {
				return nil, errors.New(t.label("cli.form.invalidPathList"))
			}
			return values, nil
		}
	}
	return line, nil
}

func (t *terminal) Form(ctx context.Context, id, title string, fields []engine.Field) (map[string]any, error) {
	if t.answers != nil {
		return engine.SubmitLocalized(fields, t.answers[id], t.lang)
	}
	fmt.Fprintf(os.Stderr, "\n[%s] %s", t.label("cli.form.heading"), inlineBreaks.Replace(title))
	for _, f := range fields {
		if f.Value != nil {
			fmt.Fprintf(os.Stderr, " | %s %s", t.label("cli.form.hint"), t.label("cli.form.keepDefault"))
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
				normalized, err = engine.SubmitLocalized([]engine.Field{f}, map[string]any{f.Key: value}, t.lang)
				if err == nil {
					values[f.Key] = normalized[f.Key]
					break
				}
			}
			fmt.Fprintf(os.Stderr, "  %s  %v\n", t.label("cli.form.error"), err)
		}
	}
	return values, nil
}
func (t *terminal) Progress(id, title, status string) {
	if t.showingProgress {
		fmt.Fprintln(os.Stderr)
		t.showingProgress = false
	}
	t.log.Logf(logging.Debug, logging.StepProgress, id, status)
}

func (t *terminal) downloadProgress(done, total int64) {
	if !t.log.Enabled(logging.Info) {
		return
	}
	label := "Downloaded"
	if t.interactiveProgress {
		label = t.label("cli.progress.downloaded")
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
		cliLog.Logf(logging.Info, "%s", settings.PrivilegeLabel("en"))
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if opts.action == "web" {
		return runWeb(ctx, opts, args, cliLog)
	}
	cliLog.Logf(logging.Info, "%s", settings.PrivilegeLabel("en"))
	override := opts.sourcesOverride()
	sources := opts.Sources()
	if override != nil {
		sources = override
	}
	if len(sources) == 0 {
		message := i18n.Text(opts.UILocale, "cli.sources.notSelected")
		if opts.action == "run" {
			return errors.New(message)
		}
		fmt.Fprintln(os.Stderr, message)
		return nil
	}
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
		cliLog.Logf(level, logging.LoadRulesError, engine.DiagnosticLogText(issue))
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
					label = i18n.Text(opts.UILocale, "cli.list.defaultGroup")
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
					printPreview(f, rule.Templates, opts.Lang, opts.UILocale)
					return nil
				}
				stderrInfo, _ := os.Stderr.Stat()
				ui := &terminal{lang: opts.UILocale, log: cliLog, interactiveProgress: stderrInfo != nil && stderrInfo.Mode()&os.ModeCharDevice != 0}
				if opts.answerFile != "" {
					data, err := os.ReadFile(opts.answerFile)
					if err != nil {
						return err
					}
					if err = json.Unmarshal(data, &ui.answers); err != nil {
						return fmt.Errorf("%s: %w", opts.answerFile, err)
					}
					if ui.answers == nil {
						return fmt.Errorf(ui.label("cli.run.invalidAnswers"), opts.answerFile)
					}
				}
				native := tools.New()
				native.OnDownloadProgress = ui.downloadProgress
				native.OnDiagnostic = func(level logging.Level, message string) { cliLog.Logf(level, "%s", message) }
				cliLog.Logf(logging.Info, logging.FunctionStarted, f.ID)
				result := engine.RunLocalized(ctx, f, opts.Lang, opts.UILocale, ui, native)
				for _, msg := range result.Diagnostics {
					cliLog.Logf(logging.Error, "%s", msg)
				}
				cliLog.Logf(logging.Info, logging.FunctionFinished, f.ID, result.Status)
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
		return fmt.Errorf(i18n.Text(opts.UILocale, "cli.run.functionNotFound"), opts.toolID, opts.functionID)
	}
	return nil
}
func main() {
	if len(os.Args) > 1 && os.Args[1] == "__web-worker" {
		os.Exit(webWorker(os.Args[2:]))
	}
	if err := execute(os.Args[1:]); err != nil {
		if !errors.Is(err, errReported) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
