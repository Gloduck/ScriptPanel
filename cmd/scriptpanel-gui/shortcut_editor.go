package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/shortcut"
)

func (d *desktop) editShortcut(manager *shortcut.Manager, original shortcut.Entry, saved func(string)) {
	editing := original.ID != ""
	name := widget.NewEntry()
	name.SetText(original.Name)
	source := widget.NewEntry()
	source.SetText(original.Source)
	source.SetPlaceHolder(d.tr("本地 YAML 路径或 GitHub 文件链接", "Local YAML path or GitHub file URL"))
	icon := widget.NewMultiLineEntry()
	icon.SetMinRowsVisible(2)
	icon.Wrapping = fyne.TextWrapBreak
	icon.SetPlaceHolder(d.tr("SVG 或 ICO 的 HTTPS 地址，或直接粘贴 SVG", "HTTPS URL for an SVG or ICO, or paste SVG markup"))
	nameLabel := func(rule engine.Rule) string {
		label := engine.Localized(rule.Title, d.lang)
		if label == "" {
			return rule.ID
		}
		return label
	}
	var rules []engine.Rule
	var labels []string
	for _, rule := range d.rules {
		if rule.Source != "" {
			rules = append(rules, rule)
			labels = append(labels, fmt.Sprintf("%s (%s)", nameLabel(rule), rule.ID))
		}
	}
	mainLabel := d.tr("ScriptPanel 主程序", "ScriptPanel application")
	options := labels
	if !editing {
		options = append([]string{mainLabel}, labels...)
	}
	target := widget.NewSelect(options, func(label string) {
		if label == mainLabel {
			source.SetText("")
			name.SetText("ScriptPanel")
			return
		}
		if i := slices.Index(labels, label); i >= 0 {
			source.SetText(rules[i].Source)
			if !editing {
				name.SetText(nameLabel(rules[i]))
			}
		}
	})
	target.PlaceHolder = d.tr("选择已打开的规则", "Choose an open rule")
	if editing {
		if i := slices.IndexFunc(rules, func(r engine.Rule) bool { return r.Source == original.Source }); i >= 0 {
			target.SetSelected(labels[i])
		}
	} else if len(rules) > 0 {
		i := 0
		if d.selected >= 0 && d.selected < len(d.rules) {
			i = slices.IndexFunc(rules, func(r engine.Rule) bool { return r.Source == d.rules[d.selected].Source })
		}
		target.SetSelected(labels[max(0, i)])
	} else {
		target.SetSelected(mainLabel)
	}
	locations := []string{d.tr("应用程序菜单", "Applications menu"), d.tr("桌面", "Desktop")}
	location := widget.NewSelect(locations, nil)
	if original.Location == shortcut.Desktop {
		location.SetSelectedIndex(1)
	} else {
		location.SetSelectedIndex(0)
	}
	browse := func(entry *widget.Entry, title string, ext []string) *widget.Button {
		return widget.NewButtonWithIcon(d.tr("浏览…", "Browse…"), theme.FolderOpenIcon(), func() {
			d.pickPathsFrom(engine.Field{Title: title, Kind: "file", Mode: "file", Extensions: ext, Required: true},
				nil, entry.Text, func(paths []string) {
					if len(paths) == 1 {
						entry.SetText(paths[0])
					}
				})
		})
	}
	form := widget.NewForm()
	targetLabel := d.tr("启动目标", "Launch target")
	if !editing {
		form.Append(targetLabel, target)
	} else if original.Kind == shortcut.Main {
		form.Append(targetLabel, widget.NewLabel(mainLabel))
	} else {
		if len(rules) > 0 {
			form.Append(d.tr("已打开的规则", "Open rule"), target)
		}
		form.Append(d.tr("规则来源", "Rule source"), container.NewBorder(nil, nil, nil,
			browse(source, d.tr("选择规则文件", "Select rule file"), []string{".yaml", ".yml"}), source))
	}
	form.Append(d.tr("名称", "Name"), name)
	ctx, cancel := context.WithCancel(context.Background())
	preview := canvas.NewImageFromResource(fyne.NewStaticResource("scriptpanel.png", applicationIcon))
	preview.FillMode = canvas.ImageFillContain
	preview.SetMinSize(fyne.NewSize(56, 56))
	previewNote := widget.NewLabel("")
	previewNote.Wrapping = fyne.TextWrapWord
	previewNote.Hide()
	systemIcon := widget.NewCheck(d.tr("使用系统默认图标", "Use the system default icon"), nil)
	var previewed shortcutIconChoice
	var stopPreview context.CancelFunc
	refreshIcon := func() {
		if stopPreview != nil {
			stopPreview()
		}
		preview.Hide()
		previewed = shortcutIconChoice{}
		if systemIcon.Checked {
			setLabel(previewNote, "")
			return
		}
		spec := strings.TrimSpace(icon.Text)
		if spec == "" {
			if editing && original.Source == source.Text {
				setLabel(previewNote, d.tr("保留现有快捷方式图标", "Keep the existing shortcut icon"))
				return
			}
			if i := slices.IndexFunc(rules, func(r engine.Rule) bool { return r.Source == source.Text }); i >= 0 {
				spec = rules[i].Icon
			} else if editing {
				setLabel(previewNote, d.tr("读取新规则后使用其默认图标", "The replacement rule supplies the default icon"))
				return
			}
		}
		setImage := func(data []byte) {
			preview.Resource = fyne.NewStaticResource("preview.png", data)
			preview.Refresh()
			preview.Show()
		}
		if spec == "" {
			previewed.png = applicationIcon
			setImage(applicationIcon)
			setLabel(previewNote, "")
			return
		}
		var loadCtx context.Context
		loadCtx, stopPreview = context.WithCancel(ctx)
		setLabel(previewNote, d.tr("正在读取图标…", "Loading icon…"))
		time.AfterFunc(350*time.Millisecond, func() {
			if loadCtx.Err() != nil {
				return
			}
			data, err := shortcut.LoadIcon(loadCtx, spec)
			fyne.Do(func() {
				if loadCtx.Err() != nil || d.closing {
					return
				}
				if err != nil {
					previewed = shortcutIconChoice{spec: spec, png: applicationIcon, fallback: true}
					setImage(applicationIcon)
					setLabel(previewNote, d.tr("无法读取图标，将使用 ScriptPanel 图标。", "Icon unavailable. The ScriptPanel icon will be used."))
					return
				}
				previewed = shortcutIconChoice{spec: spec, png: data}
				setImage(data)
				setLabel(previewNote, "")
			})
		})
	}
	icon.OnChanged = func(string) { refreshIcon() }
	source.OnChanged = func(value string) {
		if i := slices.Index(labels, target.Selected); i >= 0 && rules[i].Source != value {
			target.ClearSelected()
		}
		refreshIcon()
	}
	systemIcon.OnChanged = func(on bool) {
		if on {
			icon.Disable()
		} else {
			icon.Enable()
		}
		refreshIcon()
	}
	refreshIcon()
	iconControls := container.NewVBox(icon, previewNote)
	iconControls.Add(systemIcon)
	form.Append(d.tr("图标", "Icon"), container.NewBorder(nil, nil, preview, nil, iconControls))
	form.Append(d.tr("位置", "Location"), location)
	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	status.Hide()
	title := d.tr("添加快捷方式", "Add shortcut")
	if editing {
		title = d.tr("编辑快捷方式", "Edit shortcut")
	}
	panel := dialog.NewCustomWithoutButtons(title, container.NewVScroll(container.NewVBox(form, status)), d.window)
	panel.SetOnClosed(cancel)
	closeButton := widget.NewButton(d.tr("取消", "Cancel"), panel.Hide)
	save := widget.NewButton(d.tr("保存", "Save"), nil)
	save.Importance = widget.HighImportance
	var submit func(string, bool, bool)
	submit = func(token string, offerToken, remember bool) {
		entry := original
		entry.Source = strings.TrimSpace(source.Text)
		entry.Name = strings.TrimSpace(name.Text)
		if entry.Name == "" {
			setLabel(status, d.tr("请填写快捷方式名称。", "Enter a shortcut name."))
			return
		}
		if !editing {
			entry.Kind = shortcut.Rule
			if target.Selected == mainLabel {
				entry.Kind = shortcut.Main
			}
		}
		sameSource := editing && entry.Source == original.Source
		loadRule := entry.Kind == shortcut.Rule && !sameSource
		if loadRule {
			resolved, ok := engine.ResolveSingleRuleSource(entry.Source)
			if !ok {
				setLabel(status, d.tr("请选择一个 YAML 规则文件。", "Choose one YAML rule file."))
				return
			}
			entry.Source = resolved
		}
		entry.Location = shortcut.Applications
		if location.SelectedIndex() == 1 {
			entry.Location = shortcut.Desktop
		}
		choice := shortcutIconChoice{spec: strings.TrimSpace(icon.Text)}
		choice.skip = systemIcon.Checked || (sameSource && choice.spec == "")
		if systemIcon.Checked {
			choice.png = []byte{} // 空切片显式恢复系统图标，nil 在编辑时保留原图。
		}
		if loadRule {
			if i := slices.IndexFunc(rules, func(r engine.Rule) bool { return r.Source == entry.Source }); i >= 0 {
				entry.RuleID = rules[i].ID
				if choice.spec == "" {
					choice.spec = rules[i].Icon
				}
				loadRule = false
			}
		}
		if !choice.skip && choice.spec == previewed.spec && len(previewed.png) > 0 {
			choice = previewed
		}
		if stopPreview != nil {
			stopPreview()
		}
		save.Disable()
		closeButton.Disable()
		setLabel(status, d.tr("正在保存…", "Saving…"))
		access := engine.GitHubAccess{Token: token, Proxy: d.cfg.GitHubProxy, ProxyPrivate: d.cfg.GitHubProxyPrivate}
		go func() {
			result, err := d.installShortcut(ctx, manager, entry, loadRule, choice, access)
			fyne.Do(func() {
				if ctx.Err() != nil || d.closing {
					return
				}
				save.Enable()
				closeButton.Enable()
				if err != nil {
					message := engine.DiagnosticText(err)
					if !choice.skip && errors.Is(err, os.ErrPermission) {
						message += d.tr(" 可勾选“使用系统默认图标”后重试。", " Try again with the system default icon.")
					}
					setLabel(status, message)
					if offerToken && engine.IsGitHubAuthError(err) {
						d.askAccessToken(func(value string, store bool) { submit(value, false, store) })
					}
					return
				}
				panel.Hide()
				if remember {
					d.saveAccessToken(token)
				}
				saved(result.entry.ID)
				if result.fallback {
					dialog.ShowInformation(d.tr("已使用默认图标", "Default icon used"),
						d.tr("无法读取指定图标。快捷方式已使用 ScriptPanel 图标保存。", "The icon could not be loaded. The shortcut was saved with the ScriptPanel icon."), d.window)
				}
			})
		}()
	}
	save.OnTapped = func() { submit(d.cfg.GitHubToken, true, false) }
	panel.SetButtons([]fyne.CanvasObject{closeButton, save})
	size := d.window.Canvas().Size()
	panel.Resize(fyne.NewSize(min(640, size.Width-16), min(400, size.Height-16)))
	panel.Show()
}

