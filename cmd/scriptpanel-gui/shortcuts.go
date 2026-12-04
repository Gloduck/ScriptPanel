package main

import (
	"context"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/shortcut"
)

func (d *desktop) openShortcuts() {
	manager, err := shortcut.Open()
	if err != nil {
		dialog.ShowError(err, d.window)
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
	edit := widget.NewButton(d.tr("编辑", "Edit"), func() {
		if selected < 0 {
			return
		}
		d.editShortcut(manager, entries[selected], refresh)
	})
	remove := widget.NewButton(d.tr("移除", "Remove"), func() {
		if selected < 0 {
			return
		}
		entry := entries[selected]
		message := fmt.Sprintf(d.tr("移除“%s”的快捷方式？\n%s", "Remove the shortcut for “%s”?\n%s"), entry.Name, entry.Path)
		dialog.ShowConfirm(d.tr("移除快捷方式", "Remove shortcut"), message, func(ok bool) {
			if !ok {
				return
			}
			progress := dialog.NewCustomWithoutButtons(d.tr("正在移除快捷方式", "Removing shortcut"), widget.NewProgressBarInfinite(), d.window)
			progress.Show()
			go func() {
				err := manager.Remove(entry.ID)
				fyne.Do(func() {
					if ctx.Err() != nil || d.closing {
						return
					}
					progress.Hide()
					if err != nil {
						dialog.ShowError(err, d.window)
						return
					}
					refresh("")
				})
			}()
		}, d.window)
	})
	add := widget.NewButtonWithIcon(d.tr("添加", "Add"), theme.ContentAddIcon(), func() {
		d.editShortcut(manager, shortcut.Entry{}, refresh)
	})
	list.OnSelected = func(i widget.ListItemID) {
		selected = i
		entry := entries[i]
		target := entry.Source
		if entry.Kind == shortcut.Main {
			target = d.tr("ScriptPanel 主程序", "ScriptPanel application")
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
			detail.SetText(d.tr("未找到快捷方式。", "No shortcuts found."))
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
			fyne.Do(func() {
				if ctx.Err() != nil || d.closing || request != id {
					return
				}
				if err != nil {
					dialog.ShowError(err, d.window)
					return
				}
				showEntries(found, prefer)
			})
		}()
	}
	detailScroll := container.NewVScroll(detail)
	detailScroll.SetMinSize(fyne.NewSize(0, 5*theme.TextSize()+2*theme.Padding()))
	panel := dialog.NewCustomWithoutButtons(d.tr("快捷方式", "Shortcuts"),
		container.NewBorder(nil, container.NewVBox(widget.NewSeparator(), detailScroll), nil, nil, list), d.window)
	panel.SetOnClosed(cancel)
	edit.Disable()
	remove.Disable()
	panel.SetButtons([]fyne.CanvasObject{add, edit, remove, widget.NewButton(d.tr("关闭", "Close"), panel.Hide)})
	size := d.window.Canvas().Size()
	panel.Resize(fyne.NewSize(min(640, size.Width-16), min(470, size.Height-16)))
	panel.Show()
	refresh("")
}
