package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

type cliOptions struct {
	settings.Config
	action, toolID, functionID, answerFile string
	webCommand, configFile                 string
	foreground, follow                     bool
	dryRun                                 bool
	rules                                  *string
}

func (o cliOptions) sourcesOverride() []string {
	if o.rules == nil {
		return nil
	}
	if *o.rules == "" {
		return []string{}
	}
	return []string{*o.rules}
}

func help(action string) {
	if action == "" || action == "list" {
		fmt.Println("Usage: scriptpanel [--config FILE] list [--rules SOURCE] [--lang LANG]")
	}
	if action == "" || action == "run" {
		fmt.Println("Usage: scriptpanel [--config FILE] run --tool ID --function ID [options]")
	}
	if action == "" || action == "web" {
		fmt.Println("Usage: scriptpanel [--config FILE] web [start|status|stop|restart|logs] [options]")
	}
	levels := logging.Names()
	fmt.Printf(`
  --config FILE   Read a JSON config. May appear before or after the command.
  --rules SOURCE  Use a YAML file, a directory, a GitHub repository name,
                  owner/repository, or a GitHub URL. Append @branch or @tag to a
                  repository name, e.g. owner/repository@feature/menu.
  --lang LANG     Override the interface and rule languages for this command.
  --log-level LVL Set the log threshold (%s). Default: %s.
  -h, --help      Show this help.
`, strings.Join(levels, ", "), levels[logging.Info])
	if action == "" || action == "run" {
		fmt.Println(`
Run options:
  --tool ID       Select the tool.
  --function ID   Select the function within the tool.
  --answers FILE  Read JSON form answers grouped by step ID.
  --dry-run       List steps in the function and its template calls, including
                  conditions and rollback, without running the workflow.`)
	}
	if action == "" || action == "web" {
		fmt.Println(`
Web options:
  web, web start  Start in the background and print the listening address.
  web status      Show the instance for this user and configuration file.
  web stop        Stop the instance and wait for active work to finish rollback.
  web restart     Stop, then start with the current config and command options.
  web logs [-f]   Show the last 50 log lines. Use -f to follow, Ctrl+C to leave.
  --foreground    Serve in this terminal (independent of background management).
  --listen ADDR   Override web.listen (default 127.0.0.1:8080).
                  Configure web.password before starting the server.
                  The default web.username is admin.`)
	}
	fmt.Println(`
Paths on the command line are relative to the current working directory.
Use ruleDirectory for local rules and githubRepository for GitHub in a config.
Set uiLanguage for the interface and lang for rule text.
Relative ruleDirectory paths are resolved from that config's directory.
ScriptPanel first looks for scriptpanel.json beside the executable (beside the
.app bundle on macOS). Only if it is missing does ScriptPanel check the user
configuration directory. An unreadable or invalid config reports an error.
If both files are missing, built-in defaults apply. An explicit --config reads
only the selected file.
For private GitHub repositories, use a saved token, GH_TOKEN or GITHUB_TOKEN.
Exit status: 0 on success or help, 1 on error or cancellation.`)
	if path, err := settings.DefaultPath(); err == nil {
		fmt.Printf("Default config path: %s\n", path)
	}
	if path, err := settings.PreferencesPath(); err == nil {
		fmt.Printf("Fallback config path: %s\n", path)
	}
}

func optionSet(command string, configPath *string, logLevel **string) *flag.FlagSet {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Func("log-level", "Log threshold", func(value string) error {
		*logLevel = &value
		return nil
	})
	fs.Func("config", "JSON configuration file", func(path string) error {
		if path == "" {
			return errors.New("expected a file path")
		}
		*configPath = path
		return nil
	})
	return fs
}

