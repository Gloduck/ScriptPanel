package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
)

type editor struct {
	control fyne.CanvasObject
	read    func() (any, error)
}

func display(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func (d *desktop) showForm(ctx context.Context, title string, fields []engine.Field, response chan<- map[string]any) {
	setLabel(d.status, title)
	d.fields.RemoveAll()
	editors := make([]editor, len(fields))
	for i, f := range fields {
		e := d.editor(f)
		editors[i] = e
		label := f.Title
		if f.Required {
			label += " *"
		}
		d.fields.Add(container.NewVBox(widget.NewLabelWithStyle(label, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), e.control))
	}
	submitted := false
	confirm := widget.NewButton(d.tr("提交", "Submit"), func() {
		if submitted || ctx.Err() != nil {
			return
		}
		values := make(map[string]any, len(fields))
		for i, e := range editors {
			value, err := e.read()
			if err != nil {
				setLabel(d.status, fmt.Sprintf("%s · %s", fields[i].Title, err))
				return
			}
			values[fields[i].Key] = value
		}
		values, err := engine.Submit(fields, values)
		if err != nil {
			setLabel(d.status, d.validationHint(err))
			return
		}
		submitted = true
		d.fields.RemoveAll()
		response <- values
	})
	confirm.Importance = widget.HighImportance
	d.fields.Add(container.NewHBox(layout.NewSpacer(), confirm))
}

func (d *desktop) validationHint(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		desktopLog.Logf(logging.Warn, "校验所选路径失败: %s", engine.DiagnosticText(err))
		return d.tr("所选路径不可访问，请重新选择。", "Choose an accessible file or folder.")
	}
	return err.Error()
}

// 选择器可以有相同的显示标签，返回值始终来自对应选项。
func optionLabels(options []engine.Choice) []string {
	counts := make(map[string]int)
	for _, o := range options {
		counts[o.Label]++
	}
	labels := make([]string, len(options))
	for i, o := range options {
		labels[i] = o.Label
		if counts[o.Label] > 1 {
			labels[i] = fmt.Sprintf("%s (%d)", o.Label, i+1)
		}
	}
	return labels
}

func (d *desktop) editor(f engine.Field) editor {
	switch f.Kind {
	case "bool":
		check := widget.NewCheck("", nil)
		initial, _ := f.Value.(bool)
		check.SetChecked(initial)
		return editor{check, func() (any, error) { return check.Checked, nil }}
	case "select":
		choices := widget.NewSelect(optionLabels(f.Options), nil)
		choices.PlaceHolder = d.tr("请选择", "Select")
		for i, o := range f.Options {
			if reflect.DeepEqual(o.Value, f.Value) {
				choices.SetSelectedIndex(i)
				break
			}
		}
		return editor{choices, func() (any, error) {
			i := choices.SelectedIndex()
			if i < 0 {
				return nil, nil
			}
			return f.Options[i].Value, nil
		}}
	case "multiSelect":
		labels := optionLabels(f.Options)
		choices := widget.NewCheckGroup(labels, nil)
		preset, _ := f.Value.([]any)
		var initial []string
		for i, o := range f.Options {
			for _, v := range preset {
				if reflect.DeepEqual(o.Value, v) {
					initial = append(initial, labels[i])
					break
				}
			}
		}
		choices.SetSelected(initial)
		return editor{choices, func() (any, error) {
			items := []any{}
			for i, label := range labels {
				if slices.Contains(choices.Selected, label) {
					items = append(items, f.Options[i].Value)
				}
			}
			return items, nil
		}}
	case "date":
		date := widget.NewDateEntry()
		if s, ok := f.Value.(string); ok {
			if t, err := time.Parse(time.DateOnly, s); err == nil {
				date.SetDate(&t)
			}
		}
		return editor{date, func() (any, error) {
			if date.Text == "" {
				return nil, nil
			}
			if err := date.Validate(); err != nil {
				return nil, errors.New(d.tr("请输入有效日期", "Enter a valid date"))
			}
			if date.Date == nil {
				return nil, fmt.Errorf("无效日期")
			}
			return date.Date.Format(time.DateOnly), nil
		}}
	case "file":
		return d.fileEditor(f)
	default:
		entry := widget.NewEntry()
		if f.Kind == "textarea" {
			entry = widget.NewMultiLineEntry()
			entry.SetMinRowsVisible(10)
		}
		entry.SetText(display(f.Value))
		return editor{entry, func() (any, error) {
			if f.Kind == "number" {
				if entry.Text == "" {
					return nil, nil
				}
				var value any
				err := json.Unmarshal([]byte(entry.Text), &value)
				if _, ok := value.(float64); err != nil || !ok {
					return nil, errors.New(d.tr("请输入数字", "Enter a number"))
				}
				return value, nil
			}
			return entry.Text, nil
		}}
	}
}
