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

// 原生复选框负责焦点和键盘操作，旁边的标签可换行，点击整行也能切换。
type choiceRow struct {
	widget.BaseWidget
	check *widget.Check
	label *widget.Label
}

func newChoiceRow(text string, selected bool) *choiceRow {
	row := &choiceRow{check: widget.NewCheck("", nil), label: widget.NewLabel(text)}
	row.check.SetChecked(selected)
	row.label.Wrapping = fyne.TextWrapWord
	row.ExtendBaseWidget(row)
	return row
}

func (row *choiceRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewBorder(nil, nil, container.NewCenter(row.check), nil, row.label))
}

func (row *choiceRow) Tapped(_ *fyne.PointEvent) {
	if row.check.Disabled() {
		return
	}
	if canvas := fyne.CurrentApp().Driver().CanvasForObject(row.check); canvas != nil {
		canvas.Focus(row.check)
	}
	row.check.SetChecked(!row.check.Checked)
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
		heading := widget.NewLabelWithStyle(label, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		heading.Wrapping = fyne.TextWrapWord
		d.fields.Add(container.NewVBox(heading, e.control))
	}
	submitted := false
	confirm := widget.NewButton(d.tr("form.submit"), func() {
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
		values, err := engine.SubmitLocalized(fields, values, d.interfaceLocale())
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
		desktopLog.Logf(logging.Warn, d.tr("log.validate_path"), engine.DiagnosticTextForLocale(err, d.interfaceLocale()))
		return d.tr("form.inaccessible_path")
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
		choices.PlaceHolder = d.tr("form.select")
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
		preset, _ := f.Value.([]any)
		choices := container.NewVBox()
		rows := make([]*choiceRow, len(f.Options))
		for i, o := range f.Options {
			selected := slices.ContainsFunc(preset, func(v any) bool { return reflect.DeepEqual(o.Value, v) })
			rows[i] = newChoiceRow(labels[i], selected)
			choices.Add(rows[i])
		}
		return editor{choices, func() (any, error) {
			items := []any{}
			for i, row := range rows {
				if row.check.Checked {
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
				return nil, errors.New(d.tr("form.invalid_date"))
			}
			if date.Date == nil {
				return nil, errors.New(d.tr("form.invalid_date"))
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
					return nil, errors.New(d.tr("form.invalid_number"))
				}
				return value, nil
			}
			return entry.Text, nil
		}}
	}
}
