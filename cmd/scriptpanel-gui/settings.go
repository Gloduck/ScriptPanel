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

	form := widget.NewForm(
		widget.NewFormItem(d.tr("日志等级", "Log level"), level),
		widget.NewFormItem(d.tr("本地规则目录", "Local rules folder"), container.NewBorder(nil, nil, nil, browse, directory)),
		widget.NewFormItem(d.tr("GitHub 令牌", "GitHub token"), token),
		widget.NewFormItem(d.tr("默认 GitHub 仓库", "Default GitHub repository"), repo),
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
	panel.Resize(fyne.NewSize(min(620, max(1, size.Width-24)), min(340, max(1, size.Height-24))))
	panel.Show()
}
