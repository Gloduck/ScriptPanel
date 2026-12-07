package main

import (
	"context"
	"errors"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/shortcut"
)

func (d *desktop) shortcutError(err error) string {
	desktopLog.Logf(logging.Error, "Shortcuts: %s", engine.DiagnosticLogText(err))
	var message interface{ LocalizedText(string) string }
	if errors.As(err, &message) {
		return message.LocalizedText(d.interfaceLocale())
	}
	return d.tr("shortcut.operation_failed")
}

func (d *desktop) openShortcuts() {
	manager, err := shortcut.Open()
	if err != nil {
		d.showInformation(d.tr("common.error"), d.shortcutError(err))
		return
	}
	var entries []shortcut.Entry
	selected := -1
	detail := widget.NewLabel("")
	detail.Wrapping = fyne.TextWrapWord
	detail.Selectable = true
	list := widget.NewList(func() int { return len(entries) }, func() fyne.CanvasObject {
		label := widget.NewLabel("")
		label.Truncation = fyne.TextTruncateEllipsis
		return label
	}, func(i widget.ListItemID, obj fyne.CanvasObject) {
		obj.(*widget.Label).SetText(entries[i].Name)
	})
	var refresh func(string)
	ctx, cancel := context.WithCancel(context.Background())
	edit := widget.NewButton(d.tr("common.edit"), func() {
		if selected < 0 {
			return
		}
		d.editShortcut(manager, entries[selected], refresh)
	})
	remove := widget.NewButton(d.tr("common.remove"), func() {
		if selected < 0 {
			return
		}
		entry := entries[selected]
		message := fmt.Sprintf(d.tr("shortcut.confirm_removal"), entry.Name, entry.Path)
		confirm := dialog.NewConfirm(d.tr("shortcut.remove"), message, func(ok bool) {
			if !ok {
				return
			}
			progress := dialog.NewCustomWithoutButtons(d.tr("shortcut.removing"), widget.NewProgressBarInfinite(), d.window)
			progress.Show()
			go func() {
				err := manager.Remove(entry.ID)
				err = engine.TraceError(err)
				fyne.Do(func() {
					if ctx.Err() != nil || d.closing {
						return
					}
					progress.Hide()
					if err != nil {
						d.showInformation(d.tr("common.error"), d.shortcutError(err))
						return
					}
					refresh("")
				})
			}()
		}, d.window)
		confirm.SetDismissText(d.tr("common.cancel"))
		confirm.SetConfirmText(d.tr("common.remove"))
		confirm.Show()
	})
	add := widget.NewButtonWithIcon(d.tr("common.add"), theme.ContentAddIcon(), func() {
		d.editShortcut(manager, shortcut.Entry{}, refresh)
	})
	list.OnSelected = func(i widget.ListItemID) {
		selected = i
		entry := entries[i]
		target := entry.Source
		if entry.Kind == shortcut.Main {
			target = d.tr("shortcut.application")
		}
		detail.SetText(target + "\n" + entry.Path)
		edit.Enable()
		remove.Enable()
	}
	showEntries := func(found []shortcut.Entry, prefer string) {
		entries = found
		selected = -1
		list.UnselectAll()
		edit.Disable()
		remove.Disable()
		detail.SetText("")
		list.Refresh()
		if len(entries) == 0 {
			detail.SetText(d.tr("shortcut.empty"))
			return
		}
		choice := 0
		for i, entry := range entries {
			if entry.ID == prefer {
				choice = i
				break
			}
		}
		list.Select(choice)
	}
	var request int
	refresh = func(prefer string) {
		request++
		id := request
		go func() {
			found, err := manager.List()
			err = engine.TraceError(err)
			fyne.Do(func() {
				if ctx.Err() != nil || d.closing || request != id {
					return
				}
				if err != nil {
					d.showInformation(d.tr("common.error"), d.shortcutError(err))
					return
				}
				showEntries(found, prefer)
			})
		}()
	}
	detailScroll := container.NewVScroll(detail)
	detailScroll.SetMinSize(fyne.NewSize(0, 5*theme.TextSize()+2*theme.Padding()))
	panel := dialog.NewCustomWithoutButtons(d.tr("shortcuts.title"),
		container.NewBorder(nil, container.NewVBox(widget.NewSeparator(), detailScroll), nil, nil, list), d.window)
	panel.SetOnClosed(cancel)
	edit.Disable()
	remove.Disable()
	panel.SetButtons([]fyne.CanvasObject{add, edit, remove, widget.NewButton(d.tr("common.close"), panel.Hide)})
	size := d.window.Canvas().Size()
	panel.Resize(fyne.NewSize(min(640, size.Width-16), min(470, size.Height-16)))
	panel.Show()
	refresh("")
}
