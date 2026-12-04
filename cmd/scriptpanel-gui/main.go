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

type desktop struct {
	window                            fyne.Window
	cfg                               settings.Config
	lang                              string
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
	closing                           bool
}

func (d *desktop) tr(chinese, english string) string {
	if strings.HasPrefix(strings.ToLower(d.lang), "zh") {
		return chinese
	}
	return english
}

func (d *desktop) content() fyne.CanvasObject {
	title := widget.NewLabelWithStyle("ScriptPanel", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	title.SizeName = theme.SizeNameHeadingText
	d.title = title
	d.sources = container.NewHBox()
	if d.singleFile {
		d.sources.Hide()
	} else {
		d.sources.Add(widget.NewButtonWithIcon(d.tr("打开规则", "Open rule"), theme.DocumentIcon(), func() {
			d.pickSource(engine.Field{Title: d.tr("打开规则", "Open rule"), Kind: "file", Mode: "file", Extensions: []string{".yaml", ".yml"}, Required: true})
		}))
		d.sources.Add(widget.NewButtonWithIcon(d.tr("打开目录", "Open folder"), theme.FolderOpenIcon(), func() {
			d.pickSource(engine.Field{Title: d.tr("打开规则目录", "Open rules folder"), Kind: "file", Mode: "directory", Required: true})
		}))
		d.sources.Add(widget.NewButtonWithIcon("GitHub", githubIcon, d.openGitHub))
		d.sources.Add(widget.NewButtonWithIcon(d.tr("快捷方式", "Shortcuts"), theme.ComputerIcon(), d.openShortcuts))
		d.sources.Add(widget.NewButtonWithIcon(d.tr("设置", "Settings"), theme.SettingsIcon(), d.openSettings))
	}
	title.Truncation = fyne.TextTruncateEllipsis
	header := container.NewBorder(nil, nil, nil, widget.NewLabel(settings.PrivilegeLabel(d.lang)), title)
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
	d.stop = widget.NewButtonWithIcon(d.tr("取消", "Cancel"), theme.CancelIcon(), d.cancelOperation)
	d.stopLoading = widget.NewButtonWithIcon(d.tr("取消", "Cancel"), theme.CancelIcon(), d.cancelOperation)
	d.stopLoading.Hide()
	d.back = widget.NewButtonWithIcon(d.tr("返回", "Back"), theme.NavigateBackIcon(), d.returnToCatalogue)
	d.sourceButtons = container.NewVBox()
	if d.singleFile {
		d.sourceButtons.Hide()
		d.toolList.Hide()
	} else {
		d.resetSourceChoices()
	}
	rulesTitle := widget.NewLabelWithStyle(d.tr("规则", "Rules"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	sidebar := container.NewBorder(container.NewVBox(d.sourceButtons, rulesTitle), nil, nil, nil, d.toolList)
	d.authorize = widget.NewButton(d.tr("重新授权", "Retry authorization"), nil)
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
	d.sourceButtons.RemoveAll()
	for _, source := range d.cfg.Sources() {
		label, icon := d.tr("本地规则目录", "Local rules"), theme.FolderOpenIcon()
		if strings.Contains(source, "://") {
			label, icon = d.tr("GitHub 仓库", "GitHub repository"), githubIcon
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
	prompt := d.tr("请选择规则文件、目录或 GitHub 仓库。", "Choose a rule file, folder or GitHub repository.")
	if d.sourceButtons.Visible() {
		prompt = d.tr("点击左侧来源加载规则。", "Select a source on the left to load its rules.")
	}
	setLabel(d.sourceStatus, prompt)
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
	repository.SetPlaceHolder(d.tr("仓库名 或 所有者/仓库名", "Repository or owner/repository"))
	repository.Validator = func(value string) error {
		if _, err := engine.GitHubSource(value); err != nil {
			return fmt.Errorf("%s", d.tr("请输入有效的 GitHub 仓库名或地址", "Enter a valid GitHub repository name or URL"))
		}
		return nil
	}
	token := widget.NewPasswordEntry()
	token.SetText(d.cfg.GitHubToken)
	token.SetPlaceHolder(d.tr("可选，仅本次使用", "Optional, for this load only"))
	form := dialog.NewForm(d.tr("打开 GitHub 规则", "Open GitHub rules"), d.tr("打开", "Open"), d.tr("取消", "Cancel"),
		[]*widget.FormItem{
			widget.NewFormItem(d.tr("仓库", "Repository"), repository),
			widget.NewFormItem(d.tr("访问令牌", "Access token"), token),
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
		desktopLog.Logf(logging.Error, "保存设置失败: %s", engine.DiagnosticText(err))
		return err
	}
	previous := d.cfg
	d.cfg = cfg
	setDesktopLogLevel(cfg.LogLevel)
	sources := cfg.Sources()
	if !slices.Equal(sources, previous.Sources()) || (len(sources) > 0 && cfg.GitHubToken != previous.GitHubToken) {
		if d.cancelSource != nil {
			d.cancelOperation()
		}
		d.applyRules(nil)
		d.resetSourceChoices()
	}
	return nil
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
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.sourceCtx, d.cancelSource = ctx, cancel
	d.groups.Hide()
	d.authorize.Hide()
	d.stopLoading.Show()
	setLabel(d.sourceStatus, d.tr("正在读取规则…", "Loading rules…"))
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
	d.stopLoading.Hide()
	d.groups.Show()
	level := logging.Warn
	if result.Loaded == 0 {
		level = logging.Error
	}
	for _, issue := range result.Issues {
		desktopLog.Logf(level, "加载规则: %s", engine.DiagnosticText(issue))
	}
	if result.Loaded == 0 && len(result.Issues) > 0 {
		setLabel(d.sourceStatus, d.tr("规则加载失败", "Could not load rules"))
		if d.singleFile {
			switch {
			case slices.ContainsFunc(result.Issues, engine.IsGitHubAuthError):
				setLabel(d.sourceStatus, d.tr("无法访问 GitHub 规则。请检查仓库地址，或使用有读取权限的令牌重新授权。", "Cannot access the GitHub rule. Check the repository address or retry with a token that has read access."))
				d.authorize.OnTapped = func() {
					d.askAccessToken(func(value string, save bool) { d.startLoad(source, value, false, save) })
				}
				d.authorize.Show()
			case strings.Contains(source, "://"):
				setLabel(d.sourceStatus, d.tr("无法加载 GitHub 规则。请检查文件地址和网络连接。", "Could not load the GitHub rule. Check the file URL and your network connection."))
			default:
				setLabel(d.sourceStatus, d.tr("无法加载此规则文件。若文件已移动，请在完整面板的「快捷方式」中更新文件路径。", "Could not load this rule file. If it moved, open Shortcuts in the full panel to update its path."))
			}
		}
		return
	}
	if source != "" && !strings.Contains(source, "://") {
		d.browseDir = nearestDirectory(source)
	}
	if !d.singleFile {
		d.showSourceButtons(source)
	}
	if d.singleFile && len(result.Rules) > 1 {
		d.applyRules(nil)
		setLabel(d.sourceStatus, d.tr("单窗口需要一个单独的 YAML 规则文件。", "Single-window mode requires one YAML rule file."))
		return
	}
	d.applyRules(result.Rules)
	if len(result.Issues) > 0 {
		setLabel(d.sourceStatus, d.tr("已加载可用规则，部分来源或工具已跳过。", "Available rules loaded. Some sources or tools were skipped."))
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
	d.description.SetText("")
	setLabel(d.sourceStatus, d.tr("没有适用于当前系统的工具", "No tools for this platform"))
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
	d.description.SetText(engine.Localized(r.Description, d.lang))
	d.groups.RemoveAll()
	for _, group := range r.FunctionGroups() {
		name := group.Name
		if name == "" {
			name = d.tr("默认组", "Default")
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
	setLabel(d.sourceStatus, "")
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
		setLabel(d.sourceStatus, d.tr("已取消加载", "Loading cancelled"))
		return
	}
	if d.cancel != nil {
		d.cancel()
		d.fields.RemoveAll()
		d.stop.Disable()
		setLabel(d.status, d.tr("正在取消…", "Cancelling…"))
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
	desktopLog.Logf(logging.Info, "开始功能 %s", fn.ID)
	go func() {
		runtime := tools.New()
		runtime.OnDiagnostic = func(level logging.Level, message string) { desktopLog.Logf(level, "功能 %s: %s", fn.ID, message) }
		runtime.OnDownloadProgress = func(done, total int64) {
			fyne.Do(func() {
				if ctx.Err() == nil {
					d.setProgress(done, total)
				}
			})
		}
		result := engine.Run(ctx, fn, d.lang, &interaction{d}, runtime)
		for _, diagnostic := range result.Diagnostics {
			desktopLog.Logf(logging.Error, "功能 %s: %s", fn.ID, diagnostic)
		}
		desktopLog.Logf(logging.Info, "结束功能 %s (%s)", fn.ID, result.Status)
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
	setLabel(d.outcome, d.tr(stepStates[result.Status], result.Status))
	setLabel(d.status, result.Message)
	d.runScroll.ScrollToTop()
	d.window.Canvas().Focus(d.back)
}

func (d *desktop) setProgress(done, total int64) {
	d.downloaded.Show()
	if total < 0 {
		d.progress.Hide()
		d.downloaded.SetText(fmt.Sprintf(d.tr("已下载 %s", "Downloaded %s"), byteSize(done)))
		return
	}
	d.downloaded.SetText(fmt.Sprintf(d.tr("已下载 %s / %s", "Downloaded %s / %s"), byteSize(done), byteSize(total)))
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

var stepStates = map[string]string{
	"running": "运行中", "success": "已完成", "failed": "失败",
	"skipped": "已跳过", "rollback": "回滚中", "cancelled": "已取消",
}

func (ui *interaction) Progress(step, title, status string) {
	desktopLog.Logf(logging.Debug, "步骤 %s (%s)", step, status)
	fyne.Do(func() {
		ui.d.resetProgress()
		if title == "" {
			title = step
		}
		if label, ok := stepStates[status]; ok {
			status = ui.d.tr(label, status)
		}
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
	config, configErr := settings.Load()
	rules := flag.String("rules", "", "Open a YAML file, directory or GitHub repository at startup")
	single := flag.Bool("single-window", false, "Show only the functions of one local or GitHub YAML file selected by --rules")
	locale := flag.String("lang", config.Lang, "Display language, such as zh or en")
	flag.Parse()
	setDesktopLogLevel(config.LogLevel)
	logFile, logErr := openDesktopLog()
	if logErr != nil {
		desktopLog.Logf(logging.Error, "打开桌面日志失败: %v", logErr)
	} else {
		defer logFile.Close()
	}
	a := app.NewWithID("org.scriptpanel.desktop")
	a.SetIcon(fyne.NewStaticResource("scriptpanel.png", applicationIcon))
	w := a.NewWindow("ScriptPanel")
	d := &desktop{window: w, lang: *locale, selected: -1, cfg: config, singleFile: *single}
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
		desktopLog.Logf(logging.Error, "读取配置失败: %s", engine.DiagnosticText(configErr))
		setLabel(d.sourceStatus, d.tr("配置未加载，请选择规则来源。", "Configuration unavailable. Choose a rule source."))
	}
	d.openStartupSource(*rules)
	w.ShowAndRun()
}

func (d *desktop) openStartupSource(source string) {
	if d.singleFile {
		resolved, ok := engine.ResolveSingleRuleSource(source)
		if !ok {
			setLabel(d.sourceStatus, d.tr("--single-window 需要通过 --rules 指定一个 YAML 文件。", "--single-window requires one YAML file selected with --rules."))
			return
		}
		source = resolved
	}
	if source != "" {
		d.load(source)
	}
}

func (d *desktop) setRuleIcon(r engine.Rule) {
	d.window.SetIcon(fyne.NewStaticResource("scriptpanel.png", applicationIcon))
	if r.Icon == "" {
		return
	}
	go func() {
		icon, err := shortcut.LoadIcon(context.Background(), r.Icon)
		if err == nil && len(icon) > 0 {
			fyne.Do(func() {
				if !d.closing && d.selected >= 0 && d.selected < len(d.rules) && d.rules[d.selected].Source == r.Source {
					d.window.SetIcon(fyne.NewStaticResource("rule.png", icon))
				}
			})
		}
	}()
}
