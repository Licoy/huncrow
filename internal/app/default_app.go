package app

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fileassoc"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// FileAssoc reads and changes whether the system opens code files with Huncrow.
type FileAssoc interface {
	Status(ctx context.Context) (fileassoc.Status, error)
	MakeDefault(ctx context.Context, names []string, progress fileassoc.Progress) (fileassoc.Outcome, error)
}

type defaultAppErrKind uint8

const (
	defaultAppErrNone defaultAppErrKind = iota
	defaultAppErrCheck
	defaultAppErrSet
)

type defaultAppStopKind uint8

const (
	defaultAppStopNone defaultAppStopKind = iota
	defaultAppStopUser
	defaultAppStopDeclined
)

// defaultAppState holds the cached default-editor status, per-group selection,
// and in-flight task state for the Settings > Files section. It is mutated
// only on the UI thread.
type defaultAppState struct {
	gen                uint64
	loaded             bool
	loading            bool
	applying           bool
	hasStatus          bool
	status             fileassoc.Status
	err                error
	errKind            defaultAppErrKind
	stopKind           defaultAppStopKind
	systemSettingsHint bool
	refreshOnFocus     bool

	selectionInit bool
	selected      map[string]bool
	applyCancel   context.CancelFunc
	progressDone  int
	progressTotal int
}

func (d defaultAppState) showsGroups() bool {
	return d.hasStatus &&
		(d.status.Confirm == fileassoc.ConfirmEachType || d.status.Confirm == fileassoc.ConfirmNone) &&
		len(d.status.Groups) > 0
}

func (d defaultAppState) isGroupSelected(name string) bool {
	return d.selected[name]
}

func (d defaultAppState) selectableCounts() (checked, total int) {
	for _, g := range d.status.Groups {
		if g.State == fileassoc.StateAll {
			continue
		}
		total++
		if d.selected[g.Name] {
			checked++
		}
	}
	return checked, total
}

func (d defaultAppState) selectAllState() ui.CheckState {
	checked, total := d.selectableCounts()
	switch {
	case total == 0 || checked == 0:
		return ui.CheckOff
	case checked == total:
		return ui.CheckOn
	default:
		return ui.CheckMixed
	}
}

func (d defaultAppState) selectedNames() []string {
	var names []string
	for _, g := range d.status.Groups {
		if g.State != fileassoc.StateAll && d.selected[g.Name] {
			names = append(names, g.Name)
		}
	}
	return names
}

func (d defaultAppState) selectedPendingCount() int {
	total := 0
	for _, g := range d.status.Groups {
		if g.State != fileassoc.StateAll && d.selected[g.Name] {
			total += g.Pending
		}
	}
	return total
}

func (d *defaultAppState) syncSelection(st fileassoc.Status) {
	if !d.selectionInit {
		if st.State == fileassoc.StateUnavailable || len(st.Groups) == 0 {
			d.selected = nil
			return
		}
		d.selected = make(map[string]bool)
		if st.Confirm == fileassoc.ConfirmNone {
			for _, g := range st.Groups {
				if g.State != fileassoc.StateAll {
					d.selected[g.Name] = true
				}
			}
		}
		d.selectionInit = true
		return
	}
	next := make(map[string]bool, len(d.selected))
	for _, g := range st.Groups {
		if g.State != fileassoc.StateAll && d.selected[g.Name] {
			next[g.Name] = true
		}
	}
	d.selected = next
}

func (d *defaultAppState) setGroupSelected(name string, on bool) {
	if d.applying || d.loading {
		return
	}
	for _, g := range d.status.Groups {
		if g.Name != name {
			continue
		}
		if g.State == fileassoc.StateAll {
			delete(d.selected, name)
			return
		}
		if on {
			if d.selected == nil {
				d.selected = make(map[string]bool)
			}
			d.selected[name] = true
		} else {
			delete(d.selected, name)
		}
		return
	}
}

