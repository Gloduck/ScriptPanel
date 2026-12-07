package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
)

func pathsFrom(v any) []string {
	var paths []string
	switch v := v.(type) {
	case string:
		if v != "" {
			paths = append(paths, v)
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				paths = append(paths, s)
			}
		}
	case []string:
		paths = append(paths, v...)
	}
	return paths
}
func nearestDirectory(start string) string {
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	if path, err := filepath.Abs(start); err == nil {
		for {
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				return path
			}
			above := filepath.Dir(path)
			if above == path {
				break
			}
			path = above
		}
	}
	wd, _ := os.Getwd()
	return wd
}
func pickerLabel(text string, bold bool) *widget.Label {
	label := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: bold})
	label.Truncation = fyne.TextTruncateEllipsis
	return label
}
func secondaryLabel(text string) *widget.Label {
	label := pickerLabel(text, false)
	label.Importance = widget.MediumImportance
	label.SizeName = theme.SizeNameCaptionText
	return label
}
func pathValue(paths []string, multiple bool) any {
	if multiple {
		out := make([]any, len(paths))
		for i, s := range paths {
			out[i] = s
		}
		return out
	}
	if len(paths) > 0 {
		return paths[0]
	}
	return nil
}
func (d *desktop) fileEditor(f engine.Field) editor {
	selected := pathsFrom(f.Value)
	title, detail := pickerLabel("", false), secondaryLabel("")
	icon := theme.DocumentIcon()
	if f.Mode == "directory" {
		icon = theme.FolderIcon()
	}
	var choose *widget.Button
	var update func()
	choose = widget.NewButtonWithIcon(d.tr("common.browse"), theme.FolderOpenIcon(), func() {
		d.window.Canvas().Focus(choose)
		d.pickPaths(f, selected, func(paths []string) { selected = paths; update() })
	})
	clear := widget.NewButtonWithIcon("", theme.ContentClearIcon(), func() { selected = nil; update() })
	clear.Importance = widget.LowImportance
	update = func() {
		if len(selected) == 0 {
			empty := d.tr("picker.no_file")
			if f.Mode == "directory" {
				empty = d.tr("picker.no_folder")
			}
			title.SetText(empty)
			detail.Hide()
			clear.Hide()
			return
		}
		clear.Show()
		detail.Show()
		if len(selected) == 1 {
			title.SetText(filepath.Base(selected[0]))
			detail.SetText(filepath.Dir(selected[0]))
			return
		}
		title.SetText(fmt.Sprintf(d.tr("picker.selection_count"), len(selected)))
		names := make([]string, 0, min(3, len(selected)))
		for _, s := range selected[:min(3, len(selected))] {
			names = append(names, filepath.Base(s))
		}
		line := strings.Join(names, "  ·  ")
		if len(selected) > len(names) {
			line += "  …"
		}
		detail.SetText(line)
	}
	update()
	control := container.NewBorder(nil, nil, container.NewCenter(widget.NewIcon(icon)), container.NewHBox(choose, clear), container.NewVBox(title, detail))
	return editor{control, func() (any, error) { return pathValue(selected, f.Multiple), nil }}
}

type fileItem struct {
	path  string
	dir   bool
	entry os.DirEntry
	size  string
}

func fileAllowed(f engine.Field, name string) bool {
	if f.Mode == "directory" {
		return false
	}
	return len(f.Extensions) == 0 || slices.ContainsFunc(f.Extensions, func(ext string) bool { return strings.HasSuffix(strings.ToLower(name), strings.ToLower(ext)) })
}
func directoryEntries(path string, f engine.Field) ([]fileItem, error) {
	dir, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	entries := make([]fileItem, 0, len(dir))
	for _, e := range dir {
		item := fileItem{path: filepath.Join(path, e.Name()), dir: e.IsDir(), entry: e}
		if e.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(item.path)
			if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
				continue
			}
			item.dir = info.IsDir()
			item.size = byteSize(info.Size())
		} else if !item.dir && !e.Type().IsRegular() {
			continue
		}
		if item.dir || fileAllowed(f, e.Name()) {
			entries = append(entries, item)
		}
	}
	// ReadDir 自身按名称排序；在大小写无关排序相等时保留它的稳定顺序。
	slices.SortStableFunc(entries, func(a, b fileItem) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.entry.Name()), strings.ToLower(b.entry.Name()))
	})
	return entries, nil
}

