package main

import (
	"errors"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

func (d *desktop) askAccessToken(retry func(string, bool)) {
	token := widget.NewPasswordEntry()
	token.SetPlaceHolder(d.tr("有权读取此仓库的令牌", "Token with read access to this repository"))
	token.Validator = func(value string) error {
		if strings.TrimSpace(value) == "" {
			return errors.New(d.tr("请输入访问令牌", "Enter an access token"))
		}
		return nil
	}
	save := widget.NewCheck(d.tr("验证成功后保存到设置", "Save in settings after successful access"), nil)
	form := dialog.NewForm(d.tr("GitHub 访问授权", "GitHub access"), d.tr("重试", "Retry"), d.tr("取消", "Cancel"),
		[]*widget.FormItem{
			widget.NewFormItem(d.tr("访问令牌", "Access token"), token),
			widget.NewFormItem("", save),
		}, func(ok bool) {
			value := strings.TrimSpace(token.Text)
			token.SetText("")
			if ok && value != "" && !d.closing {
				retry(value, save.Checked)
			}
		}, d.window)
	size := d.window.Canvas().Size()
	form.Resize(fyne.NewSize(min(540, size.Width-16), min(210, size.Height-16)))
	form.Show()
	d.window.Canvas().Focus(token)
}

func (d *desktop) saveAccessToken(value string) {
	prefs := d.cfg.Preferences
	prefs.GitHubToken = value
	cfg, err := d.cfg.SavePreferences(prefs)
	if err != nil {
		dialog.ShowInformation(d.tr("令牌未保存", "Token not saved"),
			d.tr("规则已读取，令牌仅用于本次加载。请检查配置文件和软件所在目录的写入权限。",
				"The rule was loaded. Check the config file and write access to the application folder to save the token."), d.window)
		return
	}
	d.cfg = cfg
}
