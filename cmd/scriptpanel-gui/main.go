package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
	"scriptpanel/internal/shortcut"
	"scriptpanel/internal/tools"
)

//go:embed assets/scriptpanel.png
var applicationIcon []byte

//go:embed assets/github.svg
var githubSVG []byte

var githubIcon = theme.NewThemedResource(fyne.NewStaticResource("github.svg", githubSVG))

type catalogueSelection struct {
	source   string
	rules    []engine.Rule
	selected int
}

type desktop struct {
	window                            fyne.Window
	cfg                               settings.Config
	lang                              string
	uiLocale, langOverride            string
	activeSource, sourceMessage       string
	singleFile                        bool
	title                             *widget.Label
	authorize                         *widget.Button
	rules                             []engine.Rule
	selected                          int
	toolList                          *widget.List
	sourceButtons                     *fyne.Container
	catalogue                         fyne.CanvasObject
	runPage, sources                  *fyne.Container
	groups, fields                    *fyne.Container
	description, sourceStatus, status *widget.Label
	active, outcome, downloaded       *widget.Label
	progress                          *widget.ProgressBar
	stop, stopLoading, back           *widget.Button
	runScroll                         *container.Scroll
	launcher                          *widget.Button
	browseDir                         string
	dismissPicker                     func()
	cancel                            context.CancelFunc
	sourceCtx                         context.Context
	cancelSource                      context.CancelFunc
	beforeLoad                        *catalogueSelection
	closing                           bool
}

func (d *desktop) interfaceLocale() string {
	if d.uiLocale != "" {
		return d.uiLocale
	}
	return d.lang
}
func (d *desktop) tr(key string) string { return i18n.Text(d.interfaceLocale(), key) }

func (d *desktop) setSourceMessage(key string) {
	d.sourceMessage = key
	setLabel(d.sourceStatus, d.tr(key))
}