type pathPicker struct {
	folderIcon, checkIcon              fyne.Resource
	d                                  *desktop
	f                                  engine.Field
	accept                             func([]string)
	selected                           []string
	location                           string
	entries                            []fileItem
	reviewing                          bool
	window                             *dialog.CustomDialog
	child                              dialog.Dialog
	placesMenu                         *widget.PopUpMenu
	path                               *widget.Entry
	files, choices                     *widget.List
	heading, empty, status, summary    *widget.Label
	tools                              *fyne.Container
	primary, review, up, chooseCurrent *widget.Button
}

func (d *desktop) closePicker() {
	if d.dismissPicker != nil {
		d.dismissPicker()
	}
}
func (d *desktop) pickPaths(f engine.Field, original []string, accept func([]string)) {
	d.pickPathsFrom(f, original, "", accept)
}
func (d *desktop) pickPathsFrom(f engine.Field, original []string, startDir string, accept func([]string)) {
	d.closePicker()
	if f.Kind == "" {
		f.Kind = "file"
	}
	if f.Mode == "" {
		f.Mode = "file"
	}
	p := &pathPicker{d: d, f: f, accept: accept, selected: slices.Clone(original)}
	for i, s := range p.selected {
		if path, err := filepath.Abs(s); err == nil {
			p.selected[i] = path
		}
	}
	if len(p.selected) > 0 {
		startDir = p.selected[0]
	}
	p.location = nearestDirectory(startDir)
	previous := d.window.Canvas().Focused()
	p.show(previous)
}
func (p *pathPicker) show(previous fyne.Focusable) {
	d := p.d
	p.folderIcon = theme.NewPrimaryThemedResource(theme.FolderIcon())
	p.checkIcon = theme.NewPrimaryThemedResource(theme.ConfirmIcon())
	p.path = widget.NewEntry()
	p.path.SetPlaceHolder(d.tr("picker.path_hint"))
	p.path.OnSubmitted = p.openPath
	p.up = widget.NewButtonWithIcon("", theme.MoveUpIcon(), func() { p.openPath(filepath.Dir(p.location)) })
	p.up.Importance = widget.LowImportance
	var places *widget.Button
	places = widget.NewButtonWithIcon(d.tr("picker.places"), theme.MenuDropDownIcon(), func() { p.showPlaces(places) })
	places.Importance = widget.LowImportance
	goPath := widget.NewButtonWithIcon("", theme.NavigateNextIcon(), func() { p.openPath(p.path.Text) })
	goPath.Importance = widget.LowImportance
	address := container.NewBorder(nil, nil, container.NewHBox(places, p.up), goPath, p.path)
	p.heading = pickerLabel("", true)
	p.heading.SizeName = theme.SizeNameSubHeadingText
	actions := container.NewHBox()
	if p.f.Mode == "directory" {
		if p.f.Multiple {
			p.chooseCurrent = widget.NewButton("", func() { p.toggle(p.location) })
			p.chooseCurrent.Importance = widget.LowImportance
			actions.Add(p.chooseCurrent)
		}
		add := widget.NewButtonWithIcon(d.tr("picker.new_folder"), theme.FolderNewIcon(), p.newFolder)
		add.Importance = widget.LowImportance
		actions.Add(add)
	}
	if len(p.f.Extensions) > 0 {
		extensions := strings.Join(p.f.Extensions, "  ")
		limit := min(float32(190), d.window.Canvas().Size().Width/3)
		fits := func(s string) bool {
			return fyne.MeasureText(s, theme.CaptionTextSize(), fyne.TextStyle{}).Width <= limit
		}
		if !fits(extensions) {
			if len(p.f.Extensions) > 1 {
				extensions = fmt.Sprintf("%s +%d", p.f.Extensions[0], len(p.f.Extensions)-1)
			}
			if !fits(extensions) {
				extensions = fmt.Sprintf(d.tr("picker.extension_count"), len(p.f.Extensions))
			}
		}
		filter := secondaryLabel(extensions)
		filter.Truncation = fyne.TextTruncateOff
		actions.Add(filter)
	}
	p.tools = container.NewVBox(address, container.NewBorder(nil, nil, nil, actions, p.heading), widget.NewSeparator())

	p.files = widget.NewList(func() int { return len(p.entries) }, func() fyne.CanvasObject { return newPickerRow(false, p.f.Multiple) }, p.updateFile)
	p.files.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(p.entries) {
			return
		}
		item := p.entries[id]
		p.files.Unselect(id)
		if item.dir {
			p.openPath(item.path)
		} else {
			p.toggle(item.path)
		}
	}
	p.choices = widget.NewList(func() int { return len(p.selected) }, func() fyne.CanvasObject { return newPickerRow(true, true) }, p.updateChoice)
	p.choices.Hide()
	p.empty = pickerLabel("", false)
	p.empty.Alignment = fyne.TextAlignCenter
	p.empty.Importance = widget.MediumImportance
	center := container.NewStack(p.files, p.choices, container.NewCenter(p.empty))
	p.status = secondaryLabel("")
	p.status.Importance = widget.DangerImportance
	p.status.Wrapping = fyne.TextWrapWord
	p.status.Truncation = fyne.TextTruncateOff
	p.status.Hide()
	p.summary = secondaryLabel("")
	p.review = widget.NewButtonWithIcon("", theme.ListIcon(), func() { p.reviewing = !p.reviewing; p.refresh() })
	p.review.Importance = widget.LowImportance
	selectText := d.tr("picker.select_file")
	if p.f.Mode == "directory" {
		selectText = d.tr("picker.select_folder")
		if p.f.Multiple {
			selectText = d.tr("picker.select_folders")
		}
	} else if p.f.Multiple {
		selectText = d.tr("picker.select_files")
	}
	p.primary = widget.NewButton(selectText, p.confirm)
	p.primary.Importance = widget.HighImportance
	cancel := widget.NewButton(d.tr("common.cancel"), func() { p.window.Hide() })
	footer := container.NewVBox(widget.NewSeparator(), p.status)
	if p.f.Multiple {
		if d.window.Canvas().Size().Width < 440 {
			footer.Add(container.NewHBox(p.review))
			footer.Add(container.NewHBox(layout.NewSpacer(), cancel, p.primary))
		} else {
			footer.Add(container.NewBorder(nil, nil, p.review, container.NewHBox(cancel, p.primary)))
		}
	} else {
		footer.Add(container.NewBorder(nil, nil, nil, container.NewHBox(cancel, p.primary), p.summary))
	}
	title := p.f.Title
	if title == "" {
		title = selectText
	}
	// Fyne 的标准对话框标题不换行；长字段名留在表单中，避免把小窗口撑宽。
	if fyne.MeasureText(title, theme.TextSize(), fyne.TextStyle{Bold: true}).Width > d.window.Canvas().Size().Width-80 {
		title = selectText
	}
	p.window = dialog.NewCustomWithoutButtons(title, container.NewBorder(p.tools, footer, nil, nil, center), d.window)
	p.window.SetOnClosed(func() {
		d.dismissPicker = nil
		if previous != nil {
			d.window.Canvas().Focus(previous)
		}
	})
	d.dismissPicker = func() {
		if p.child != nil {
			p.child.Hide()
		}
		if p.placesMenu != nil {
			p.placesMenu.Hide()
		}
		p.window.Hide()
	}
	p.path.SetText(p.location)
	p.refresh()
	p.openPath(p.location)
	sz := d.window.Canvas().Size()
	p.window.Resize(fyne.NewSize(min(760, max(1, sz.Width-24)), min(540, max(1, sz.Height-24))))
	p.window.Show()
}
func (p *pathPicker) selectedIndex(path string) int {
	return slices.IndexFunc(p.selected, func(s string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(s, path)
		}
		return s == path
	})
}
func (p *pathPicker) toggle(path string) {
	if i := p.selectedIndex(path); i >= 0 && p.f.Multiple {
		p.selected = slices.Delete(p.selected, i, i+1)
	} else if !p.f.Multiple {
		p.selected = []string{path}
	} else {
		p.selected = append(p.selected, path)
	}
	p.status.Hide()
	p.refresh()
}
func (p *pathPicker) openPath(text string) {
	if text == "" {
		return
	}
	if !filepath.IsAbs(text) {
		text = filepath.Join(p.location, text)
	}
	path := filepath.Clean(text)
	info, err := os.Stat(path)
	if err != nil {
		desktopLog.Logf(logging.Warn, p.d.tr("log.access_path"), engine.DiagnosticTextForLocale(err, p.d.interfaceLocale()))
		p.problem(p.d.tr("picker.path_inaccessible"))
		return
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() || !fileAllowed(p.f, filepath.Base(path)) {
			p.problem(p.d.tr("picker.file_mismatch"))
			return
		}
		p.openPath(filepath.Dir(path))
		if p.selectedIndex(path) < 0 {
			p.toggle(path)
		}
		return
	}
	entries, err := directoryEntries(path, p.f)
	if err != nil {
		desktopLog.Logf(logging.Warn, p.d.tr("log.read_folder"), engine.DiagnosticTextForLocale(err, p.d.interfaceLocale()))
		p.problem(p.d.tr("picker.folder_unreadable"))
		return
	}
	p.location, p.entries, p.reviewing = path, entries, false
	p.status.Hide()
	p.path.SetText(path)
	p.refresh()
	p.files.ScrollToTop()
}
func (p *pathPicker) problem(text string) { p.status.SetText(text); p.status.Show() }
func (p *pathPicker) refresh() {
	d := p.d
	p.files.Refresh()
	p.choices.Refresh()
	if p.reviewing {
		p.tools.Hide()
		p.files.Hide()
		p.choices.Show()
		p.empty.SetText(d.tr("picker.nothing_selected"))
		if len(p.selected) > 0 {
			p.empty.Hide()
		} else {
			p.empty.Show()
		}
		p.review.SetText(d.tr("picker.back"))
		p.review.SetIcon(theme.NavigateBackIcon())
	} else {
		p.tools.Show()
		p.choices.Hide()
		p.files.Show()
		p.heading.SetText(filepath.Base(p.location))
		if filepath.Dir(p.location) == p.location {
			p.up.Disable()
			p.heading.SetText(p.location)
		} else {
			p.up.Enable()
		}
		if len(p.entries) > 0 {
			p.empty.Hide()
		} else {
			p.empty.SetText(d.tr("picker.no_matches"))
			p.empty.Show()
		}
		p.review.SetText(fmt.Sprintf(d.tr("picker.review_count"), len(p.selected)))
		p.review.SetIcon(theme.ListIcon())
		if p.chooseCurrent != nil {
			if p.selectedIndex(p.location) < 0 {
				p.chooseCurrent.SetText(d.tr("picker.add_folder"))
			} else {
				p.chooseCurrent.SetText(d.tr("picker.remove_folder"))
			}
		}
	}
	chosen := p.selection()
	if p.f.Required && len(chosen) == 0 {
		p.primary.Disable()
	} else {
		p.primary.Enable()
	}
	if !p.f.Multiple {
		switch {
		case len(chosen) > 0:
			p.summary.SetText(filepath.Base(chosen[0]))
		default:
			p.summary.SetText(d.tr("picker.no_file"))
		}
	}
}
func (p *pathPicker) selection() []string {
	if !p.f.Multiple && p.f.Mode == "directory" {
		return []string{p.location}
	}
	return p.selected
}
func (p *pathPicker) confirm() {
	selected := slices.Clone(p.selection())
	if _, err := engine.Submit([]engine.Field{p.f}, map[string]any{p.f.Key: pathValue(selected, p.f.Multiple)}); err != nil {
		p.problem(p.d.validationHint(err))
		return
	}
	p.window.Hide()
	p.accept(selected)
}
func (p *pathPicker) showPlaces(anchor fyne.CanvasObject) {
	var items []*fyne.MenuItem
	seen := map[string]bool{}
	add := func(name, path string, icon fyne.Resource) {
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(path)
		}
		if path == "" || seen[key] {
			return
		}
		seen[key] = true
		item := fyne.NewMenuItem(name, func() { p.openPath(path) })
		item.Icon = icon
		items = append(items, item)
	}
	// 列菜单时不访问磁盘内容，避免未就绪的移动盘或网络盘拖慢打开。
	for _, path := range pickerVolumes() {
		add(path, path, theme.StorageIcon())
	}
	root := filepath.VolumeName(p.location) + string(os.PathSeparator)
	add(root, root, theme.StorageIcon())
	d := p.d
	home, _ := os.UserHomeDir()
	wd, _ := os.Getwd()
	add(d.tr("picker.home"), home, theme.HomeIcon())
	if home != "" {
		addFolder := func(label, name string, icon fyne.Resource) {
			path := filepath.Join(home, name)
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				add(d.tr(label), path, icon)
			}
		}
		addFolder("picker.desktop", "Desktop", theme.DesktopIcon())
		addFolder("picker.downloads", "Downloads", theme.DownloadIcon())
		addFolder("picker.documents", "Documents", theme.DocumentIcon())
	}
	add(d.tr("picker.working_dir"), wd, theme.FolderOpenIcon())
	p.placesMenu = widget.NewPopUpMenu(fyne.NewMenu("", items...), d.window.Canvas())
	p.placesMenu.ShowAtRelativePosition(fyne.NewPos(0, anchor.Size().Height), anchor)
}
func (p *pathPicker) newFolder() {
	d := p.d
	name := widget.NewEntry()
	name.Validator = func(s string) error {
		if strings.TrimSpace(s) == "" || s == "." || s == ".." || filepath.Base(s) != s || filepath.VolumeName(s) != "" {
			return fmt.Errorf("%s", d.tr("picker.enter_name"))
		}
		return nil
	}
	prompt := dialog.NewForm(d.tr("picker.new_folder"), d.tr("common.create"), d.tr("common.cancel"), []*widget.FormItem{widget.NewFormItem(d.tr("common.name"), name)}, func(ok bool) {
		if !ok {
			return
		}
		path := filepath.Join(p.location, name.Text)
		if err := os.Mkdir(path, 0755); err != nil {
			desktopLog.Logf(logging.Error, d.tr("log.create_folder"), engine.DiagnosticTextForLocale(err, p.d.interfaceLocale()))
			p.problem(d.tr("picker.create_failed"))
			return
		}
		p.openPath(path)
	}, d.window)
	p.child = prompt
	prompt.SetOnClosed(func() { p.child = nil })
	prompt.Show()
	d.window.Canvas().Focus(name)
}