func (d *defaultAppState) setAllSelected(on bool) {
	if d.applying || d.loading {
		return
	}
	if !on {
		clear(d.selected)
		return
	}
	if d.selected == nil {
		d.selected = make(map[string]bool)
	}
	for _, g := range d.status.Groups {
		if g.State != fileassoc.StateAll {
			d.selected[g.Name] = true
		}
	}
}

func (d defaultAppState) statusText() string {
	if d.err != nil {
		if d.errKind == defaultAppErrSet {
			return locales.SettingsDefaultAppSetFailed(d.err.Error())
		}
		return locales.SettingsDefaultAppCheckFailed(d.err.Error())
	}
	if d.loading {
		return locales.SettingsDefaultAppChecking()
	}
	if !d.hasStatus {
		if d.systemSettingsHint {
			return ""
		}
		return locales.SettingsDefaultAppChecking()
	}
	switch d.status.State {
	case fileassoc.StateAll:
		return locales.SettingsDefaultAppAll(d.status.Total)
	case fileassoc.StatePartial:
		return locales.SettingsDefaultAppPartial(d.status.Default, d.status.Total)
	case fileassoc.StateNone:
		return locales.SettingsDefaultAppNone()
	default:
		return locales.SettingsDefaultAppUnavailable()
	}
}

func (d defaultAppState) buttonLabel() string {
	if d.applying {
		return locales.SettingsDefaultAppStop()
	}
	return locales.SettingsDefaultAppButton()
}

func (d defaultAppState) buttonDisabled() bool {
	if d.applying {
		return false
	}
	if d.loading {
		return true
	}
	if d.errKind == defaultAppErrCheck {
		return false
	}
	if !d.hasStatus {
		return !d.systemSettingsHint
	}
	if d.status.Confirm == fileassoc.ConfirmSystemSettings {
		if d.err != nil || d.systemSettingsHint {
			return false
		}
		return d.status.State == fileassoc.StateAll || d.status.State == fileassoc.StateUnavailable
	}
	if d.status.State == fileassoc.StateUnavailable {
		return true
	}
	checked, _ := d.selectableCounts()
	return checked == 0
}

func (d defaultAppState) progressText() string {
	if !d.applying {
		return ""
	}
	switch d.status.Confirm {
	case fileassoc.ConfirmEachType:
		return locales.SettingsDefaultAppProgressConfirm(d.progressDone, d.progressTotal)
	case fileassoc.ConfirmNone:
		return locales.SettingsDefaultAppProgress(d.progressDone, d.progressTotal)
	default:
		return ""
	}
}

func (d defaultAppState) noticeText() string {
	if d.applying {
		return ""
	}
	switch d.stopKind {
	case defaultAppStopDeclined:
		return locales.SettingsDefaultAppDeclined()
	case defaultAppStopUser:
		return locales.SettingsDefaultAppStopped()
	default:
		return ""
	}
}

func (d defaultAppState) macOSHintTexts() []string {
	if d.applying || d.errKind == defaultAppErrCheck || d.buttonDisabled() ||
		!d.hasStatus || d.status.Confirm != fileassoc.ConfirmEachType {
		return nil
	}
	return []string{
		locales.SettingsDefaultAppConfirmHint(d.selectedPendingCount()),
		locales.SettingsDefaultAppFinderHint(),
	}
}

func formatGroupExts(exts []string) string {
	if len(exts) == 0 {
		return ""
	}
	var b strings.Builder
	for i, ext := range exts {
		if i > 0 {
			b.WriteByte(' ')
		}
		if !strings.HasPrefix(ext, ".") {
			b.WriteByte('.')
		}
		b.WriteString(ext)
	}
	return b.String()
}