func (d *desktop) content() fyne.CanvasObject {
	title := widget.NewLabelWithStyle("ScriptPanel", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	title.SizeName = theme.SizeNameHeadingText
	d.title = title
	d.sources = container.NewHBox()
	if d.singleFile {
		d.sources.Hide()
	} else {
		d.sources.Add(widget.NewButtonWithIcon(d.tr("main.open_rule"), theme.DocumentIcon(), func() {
			d.pickSource(engine.Field{Title: d.tr("main.choose_rule"), Kind: "file", Mode: "file", Extensions: []string{".yaml", ".yml"}, Required: true})
		}))
		d.sources.Add(widget.NewButtonWithIcon(d.tr("main.open_folder"), theme.FolderOpenIcon(), func() {
			d.pickSource(engine.Field{Title: d.tr("main.choose_folder"), Kind: "file", Mode: "directory", Required: true})
		}))
		d.sources.Add(widget.NewButtonWithIcon("GitHub", githubIcon, d.openGitHub))
		d.sources.Add(widget.NewButtonWithIcon(d.tr("shortcuts.title"), theme.ComputerIcon(), d.openShortcuts))
		d.sources.Add(widget.NewButtonWithIcon(d.tr("settings.title"), theme.SettingsIcon(), d.openSettings))
	}
	title.Truncation = fyne.TextTruncateEllipsis
	header := container.NewBorder(nil, nil, nil, widget.NewLabel(settings.PrivilegeLabel(d.interfaceLocale())), title)
	if !d.singleFile {
		header = container.NewVBox(header, d.sources)
	}
	d.toolList = widget.NewList(func() int { return len(d.rules) }, func() fyne.CanvasObject {
		return widget.NewLabel("")
	}, func(id widget.ListItemID, obj fyne.CanvasObject) {
		rule := d.rules[id]
		obj.(*widget.Label).SetText(engine.Localized(rule.Title, d.lang))
	})
	d.toolList.OnSelected = func(i widget.ListItemID) {
		if !d.runPage.Visible() && d.cancelSource == nil {
			d.selectTool(i)
		} else if i != d.selected {
			d.toolList.Select(d.selected)
		}
	}
	d.description = widget.NewLabel("")
	d.description.Wrapping = fyne.TextWrapWord
	d.sourceStatus = widget.NewLabel("")
	d.sourceStatus.Wrapping = fyne.TextWrapWord
	d.active = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	d.active.Wrapping = fyne.TextWrapWord
	d.active.SizeName = theme.SizeNameSubHeadingText
	d.outcome = widget.NewLabel("")
	d.outcome.Hide()
	d.status = widget.NewLabel("")
	d.status.Wrapping = fyne.TextWrapWord
	d.status.Selectable = true
	d.status.Hide()
	d.downloaded = widget.NewLabel("")
	d.downloaded.Hide()
	d.progress = widget.NewProgressBar()
	d.progress.Hide()
	d.groups = container.NewVBox()
	d.fields = container.NewVBox()
	d.stop = widget.NewButtonWithIcon(d.tr("common.cancel"), theme.CancelIcon(), d.cancelOperation)
	d.stopLoading = widget.NewButtonWithIcon(d.tr("common.cancel"), theme.CancelIcon(), d.cancelOperation)
	d.stopLoading.Hide()
	d.back = widget.NewButtonWithIcon(d.tr("common.back"), theme.NavigateBackIcon(), d.returnToCatalogue)
	d.sourceButtons = container.NewVBox()
	if d.singleFile {
		d.sourceButtons.Hide()
		d.toolList.Hide()
	} else {
		d.resetSourceChoices()
	}
	rulesTitle := widget.NewLabelWithStyle(d.tr("main.rules"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	sidebar := container.NewBorder(container.NewVBox(d.sourceButtons, rulesTitle), nil, nil, nil, d.toolList)
	d.authorize = widget.NewButton(d.tr("auth.retry"), nil)
	d.authorize.Hide()
	controls := container.NewHBox(layout.NewSpacer(), d.authorize, d.stopLoading)
	right := container.NewBorder(container.NewVBox(d.description, widget.NewSeparator()), controls, nil, nil,
		container.NewVScroll(container.NewVBox(d.sourceStatus, d.groups)))
	d.catalogue = container.NewPadded(right)
	if !d.singleFile {
		split := container.NewHSplit(sidebar, d.catalogue)
		split.Offset = 0.24
		d.catalogue = split
	}
	d.runScroll = container.NewVScroll(container.NewVBox(d.status, d.downloaded, d.progress, d.fields))
	runHeader := container.NewBorder(nil, nil, nil, container.NewHBox(d.outcome, d.stop, d.back), d.active)
	d.runPage = container.New(layout.NewCustomPaddedLayout(12, 12, 16, 16),
		container.NewBorder(container.NewVBox(runHeader, widget.NewSeparator()), nil, nil, nil, d.runScroll))
	d.runPage.Hide()
	return container.NewBorder(container.NewVBox(header, widget.NewSeparator()), nil, nil, nil, container.NewStack(d.catalogue, d.runPage))
}

func setLabel(label *widget.Label, text string) {
	label.SetText(text)
	if text == "" {
		label.Hide()
	} else {
		label.Show()
	}
}

func (d *desktop) showSourceButtons(active string) {
	d.activeSource = active
	d.sourceButtons.RemoveAll()
	for _, source := range d.cfg.Sources() {
		label, icon := d.tr("main.local_source"), theme.FolderOpenIcon()
		if strings.Contains(source, "://") {
			label, icon = d.tr("main.github_source"), githubIcon
		}
		button := widget.NewButtonWithIcon(label, icon, func() { d.loadWithToken(source, d.cfg.GitHubToken) })
		button.Alignment = widget.ButtonAlignLeading
		if source == active {
			button.Importance = widget.HighImportance
		}
		d.sourceButtons.Add(button)
	}
	if len(d.sourceButtons.Objects) == 0 {
		d.sourceButtons.Hide()
	} else {
		d.sourceButtons.Show()
	}
}

func (d *desktop) resetSourceChoices() {
	d.showSourceButtons("")
	prompt := "main.choose_source"
	if d.sourceButtons.Visible() {
		prompt = "main.choose_configured_source"
	}
	d.setSourceMessage(prompt)
}

func (d *desktop) pickSource(f engine.Field) {
	local := d.cfg.RuleDirectory
	start := d.browseDir
	if start == "" || (f.Mode == "directory" && local != "") {
		start = local
	}
	d.pickPathsFrom(f, nil, start, func(paths []string) {
		if len(paths) == 1 {
			d.load(paths[0])
		}
	})
}

func (d *desktop) openGitHub() {
	repository := widget.NewEntry()
	repository.SetText(d.cfg.GitHubRepository)
	repository.SetPlaceHolder(d.tr("github.repository_hint"))
	repository.Validator = func(value string) error {
		if _, err := engine.GitHubSource(value); err != nil {
			return fmt.Errorf("%s", d.tr("github.invalid_repository"))
		}
		return nil
	}
	token := widget.NewPasswordEntry()
	token.SetText(d.cfg.GitHubToken)
	token.SetPlaceHolder(d.tr("auth.temporary"))
	form := dialog.NewForm(d.tr("github.open"), d.tr("common.open"), d.tr("common.cancel"),
		[]*widget.FormItem{
			widget.NewFormItem(d.tr("github.repository"), repository),
			widget.NewFormItem(d.tr("auth.token"), token),
		}, func(ok bool) {
			if ok {
				source, err := engine.GitHubSource(repository.Text)
				if err == nil {
					d.loadWithToken(source, token.Text)
				}
			}
			token.SetText("")
		}, d.window)
	size := d.window.Canvas().Size()
	form.Resize(fyne.NewSize(min(520, size.Width-16), min(220, size.Height-16)))
	form.Show()
	d.window.Canvas().Focus(repository)
}

func (d *desktop) returnToCatalogue() {
	if d.cancel != nil || !d.runPage.Visible() {
		return
	}
	d.closePicker()
	d.runPage.Hide()
	setLabel(d.status, "")
	if !d.singleFile {
		d.sources.Show()
	}
	d.catalogue.Show()
	if d.launcher != nil {
		d.window.Canvas().Focus(d.launcher)
		d.launcher = nil
	}
}

func (d *desktop) load(source string) {
	d.loadWithToken(engine.ResolveSource(source), d.cfg.GitHubToken)
}

func (d *desktop) applyPreferences(p settings.Preferences) error {
	cfg, err := d.cfg.SavePreferences(p)
	if err != nil {
		desktopLog.Logf(logging.Error, "Could not save settings: %s", engine.DiagnosticLogText(err))
		return err
	}
	previous := d.cfg
	d.cfg = cfg
	setDesktopLogLevel(cfg.LogLevel)
	sources := cfg.Sources()
	if d.langOverride == "" && cfg.UILocale != d.interfaceLocale() {
		d.refreshInterfaceLanguage(cfg.UILocale)
	}
	if !slices.Equal(sources, previous.Sources()) || (len(sources) > 0 && cfg.GitHubToken != previous.GitHubToken) {
		if d.cancelSource != nil {
			d.cancelOperation()
		}
		d.applyRules(nil)
		d.resetSourceChoices()
	}
	return nil
}

// 设置入口位于目录页；更换语言只重建控件，保留规则、选中项及正在运行的加载。
func (d *desktop) refreshInterfaceLanguage(locale string) {
	selected, active, message := d.selected, d.activeSource, d.sourceMessage
	d.uiLocale = locale
	d.window.SetContent(d.content())
	d.showSourceButtons(active)
	if selected >= 0 && selected < len(d.rules) {
		d.toolList.Select(selected)
		d.selectTool(selected)
	}
	if d.cancelSource != nil {
		d.groups.Hide()
		d.stopLoading.Show()
	}
	d.setSourceMessage(message)
}

func (d *desktop) loadWithToken(source, token string) {
	d.startLoad(source, token, true, false)
}

func (d *desktop) startLoad(source, token string, prompt, saveToken bool) {
	if d.runPage.Visible() || d.closing {
		return
	}
	if d.cancelSource != nil {
		d.cancelSource()
	} else {
		// 只在用户主动取消时恢复。连续切换来源共用最后一次成功加载的选择。
		d.beforeLoad = &catalogueSelection{source: d.activeSource, rules: d.rules, selected: d.selected}
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.sourceCtx, d.cancelSource = ctx, cancel
	d.applyRules(nil)
	if !d.singleFile {
		d.showSourceButtons(source)
	}
	d.groups.Hide()
	d.authorize.Hide()
	d.stopLoading.Show()
	d.setSourceMessage("main.loading")
	access := engine.GitHubAccess{Token: token, Proxy: d.cfg.GitHubProxy, ProxyPrivate: d.cfg.GitHubProxyPrivate}
	go func() {
		result := access.LoadSources(ctx, []string{source})
		if ctx.Err() != nil {
			return
		}
		fyne.Do(func() {
			if d.sourceCtx != ctx || d.closing {
				return
			}
			d.finishLoad(ctx, source, result)
			if result.Loaded > 0 && saveToken {
				d.saveAccessToken(token)
			} else if prompt && result.Loaded == 0 && slices.ContainsFunc(result.Issues, engine.IsGitHubAuthError) {
				d.askAccessToken(func(value string, save bool) { d.startLoad(source, value, false, save) })
			}
		})
	}()
}

func (d *desktop) finishLoad(ctx context.Context, source string, result engine.SourceLoad) {
	// 切换来源后，较慢的旧请求即使成功也不能覆盖当前选择。
	if d.sourceCtx != ctx || d.closing {
		return
	}
	d.cancelSource()
	d.sourceCtx, d.cancelSource = nil, nil
	d.beforeLoad = nil
	d.stopLoading.Hide()
	d.groups.Show()
	level := logging.Warn
	if result.Loaded == 0 {
		level = logging.Error
	}
	for _, issue := range result.Issues {
		desktopLog.Logf(level, logging.LoadRulesError, engine.DiagnosticLogText(issue))
	}
	if result.Loaded == 0 && len(result.Issues) > 0 {
		d.setSourceMessage("main.load_failed")
		if d.singleFile {
			switch {
			case slices.ContainsFunc(result.Issues, engine.IsGitHubAuthError):
				d.setSourceMessage("main.single_auth_failed")
				d.authorize.OnTapped = func() {
					d.askAccessToken(func(value string, save bool) { d.startLoad(source, value, false, save) })
				}
				d.authorize.Show()
			case strings.Contains(source, "://"):
				d.setSourceMessage("main.single_remote_failed")
			default:
				d.setSourceMessage("main.single_local_failed")
			}
		}
		return
	}
	if source != "" && !strings.Contains(source, "://") {
		d.browseDir = nearestDirectory(source)
	}
	if !d.singleFile && d.activeSource != source {
		d.showSourceButtons(source)
	}
	if d.singleFile && len(result.Rules) > 1 {
		d.applyRules(nil)
		d.setSourceMessage("main.single_required")
		return
	}
	d.applyRules(result.Rules)
	if len(result.Issues) > 0 {
		d.setSourceMessage("main.partial_load")
	}
}

func (d *desktop) applyRules(rules []engine.Rule) {
	d.rules = nil
	for _, r := range rules {
		if r.SupportsCurrentPlatform() {
			d.rules = append(d.rules, r)
		}
	}
	d.toolList.UnselectAll()
	d.toolList.Refresh()
	if len(d.rules) > 0 {
		if d.singleFile {
			d.selectTool(0)
		} else {
			d.toolList.Select(0)
		}
		return
	}
	d.selected = -1
	d.groups.RemoveAll()
	setLabel(d.description, "")
	if d.singleFile {
		d.title.SetText("ScriptPanel")
		d.window.SetTitle("ScriptPanel")
		d.setRuleIcon(engine.Rule{})
	}
	d.setSourceMessage("main.no_tools")
}

func (d *desktop) selectTool(i int) {
	if i < 0 || i >= len(d.rules) {
		return
	}
	d.selected = i
	r := d.rules[i]
	if d.singleFile {
		name := engine.Localized(r.Title, d.lang)
		if name == "" {
			name = r.ID
		}
		d.title.SetText(name)
		d.window.SetTitle(name)
		d.setRuleIcon(r)
	}
	setLabel(d.description, engine.Localized(r.Description, d.lang))
	d.groups.RemoveAll()
	for _, group := range r.FunctionGroups() {
		name := group.Name
		if name == "" {
			name = d.tr("main.default_group")
		}
		buttons := container.NewGridWithColumns(2)
		for _, fn := range group.Functions {
			var button *widget.Button
			button = widget.NewButton(engine.Localized(fn.Title, d.lang), func() { d.run(fn, button) })
			button.Alignment = widget.ButtonAlignLeading
			buttons.Add(button)
		}
		label := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		d.groups.Add(container.NewVBox(label, buttons))
	}
	d.setSourceMessage("")
}

func (d *desktop) resetProgress() {
	d.downloaded.Hide()
	d.progress.Hide()
}

func (d *desktop) cancelOperation() {
	d.closePicker()
	if d.cancelSource != nil {
		d.cancelSource()
		d.sourceCtx, d.cancelSource = nil, nil
		d.groups.Show()
		d.stopLoading.Hide()
		previous := d.beforeLoad
		d.beforeLoad = nil
		if previous != nil && !d.closing {
			if !d.singleFile {
				d.showSourceButtons(previous.source)
			}
			d.applyRules(previous.rules)
			if previous.selected > 0 {
				d.toolList.Select(previous.selected)
			}
		}
		d.setSourceMessage("main.load_cancelled")
		return
	}
	if d.cancel != nil {
		d.cancel()
		d.fields.RemoveAll()
		d.stop.Disable()
		setLabel(d.status, d.tr("main.cancelling"))
	}
}

func (d *desktop) showRun(title string, launcher *widget.Button) {
	d.launcher = launcher
	d.sources.Hide()
	d.catalogue.Hide()
	d.back.Hide()
	d.outcome.Hide()
	d.active.SetText(title)
	d.resetProgress()
	d.stop.Enable()
	d.stop.Show()
	setLabel(d.status, "")
	d.runPage.Show()
	d.runScroll.ScrollToTop()
	d.window.Canvas().Unfocus()
}

func (d *desktop) run(fn engine.Function, launcher *widget.Button) {
	if d.runPage.Visible() || d.cancelSource != nil || d.closing {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.showRun(engine.Localized(fn.Title, d.lang), launcher)
	desktopLog.Logf(logging.Info, logging.FunctionStarted, fn.ID)
	go func() {
		runtime := tools.New()
		runtime.OnDiagnostic = func(level logging.Level, message string) {
			desktopLog.Logf(level, "Function %s: %s", fn.ID, message)
		}
		runtime.OnDownloadProgress = func(done, total int64) {
			fyne.Do(func() {
				if ctx.Err() == nil {
					d.setProgress(done, total)
				}
			})
		}
		result := engine.RunLocalized(ctx, fn, d.lang, d.interfaceLocale(), &interaction{d}, runtime)
		for _, diagnostic := range result.Diagnostics {
			desktopLog.Logf(logging.Error, "Function %s: %s", fn.ID, diagnostic)
		}
		desktopLog.Logf(logging.Info, logging.FunctionFinished, fn.ID, result.Status)
		cancel()
		fyne.Do(func() {
			d.cancel = nil
			if d.closing {
				d.window.SetCloseIntercept(nil)
				d.window.Close()
				return
			}
			d.showResult(result)
		})
	}()
}

func (d *desktop) showResult(result engine.RunResult) {
	d.closePicker()
	d.fields.RemoveAll()
	d.stop.Hide()
	d.resetProgress()
	d.back.Show()
	setLabel(d.outcome, d.tr("state."+result.Status))
	setLabel(d.status, result.Message)
	d.runScroll.ScrollToTop()
	d.window.Canvas().Focus(d.back)
}

func (d *desktop) setProgress(done, total int64) {
	d.downloaded.Show()
	if total < 0 {
		d.progress.Hide()
		d.downloaded.SetText(fmt.Sprintf(d.tr("main.downloaded"), byteSize(done)))
		return
	}
	d.downloaded.SetText(fmt.Sprintf(d.tr("main.download_progress"), byteSize(done), byteSize(total)))
	fraction := 1.0
	if total > 0 {
		fraction = float64(done) / float64(total)
	}
	d.progress.SetValue(fraction)
	d.progress.Show()
}

func byteSize(size int64) string {
	for _, unit := range []struct {
		bytes int64
		name  string
	}{{1 << 30, "GiB"}, {1 << 20, "MiB"}, {1 << 10, "KiB"}} {
		if size >= unit.bytes {
			return fmt.Sprintf("%.1f %s", float64(size)/float64(unit.bytes), unit.name)
		}
	}
	return fmt.Sprintf("%d B", size)
}

type interaction struct{ d *desktop }

func (ui *interaction) Progress(step, title, status string) {
	desktopLog.Logf(logging.Debug, logging.StepProgress, step, status)
	fyne.Do(func() {
		ui.d.resetProgress()
		if title == "" {
			title = step
		}
		status = ui.d.tr("state." + status)
		if title == ui.d.active.Text {
			setLabel(ui.d.status, status)
			return
		}
		setLabel(ui.d.status, fmt.Sprintf("%s · %s", title, status))
	})
}

func (ui *interaction) Form(ctx context.Context, step, title string, fields []engine.Field) (map[string]any, error) {
	response := make(chan map[string]any, 1)
	fyne.Do(func() {
		if ctx.Err() != nil {
			return
		}
		if title == step {
			title = ""
		}
		ui.d.showForm(ctx, title, fields, response)
	})
	select {
	case values := <-response:
		return values, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func main() {
	logFile, logErr := openDesktopLog()
	if logFile != nil {
		defer logFile.Close()
	}
	config, configErr := settings.Load()
	rules := flag.String("rules", "", "Open a YAML file, directory or GitHub repository at startup")
	single := flag.Bool("single-window", false, "Show only the functions of one local or GitHub YAML file selected by --rules")
	locale := flag.String("lang", config.Lang, "Display language, such as zh or en")
	flag.Parse()
	// 面板使用自己的便携配置，Fyne 的应用首选项只需保存在内存。
	a := app.NewWithID("")
	a.SetIcon(fyne.NewStaticResource("scriptpanel.png", applicationIcon))
	w := a.NewWindow("ScriptPanel")
	d := &desktop{window: w, lang: *locale, uiLocale: config.UILocale, selected: -1, cfg: config, singleFile: *single}
	if d.uiLocale == "" {
		d.uiLocale = i18n.Resolve("")
	}
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "lang" && *locale != "" {
			d.langOverride = *locale
			d.uiLocale = i18n.Resolve(*locale)
		}
	})
	setDesktopLogLevel(config.LogLevel)
	if logErr != nil {
		desktopLog.Logf(logging.Error, "Could not open the desktop log: %v", engine.DiagnosticLogText(logErr))
	}
	w.SetContent(d.content())
	w.SetCloseIntercept(func() {
		d.closing = true
		d.closePicker()
		if d.cancelSource != nil {
			d.cancelOperation()
		}
		if d.cancel != nil {
			d.cancelOperation()
			return
		}
		w.SetCloseIntercept(nil)
		w.Close()
	})
	w.Resize(fyne.NewSize(880, 620))
	if configErr != nil {
		desktopLog.Logf(logging.Error, "Could not read the configuration: %s", engine.DiagnosticLogText(configErr))
		d.setSourceMessage("main.config_unavailable")
	}
	d.openStartupSource(*rules)
	if logErr != nil {
		d.showInformation(d.tr("common.error"), fmt.Sprintf(d.tr("log.open_log"), logErr))
	}
	w.ShowAndRun()
}

func (d *desktop) openStartupSource(source string) {
	if d.singleFile {
		resolved, ok := engine.ResolveSingleRuleSource(source)
		if !ok {
			d.setSourceMessage("main.single_argument")
			return
		}
		source = resolved
	}
	if source != "" {
		d.load(source)
	}
}

func loadRuleIcon(ctx context.Context, spec string) ([]byte, error) {
	icon, err := shortcut.LoadIcon(ctx, spec)
	if err != nil && ctx.Err() == nil {
		desktopLog.Logf(logging.Warn, "LoadIcon: %s", engine.DiagnosticLogText(err))
	}
	return icon, err
}

func (d *desktop) setRuleIcon(r engine.Rule) {
	d.window.SetIcon(fyne.NewStaticResource("scriptpanel.png", applicationIcon))
	if r.Icon == "" {
		return
	}
	go func() {
		icon, err := loadRuleIcon(context.Background(), r.Icon)
		if err == nil && len(icon) > 0 {
			fyne.Do(func() {
				if !d.closing && d.selected >= 0 && d.selected < len(d.rules) && d.rules[d.selected].Source == r.Source {
					d.window.SetIcon(fyne.NewStaticResource("rule.png", icon))
				}
			})
		}
	}()
}
