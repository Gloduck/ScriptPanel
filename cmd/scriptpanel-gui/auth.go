package main

import (
	"errors"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
)

func (d *desktop) askAccessToken(retry func(string, bool)) {
	token := widget.NewPasswordEntry()
	token.SetPlaceHolder(d.tr("auth.token_hint"))
	token.Validator = func(value string) error {
		if strings.TrimSpace(value) == "" {
			return errors.New(d.tr("auth.enter_token"))
		}
		return nil
	}
	save := widget.NewCheck(d.tr("auth.remember"), nil)
	form := dialog.NewForm(d.tr("auth.title"), d.tr("common.retry"), d.tr("common.cancel"),
		[]*widget.FormItem{
			widget.NewFormItem(d.tr("auth.token"), token),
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
		desktopLog.Logf(logging.Error, "Could not save settings: %s", engine.DiagnosticLogText(err))
		d.showInformation(d.tr("auth.unsaved_title"), d.tr("auth.unsaved"))
		return
	}
	d.cfg = cfg
}

func (d *desktop) showInformation(title, message string) {
	panel := dialog.NewInformation(title, message, d.window)
	panel.SetDismissText(d.tr("common.ok"))
	panel.Show()
}