func (w *Workbench) defaultAppSearchTexts(cat settingsCategory) []string {
	d := &w.defaultApp
	texts := []string{
		categoryName(cat),
		locales.SettingsDefaultAppTitle(),
		locales.SettingsDefaultAppButton(),
	}
	if d.applying {
		texts = append(texts, locales.SettingsDefaultAppStop())
	}
	if status := d.statusText(); status != "" {
		texts = append(texts, status)
	}
	if progress := d.progressText(); progress != "" {
		texts = append(texts, progress)
	}
	if notice := d.noticeText(); notice != "" {
		texts = append(texts, notice)
	}
	if d.systemSettingsHint {
		texts = append(texts, locales.SettingsDefaultAppSystemSettings())
	}
	texts = append(texts, d.macOSHintTexts()...)
	if d.showsGroups() {
		texts = append(texts, locales.SettingsDefaultAppSelectAll())
		for _, g := range d.status.Groups {
			texts = append(texts, g.Name)
			if exts := formatGroupExts(g.Ext); exts != "" {
				texts = append(texts, exts)
			}
			switch g.State {
			case fileassoc.StateAll:
				texts = append(texts, locales.SettingsDefaultAppGroupAll())
			case fileassoc.StatePartial:
				texts = append(texts, locales.SettingsDefaultAppGroupPartial(g.Default, g.Total))
			}
		}
	}
	return texts
}

func (w *Workbench) ensureDefaultAppLoaded() {
	if w.opts.FileAssoc == nil {
		return
	}
	d := &w.defaultApp
	if d.loaded || d.loading || d.applying {
		return
	}
	w.refreshDefaultApp()
}

func (w *Workbench) refreshDefaultApp() {
	w.startDefaultAppRefresh(defaultAppStopNone, nil)
}

func (w *Workbench) refreshDefaultAppAfterApply(stopKind defaultAppStopKind, setErr error) {
	w.startDefaultAppRefresh(stopKind, setErr)
}

func (w *Workbench) startDefaultAppRefresh(stopKind defaultAppStopKind, setErr error) {
	fa := w.opts.FileAssoc
	if fa == nil {
		return
	}
	d := &w.defaultApp
	if d.applyCancel != nil {
		d.applyCancel()
		d.applyCancel = nil
	}
	d.gen++
	gen := d.gen
	d.loading = true
	d.applying = false
	d.progressDone = 0
	d.progressTotal = 0
	d.stopKind = stopKind
	if setErr != nil {
		d.err = setErr
		d.errKind = defaultAppErrSet
	} else {
		d.err = nil
		d.errKind = defaultAppErrNone
	}
	d.systemSettingsHint = false
	d.refreshOnFocus = false
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		st, err := fa.Status(ctx)
		w.updateLive(func() {
			if gen != w.defaultApp.gen {
				return
			}
			w.defaultApp.loading = false
			w.defaultApp.loaded = true
			if err != nil {
				w.defaultApp.err = err
				w.defaultApp.errKind = defaultAppErrCheck
				return
			}
			w.defaultApp.hasStatus = true
			w.defaultApp.status = st
			w.defaultApp.syncSelection(st)
			if setErr != nil {
				w.defaultApp.err = setErr
				w.defaultApp.errKind = defaultAppErrSet
			} else {
				w.defaultApp.err = nil
				w.defaultApp.errKind = defaultAppErrNone
			}
		})
	}()
}