// 虚拟列表复用行；只在条目首次进入可见区域时查询文件大小。
type pickerRow struct {
	widget.BaseWidget
	body               *fyne.Container
	icon, end          *widget.Icon
	name, detail, size *widget.Label
	check              *widget.Check
}

func newPickerRow(review, multiple bool) *pickerRow {
	r := &pickerRow{icon: widget.NewIcon(theme.FileIcon()), end: widget.NewIcon(theme.NavigateNextIcon()), name: pickerLabel("", false), detail: secondaryLabel(""), size: secondaryLabel(""), check: widget.NewCheck("", nil)}
	center := fyne.CanvasObject(r.name)
	if review {
		center = container.NewVBox(r.name, r.detail)
	}
	icons := container.NewHBox()
	if multiple {
		icons.Add(r.check)
	}
	icons.Add(r.icon)
	r.size.Truncation = fyne.TextTruncateOff
	r.size.Alignment = fyne.TextAlignTrailing
	r.body = container.NewBorder(nil, nil, icons, container.NewHBox(r.size, r.end), center)
	r.ExtendBaseWidget(r)
	return r
}
func (r *pickerRow) CreateRenderer() fyne.WidgetRenderer { return widget.NewSimpleRenderer(r.body) }
func (r *pickerRow) checkbox(visible, chosen bool, onChange func(bool)) {
	r.check.OnChanged = nil
	r.check.SetChecked(chosen)
	if visible {
		r.check.Show()
		r.check.OnChanged = onChange
	} else {
		r.check.Hide()
	}
}