func parseOptions(args []string) (cliOptions, error) {
	var opts cliOptions
	var configPath string
	var logLevel *string
	root := optionSet("scriptpanel", &configPath, &logLevel)
	if err := root.Parse(args); err != nil {
		return opts, err
	}
	opts.action = root.Arg(0)
	if opts.action == "" {
		return opts, flag.ErrHelp
	}
	if opts.action != "run" && opts.action != "list" && opts.action != "web" {
		cfg, _ := settings.LoadFrom(configPath)
		return opts, fmt.Errorf(i18n.Text(cfg.UILocale, "cli.options.unknownCommand"), opts.action)
	}
	fs := optionSet(opts.action, &configPath, &logLevel)
	rules := fs.String("rules", "", "Rule source")
	lang := fs.String("lang", "", "Preferred language")
	var listen string
	if opts.action == "web" {
		opts.webCommand = "start"
		fs.BoolVar(&opts.foreground, "foreground", false, "Serve in this terminal")
		fs.BoolVar(&opts.follow, "f", false, "Follow the web log")
		fs.StringVar(&listen, "listen", "", "HTTP listen address")
	}
	if opts.action == "run" {
		fs.StringVar(&opts.toolID, "tool", "", "Tool ID")
		fs.StringVar(&opts.functionID, "function", "", "Function ID")
		fs.StringVar(&opts.answerFile, "answers", "", "JSON form answers")
		fs.BoolVar(&opts.dryRun, "dry-run", false, "Preview the workflow")
	}
	if err := fs.Parse(root.Args()[1:]); err != nil {
		return opts, err
	}
	if opts.action == "web" && fs.NArg() > 0 {
		opts.webCommand = fs.Arg(0)
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return opts, err
		}
	}
	opts.configFile = configPath
	cfg, err := settings.LoadFrom(configPath)
	manageOnly := opts.webCommand == "status" || opts.webCommand == "stop" || opts.webCommand == "logs"
	if err != nil && !manageOnly {
		return opts, err
	}
	opts.Config = cfg
	if opts.action == "web" {
		switch opts.webCommand {
		case "start", "restart", "status", "stop", "logs":
		default:
			return opts, fmt.Errorf(i18n.Text(cfg.UILocale, "cli.options.unknownCommand"), opts.webCommand)
		}
		if opts.foreground && opts.webCommand != "start" || opts.follow && opts.webCommand != "logs" {
			return opts, errors.New(i18n.Text(cfg.UILocale, "cli.web.invalidOptions"))
		}
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "listen":
			opts.Web.Listen = listen
		case "rules":
			opts.rules = rules
		case "lang":
			opts.Lang = *lang
			opts.UILocale = i18n.Resolve(*lang)
		}
	})
	if logLevel != nil {
		opts.LogLevel, err = logging.NormalizeLevel(*logLevel)
		if err != nil {
			return opts, fmt.Errorf(i18n.Text(opts.UILocale, "cli.options.invalidLogLevel"), strings.Join(logging.Names(), ", "))
		}
	}
	if fs.NArg() != 0 {
		return opts, fmt.Errorf(i18n.Text(opts.UILocale, "cli.options.unexpectedArgument"), fs.Arg(0))
	}
	if opts.action == "run" && (opts.toolID == "" || opts.functionID == "") {
		return opts, errors.New(i18n.Text(opts.UILocale, "cli.options.missingFunction"))
	}
	return opts, nil
}

func printPreview(f engine.Function, templates map[string]*engine.Template, lang, uiLocale string) {
	ui := terminal{lang: uiLocale}
	fmt.Printf("[%s] %s\n", ui.label("cli.preview.heading"), engine.Localized(f.Title, lang))
	// 模板引用及循环已在加载规则时校验。每个调用点都有独立的步骤路径。
	var printSteps func(steps []engine.Step, prefix, indent string)
	printSteps = func(steps []engine.Step, prefix, indent string) {
		for _, s := range steps {
			action := s.Action
			if action == "use" {
				action = s.Tool
			} else if action == "call" {
				action = "call " + s.Call
			}
			id := prefix + s.ID
			fmt.Printf("%s%s  %s", indent, id, action)
			if title := engine.Localized(s.Title, lang); title != s.ID && title != "" {
				fmt.Printf("  %s", title)
			}
			if condition := s.When; condition != true {
				if expr, ok := condition.(map[string]any); ok {
					condition = expr["expr"]
				}
				fmt.Printf("  [%s %v]", ui.label("cli.preview.condition"), condition)
			}
			if s.RollbackFor != "" {
				fmt.Printf("  [%s %s / %s]", ui.label("cli.preview.rollback"), prefix+s.RollbackFor, strings.Join(s.RollbackStatuses, ", "))
			}
			fmt.Println()
			if s.Action == "call" {
				printSteps(templates[s.Call].Steps, id+".", indent+"  ")
			}
		}
	}
	printSteps(f.Steps, "", "  ")
}