func (w *Workbench) makeDefaultApp() {
	fa := w.opts.FileAssoc
	if fa == nil {
		return
	}
	d := &w.defaultApp
	if d.applying || d.buttonDisabled() {
		return
	}
	if d.errKind == defaultAppErrCheck {
		w.refreshDefaultApp()
		return
	}
	var names []string
	var progressTotal int
	if d.hasStatus && d.status.Confirm != fileassoc.ConfirmSystemSettings {
		names = d.selectedNames()
		if len(names) == 0 {
			return
		}
		progressTotal = d.selectedPendingCount()
	}
	d.gen++
	gen := d.gen
	d.applying = true
	d.err = nil
	d.errKind = defaultAppErrNone
	d.stopKind = defaultAppStopNone
	d.systemSettingsHint = false
	d.refreshOnFocus = false
	d.progressDone = 0
	d.progressTotal = progressTotal

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	applyCtx, cancel := context.WithCancel(parent)
	d.applyCancel = cancel

	progress := func(done, total int) {
		w.updateLive(func() {
			if gen != w.defaultApp.gen || !w.defaultApp.applying {
				return
			}
			w.defaultApp.progressDone = done
			w.defaultApp.progressTotal = total
		})
	}

	go func() {
		defer cancel()
		outcome, err := fa.MakeDefault(applyCtx, names, progress)
		w.updateLive(func() {
			if gen != w.defaultApp.gen {
				return
			}
			w.defaultApp.applying = false
			w.defaultApp.applyCancel = nil
			if err != nil {
				switch {
				case errors.Is(err, fileassoc.ErrDeclined):
					w.refreshDefaultAppAfterApply(defaultAppStopDeclined, nil)
				case errors.Is(err, context.Canceled):
					w.refreshDefaultAppAfterApply(defaultAppStopUser, nil)
				default:
					w.refreshDefaultAppAfterApply(defaultAppStopNone, err)
				}
				return
			}
			switch outcome {
			case fileassoc.OutcomeApplied:
				w.refreshDefaultApp()
			case fileassoc.OutcomeSystemSettings:
				w.defaultApp.systemSettingsHint = true
				w.defaultApp.refreshOnFocus = true
			}
		})
	}()
}

func (w *Workbench) stopDefaultApp() {
	d := &w.defaultApp
	if !d.applying || d.applyCancel == nil {
		return
	}
	d.applyCancel()
}

func (w *Workbench) defaultAppFocused() {
	if w.opts.FileAssoc == nil || !w.defaultApp.refreshOnFocus || w.defaultApp.applying {
		return
	}
	w.refreshDefaultApp()
}

func (w *Workbench) defaultAppSettings(c *ui.Context, p *theme.Palette) {
	w.ensureDefaultAppLoaded()
	d := &w.defaultApp
	status := d.statusText()
	statusColor := p.Text2
	if d.err != nil {
		statusColor = p.Deleted
	}
	ui.Column(c).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Row(c).AlignItems(ui.Start).Gap(theme.Space16).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space4).Children(func() {
				ui.Text(c, locales.SettingsDefaultAppTitle()).FontSize(theme.FontBody).
					FontWeight(theme.WeightSemibold).TextColor(p.Text)
				if status != "" {
					ui.Text(c, status).FontSize(theme.FontSmall).TextColor(statusColor)
				}
				if d.systemSettingsHint {
					ui.Text(c, locales.SettingsDefaultAppSystemSettings()).FontSize(theme.FontSmall).TextColor(p.AccentText)
				}
			})
			btnKind := buttonPrimary
			if d.applying {
				btnKind = buttonNormal
			}
			setButtonDisabled(
				textButton(c.Key("set-default-app"), p, d.buttonLabel(), btnKind).Shrink(0),
				d.buttonDisabled(),
			).OnClick(func() {
				if w.defaultApp.applying {
					w.stopDefaultApp()
				} else {
					w.makeDefaultApp()
				}
			})
		})

		if d.showsGroups() {
			w.defaultAppGroupsView(c, p)
		}

		if progress := d.progressText(); progress != "" {
			ui.Text(c, progress).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
		if notice := d.noticeText(); notice != "" {
			ui.Text(c, notice).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
		for _, hint := range d.macOSHintTexts() {
			ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
	})
}