func (p *pathPicker) updateFile(i widget.ListItemID, object fyne.CanvasObject) {
	if i < 0 || i >= len(p.entries) {
		return
	}
	r, item := object.(*pickerRow), &p.entries[i]
	path := item.path
	chosen := p.selectedIndex(path) >= 0
	r.name.SetText(filepath.Base(path))
	r.name.TextStyle.Bold = chosen
	r.name.Refresh()
	r.checkbox(p.f.Multiple && (item.dir == (p.f.Mode == "directory")), chosen, func(bool) { p.toggle(path) })
	if item.dir {
		r.icon.SetResource(p.folderIcon)
		r.size.Hide()
		r.end.SetResource(theme.NavigateNextIcon())
		r.end.Show()
	} else {
		r.icon.SetResource(theme.FileIcon())
		if item.size == "" {
			if stat, err := item.entry.Info(); err == nil {
				item.size = byteSize(stat.Size())
			} else {
				item.size = "—"
			}
		}
		r.size.SetText(item.size)
		r.size.Show()
		if chosen && !p.f.Multiple {
			r.end.SetResource(p.checkIcon)
			r.end.Show()
		} else {
			r.end.Hide()
		}
	}
}
func (p *pathPicker) updateChoice(i widget.ListItemID, object fyne.CanvasObject) {
	if i < 0 || i >= len(p.selected) {
		return
	}
	r, path := object.(*pickerRow), p.selected[i]
	r.name.SetText(filepath.Base(path))
	r.detail.SetText(filepath.Dir(path))
	r.size.Hide()
	r.end.Hide()
	if p.f.Mode == "directory" {
		r.icon.SetResource(p.folderIcon)
	} else {
		r.icon.SetResource(theme.FileIcon())
	}
	r.checkbox(true, true, func(bool) { p.toggle(path) })
}
