package main

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

func (d *desktop) openSettings() {
	level := widget.NewSelect(logging.Names(), nil)
	selectedLevel, _ := logging.NormalizeLevel(d.cfg.LogLevel)
	level.SetSelected(selectedLevel)

	directory := widget.NewEntry()
	directory.SetPlaceHolder(d.tr("目录或规则文件的路径", "Path to a folder or a rule file"))
	directory.SetText(d.cfg.RuleDirectory)
	browse := widget.NewButtonWithIcon(d.tr("浏览…", "Browse…"), theme.FolderOpenIcon(), func() {
		d.pickPathsFrom(engine.Field{Title: d.tr("选择规则目录", "Choose rules folder"), Kind: "file", Mode: "directory", Required: true}, nil, directory.Text, func(paths []string) {
			if len(paths) == 1 {
				directory.SetText(paths[0])
			}
		})
	})

	token := widget.NewPasswordEntry()
	token.SetText(d.cfg.GitHubToken)
	repo := widget.NewEntry()
	repo.SetPlaceHolder(d.tr("仓库名 或 所有者/仓库名", "Repository or owner/repository"))
	repo.SetText(d.cfg.GitHubRepository)
	off := d.tr("关闭（直连）", "Off (direct)")
	hosts := engine.GitHubProxyHosts()
	names := map[string]string{
		"gh-proxy.org":     d.tr("主站 IPv4", "Main IPv4"),
		"v4.gh-proxy.org":  d.tr("优选 IPv4", "Optimized IPv4"),
		"v6.gh-proxy.org":  d.tr("优选 IPv4/IPv6", "Optimized IPv4/IPv6"),
		"cdn.gh-proxy.org": d.tr("自建 IPv4", "Self-hosted IPv4"),
	}
	options := []string{off}
	selected := 0
	for i, host := range hosts {
		options = append(options, names[host]+" ("+host+")")
		if d.cfg.GitHubProxy == host {
			selected = i + 1
		}
	}
	privateProxy := widget.NewCheck(d.tr("通过代理访问私有仓库", "Use the proxy for private repositories"), nil)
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
	privateProxyItem := widget.NewFormItem("", privateProxy)
	privateProxyItem.HintText = d.tr("开启后，所选节点会收到 GitHub 令牌。", "When enabled, the selected proxy receives your GitHub token.")

	form := widget.NewForm(
		widget.NewFormItem(d.tr("日志等级", "Log level"), level),
		widget.NewFormItem(d.tr("本地规则目录", "Local rules folder"), container.NewBorder(nil, nil, nil, browse, directory)),
		widget.NewFormItem(d.tr("GitHub 令牌", "GitHub token"), token),
		widget.NewFormItem(d.tr("默认 GitHub 仓库", "Default GitHub repository"), repo),
		widget.NewFormItem(d.tr("GitHub 代理", "GitHub proxy"), proxy),
		privateProxyItem,
	)
	problem := widget.NewLabel("")
	problem.Importance = widget.DangerImportance
	problem.Wrapping = fyne.TextWrapWord
	problem.Hide()
	panel := dialog.NewCustomWithoutButtons(d.tr("设置", "Settings"), container.NewBorder(nil, problem, nil, nil, container.NewVScroll(form)), d.window)
	save := widget.NewButton(d.tr("保存", "Save"), func() {
		name := strings.TrimSpace(repo.Text)
		if name != "" {
			if _, err := engine.GitHubSource(name); err != nil {
				setLabel(problem, d.tr("请输入有效的 GitHub 仓库名或地址。", "Enter a valid GitHub repository name or URL."))
				d.window.Canvas().Focus(repo)
				return
			}
		}
		p := settings.Preferences{LogLevel: level.Selected, RuleDirectory: directory.Text, GitHubToken: token.Text, GitHubRepository: name}
		if i := proxy.SelectedIndex(); i > 0 {
			p.GitHubProxy = hosts[i-1]
			p.GitHubProxyPrivate = privateProxy.Checked
		}
		if err := d.applyPreferences(p); err != nil {
			setLabel(problem, d.tr("设置保存失败。请检查配置文件格式和软件所在目录的写入权限。", "Could not save settings. Check the config file format and write access to the application folder."))
			return
		}
		panel.Hide()
	})
	save.Importance = widget.HighImportance
	panel.SetButtons([]fyne.CanvasObject{widget.NewButton(d.tr("取消", "Cancel"), panel.Hide), save})
	panel.SetOnClosed(func() { token.SetText("") })
	size := d.window.Canvas().Size()
	panel.Resize(fyne.NewSize(min(620, max(1, size.Width-24)), min(410, max(1, size.Height-24))))
	panel.Show()
}