func (w *Workbench) defaultAppGroupsView(c *ui.Context, p *theme.Palette) {
	d := &w.defaultApp
	busy := d.applying || d.loading
	allState := d.selectAllState()
	_, selectable := d.selectableCounts()
	allDisabled := selectable == 0 || busy
	allBox := ui.CheckboxStateBase(c.Key("select-all"), &allState).AlignSelf(ui.Start).
		MinHeight(theme.DefaultAppRowHeight).Padding(theme.Space4, theme.Space10).Gap(theme.Space8).
		Radius(theme.RadiusS).AlignItems(ui.Center).Label(locales.SettingsDefaultAppSelectAll())
	setButtonDisabled(allBox, allDisabled).DimDisabled(false)
	if !allDisabled && (allBox.Hovered() || allBox.Pressed()) {
		allBox.Background(p.Hover)
	}
	allBox.Children(func() {
		defaultAppCheckMark(c, p, allState, allDisabled)
		labelColor := p.Text
		if allDisabled {
			labelColor = p.Text3
		}
		ui.Text(c, locales.SettingsDefaultAppSelectAll()).FontSize(theme.FontUI).TextColor(labelColor).SingleLine()
	})
	if allBox.Changed() {
		w.defaultApp.setAllSelected(allState == ui.CheckOn)
	}

	ui.Column(c.Key("groups")).AlignItems(ui.Stretch).Background(p.InsetFill()).
		Border(theme.Hairline, p.Line).Radius(theme.RadiusM).Clip().Children(func() {
		for i, g := range d.status.Groups {
			if i > 0 {
				ui.Box(c.Key("sep-" + g.Name)).Height(theme.Hairline).Background(p.Line).Shrink(0)
			}
			w.defaultAppGroupRow(c, p, g, busy)
		}
	})
}

func (w *Workbench) defaultAppGroupRow(c *ui.Context, p *theme.Palette, g fileassoc.GroupStatus, busy bool) {
	d := &w.defaultApp
	isAll := g.State == fileassoc.StateAll
	rowDisabled := isAll || busy
	checked := !isAll && d.isGroupSelected(g.Name)

	row := ui.CheckboxBase(c.Key("group-"+g.Name), &checked).
		MinHeight(theme.DefaultAppRowHeight).Padding(theme.Space4, theme.Space10).Gap(theme.Space8).
		AlignItems(ui.Center).Label(g.Name)
	setButtonDisabled(row, rowDisabled).DimDisabled(false)
	if !rowDisabled && (row.Hovered() || row.Pressed()) {
		row.Background(p.Hover)
	}
	checkState := ui.CheckOff
	if checked {
		checkState = ui.CheckOn
	}
	row.Children(func() {
		defaultAppCheckMark(c, p, checkState, rowDisabled)
		nameColor := p.Text
		if isAll {
			nameColor = p.Text2
		}
		ui.Text(c, g.Name).FontSize(theme.FontUI).TextColor(nameColor).SingleLine().MinWidth(0).Shrink(1)
		if exts := formatGroupExts(g.Ext); exts != "" {
			ui.Text(c, exts).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(2)
		}
		ui.Spacer(c)
		switch g.State {
		case fileassoc.StateAll:
			ui.Text(c, locales.SettingsDefaultAppGroupAll()).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine().Shrink(0)
		case fileassoc.StatePartial:
			ui.Text(c, locales.SettingsDefaultAppGroupPartial(g.Default, g.Total)).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().Shrink(0)
		}
	})
	if row.Changed() {
		w.defaultApp.setGroupSelected(g.Name, checked)
	}
}

func defaultAppCheckMark(c *ui.Context, p *theme.Palette, state ui.CheckState, disabled bool) {
	mark := ui.Box(c).Size(theme.CheckSize, theme.CheckSize).Shrink(0).Center().
		Radius(theme.RadiusCheck).Border(theme.CheckBorder, p.Text3)
	if disabled {
		mark.Disabled(true)
	}
	if state != ui.CheckOff {
		mark.Background(p.Accent).BorderColor(p.Accent)
	}
	mark.Children(func() {
		switch state {
		case ui.CheckOn:
			ui.Icon(c, icons.Check).FontSize(theme.CheckIcon).TextColor(p.OnAccent)
		case ui.CheckMixed:
			ui.Icon(c, icons.Minus).FontSize(theme.CheckIcon).TextColor(p.OnAccent)
		}
	})
}