type installedShortcut struct {
	entry    shortcut.Entry
	fallback bool
}

type shortcutIconChoice struct {
	spec     string
	png      []byte
	skip     bool
	fallback bool
}

func (d *desktop) installShortcut(ctx context.Context, manager *shortcut.Manager, entry shortcut.Entry, loadRule bool, icon shortcutIconChoice, access engine.GitHubAccess) (installedShortcut, error) {
	if loadRule {
		rules, err := access.LoadSource(ctx, entry.Source)
		if err != nil {
			return installedShortcut{}, err
		}
		if len(rules) != 1 || !rules[0].SupportsCurrentPlatform() {
			return installedShortcut{}, errors.New(d.tr("请选择适用于当前平台的单个规则文件。", "Choose one rule file for this platform."))
		}
		entry.Source, entry.RuleID = rules[0].Source, rules[0].ID
		if icon.spec == "" {
			icon.spec = rules[0].Icon
		}
	}
	if !icon.skip && len(icon.png) == 0 && icon.spec != "" {
		var err error
		icon.png, err = shortcut.LoadIcon(ctx, icon.spec)
		icon.fallback = err != nil
	}
	if !icon.skip && len(icon.png) == 0 {
		icon.png = applicationIcon
	}
	if err := ctx.Err(); err != nil {
		return installedShortcut{}, err
	}
	entry, err := manager.Save(entry, icon.png)
	return installedShortcut{entry: entry, fallback: icon.fallback}, err
}
