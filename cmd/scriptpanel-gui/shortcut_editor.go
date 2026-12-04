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
	source.SetPlaceHolder(d.tr("shortcut.source_hint"))
	icon := widget.NewMultiLineEntry()
	icon.SetMinRowsVisible(2)
	icon.Wrapping = fyne.TextWrapBreak
	icon.SetPlaceHolder(d.tr("shortcut.icon_hint"))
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
	mainLabel := d.tr("shortcut.application")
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
	target.PlaceHolder = d.tr("shortcut.choose_rule")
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
	locations := []string{d.tr("shortcut.application_menu"), d.tr("picker.desktop")}
	location := widget.NewSelect(locations, nil)
	if original.Location == shortcut.Desktop {
		location.SetSelectedIndex(1)
	} else {
		location.SetSelectedIndex(0)
	}
	browse := func(entry *widget.Entry, title string, ext []string) *widget.Button {
		return widget.NewButtonWithIcon(d.tr("common.browse"), theme.FolderOpenIcon(), func() {
			d.pickPathsFrom(engine.Field{Title: title, Kind: "file", Mode: "file", Extensions: ext, Required: true},
				nil, entry.Text, func(paths []string) {
					if len(paths) == 1 {
						entry.SetText(paths[0])
					}
				})
		})
	}
	form := widget.NewForm()
	targetLabel := d.tr("shortcut.target")
	if !editing {
		form.Append(targetLabel, target)
	} else if original.Kind == shortcut.Main {
		form.Append(targetLabel, widget.NewLabel(mainLabel))
	} else {
		if len(rules) > 0 {
			form.Append(d.tr("shortcut.open_rule"), target)
		}
		form.Append(d.tr("shortcut.source"), container.NewBorder(nil, nil, nil,
			browse(source, d.tr("shortcut.choose_file"), []string{".yaml", ".yml"}), source))
	}
	form.Append(d.tr("common.name"), name)
	ctx, cancel := context.WithCancel(context.Background())
	preview := canvas.NewImageFromResource(fyne.NewStaticResource("scriptpanel.png", applicationIcon))
	preview.FillMode = canvas.ImageFillContain
	preview.SetMinSize(fyne.NewSize(56, 56))
	previewNote := widget.NewLabel("")
	previewNote.Wrapping = fyne.TextWrapWord
	previewNote.Hide()
	systemIcon := widget.NewCheck(d.tr("shortcut.system_icon"), nil)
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
				setLabel(previewNote, d.tr("shortcut.keep_icon"))
				return
			}
			if i := slices.IndexFunc(rules, func(r engine.Rule) bool { return r.Source == source.Text }); i >= 0 {
				spec = rules[i].Icon
			} else if editing {
				setLabel(previewNote, d.tr("shortcut.replacement_icon"))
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
		setLabel(previewNote, d.tr("shortcut.loading_icon"))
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
					setLabel(previewNote, d.tr("shortcut.icon_unavailable"))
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
	form.Append(d.tr("shortcut.icon"), container.NewBorder(nil, nil, preview, nil, iconControls))
	form.Append(d.tr("shortcut.location"), location)
	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	status.Hide()
	title := d.tr("shortcut.add")
	if editing {
		title = d.tr("shortcut.edit")
	}
	panel := dialog.NewCustomWithoutButtons(title, container.NewVScroll(container.NewVBox(form, status)), d.window)
	panel.SetOnClosed(cancel)
	closeButton := widget.NewButton(d.tr("common.cancel"), panel.Hide)
	save := widget.NewButton(d.tr("common.save"), nil)
	save.Importance = widget.HighImportance
	var submit func(string, bool, bool)
	submit = func(token string, offerToken, remember bool) {
		entry := original
		entry.Source = strings.TrimSpace(source.Text)
		entry.Name = strings.TrimSpace(name.Text)
		if entry.Name == "" {
			setLabel(status, d.tr("shortcut.enter_name"))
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
				setLabel(status, d.tr("shortcut.single_file"))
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
		setLabel(status, d.tr("shortcut.saving"))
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
					message := engine.DiagnosticTextForLocale(err, d.interfaceLocale())
					if !choice.skip && errors.Is(err, os.ErrPermission) {
						message += d.tr("shortcut.icon_retry")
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
					d.showInformation(d.tr("shortcut.fallback_title"), d.tr("shortcut.fallback_message"))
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
			return installedShortcut{}, errors.New(d.tr("shortcut.platform_required"))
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
