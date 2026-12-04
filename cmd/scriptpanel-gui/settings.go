package main

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

func (d *desktop) openSettings() {
	level := widget.NewSelect(logging.Names(), nil)
	selectedLevel, _ := logging.NormalizeLevel(d.cfg.LogLevel)
	level.SetSelected(selectedLevel)

	directory := widget.NewEntry()
	directory.SetPlaceHolder(d.tr("settings.path_hint"))
	directory.SetText(d.cfg.RuleDirectory)
	browse := widget.NewButtonWithIcon(d.tr("common.browse"), theme.FolderOpenIcon(), func() {
		d.pickPathsFrom(engine.Field{Title: d.tr("settings.choose_folder"), Kind: "file", Mode: "directory", Required: true}, nil, directory.Text, func(paths []string) {
			if len(paths) == 1 {
				directory.SetText(paths[0])
			}
		})
	})

	token := widget.NewPasswordEntry()
	token.SetText(d.cfg.GitHubToken)
	repo := widget.NewEntry()
	repo.SetPlaceHolder(d.tr("github.repository_hint"))
	repo.SetText(d.cfg.GitHubRepository)
	off := d.tr("settings.proxy_off")
	hosts := engine.GitHubProxyHosts()
	names := map[string]string{
		"gh-proxy.org":     d.tr("settings.proxy_main"),
		"v4.gh-proxy.org":  d.tr("settings.proxy_ipv4"),
		"v6.gh-proxy.org":  d.tr("settings.proxy_dual_stack"),
		"cdn.gh-proxy.org": d.tr("settings.proxy_self_hosted"),
	}
	options := []string{off}
	selected := 0
	for i, host := range hosts {
		options = append(options, names[host]+" ("+host+")")
		if d.cfg.GitHubProxy == host {
			selected = i + 1
		}
	}
	privateProxy := widget.NewCheck(d.tr("settings.proxy_private"), nil)
	proxy := widget.NewSelect(options, func(value string) {
		if value == off {
			privateProxy.SetChecked(false)
			privateProxy.Disable()
		} else {
			privateProxy.Enable()
		}
	})
	proxy.SetSelectedIndex(selected)
	privateProxy.SetChecked(selected > 0 && d.cfg.GitHubProxyPrivate)
	proxyNotice := widget.NewLabel(d.tr("settings.proxy_token_notice"))
	proxyNotice.Wrapping = fyne.TextWrapWord
	proxyNotice.SizeName = theme.SizeNameCaptionText
	proxyNotice.Importance = widget.MediumImportance

	languages := i18n.Languages()
	languageNames := []string{d.tr("settings.follow_system")}
	currentLanguage := 0
	for i, item := range languages {
		languageNames = append(languageNames, item.Name)
		if d.cfg.UILanguage != "" && item.Locale == d.cfg.UILocale {
			currentLanguage = i + 1
		}
	}
	language := widget.NewSelect(languageNames, nil)
	language.SetSelectedIndex(currentLanguage)

	form := widget.NewForm(
		widget.NewFormItem(d.tr("settings.log_level"), level),
		widget.NewFormItem(d.tr("settings.ui_language"), language),
		widget.NewFormItem(d.tr("settings.local_rules"), container.NewBorder(nil, nil, nil, browse, directory)),
		widget.NewFormItem(d.tr("settings.github_token"), token),
		widget.NewFormItem(d.tr("settings.github_repo"), repo),
		widget.NewFormItem(d.tr("settings.github_proxy"), proxy),
		widget.NewFormItem("", container.NewVBox(privateProxy, proxyNotice)),
	)
	problem := widget.NewLabel("")
	problem.Importance = widget.DangerImportance
	problem.Wrapping = fyne.TextWrapWord
	problem.Hide()
	panel := dialog.NewCustomWithoutButtons(d.tr("settings.title"), container.NewBorder(nil, problem, nil, nil, container.NewVScroll(form)), d.window)
	save := widget.NewButton(d.tr("common.save"), func() {
		name := strings.TrimSpace(repo.Text)
		if name != "" {
			if _, err := engine.GitHubSource(name); err != nil {
				setLabel(problem, d.tr("settings.invalid_repository"))
				d.window.Canvas().Focus(repo)
				return
			}
		}
		p := settings.Preferences{LogLevel: level.Selected, RuleDirectory: directory.Text, GitHubToken: token.Text, GitHubRepository: name}
		if i := language.SelectedIndex(); i == currentLanguage {
			p.UILanguage = d.cfg.UILanguage
		} else if i > 0 {
			p.UILanguage = languages[i-1].Locale
		}
		if i := proxy.SelectedIndex(); i > 0 {
			p.GitHubProxy = hosts[i-1]
			p.GitHubProxyPrivate = privateProxy.Checked
		}
		if err := d.applyPreferences(p); err != nil {
			setLabel(problem, d.tr("settings.save_failed"))
			return
		}
		panel.Hide()
	})
	save.Importance = widget.HighImportance
	panel.SetButtons([]fyne.CanvasObject{widget.NewButton(d.tr("common.cancel"), panel.Hide), save})
	panel.SetOnClosed(func() { token.SetText("") })
	size := d.window.Canvas().Size()
	panel.Resize(fyne.NewSize(min(620, max(1, size.Width-24)), min(410, max(1, size.Height-24))))
	panel.Show()
}
