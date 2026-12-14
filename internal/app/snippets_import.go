package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const snippetImportMenu = "snippet-import-language"

type snippetImportDialog struct {
	path, search string
	preview      *snippets.ImportPreview
	readCancel   context.CancelFunc
	err          error
	stopping     bool
}

func (w *Workbench) pickSnippetImportFile() {
	pg := &w.snippets.page
	if w.win == nil || w.shutDown || pg.saving || pg.hasModalDialog() {
		return
	}
	if w.snippetsDir() == "" {
		w.toast(locales.SnippetsErrUserDirUnavailable())
		return
	}
	opts := mygo.OpenDialogOptions{
		Parent: w.win,
		Title:  locales.SnippetsImportTitle(),
		Filters: []mygo.FileFilter{{
			Name: locales.SnippetsImportFilter(), Extensions: []string{"json", "code-snippets"},
		}},
	}
	dialog := &snippetImportDialog{}
	pg.importer = dialog
	// Native dialogs wait for the UI loop. Shutdown must not wait on them.
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		w.updateLive(func() {
			if pg.importer != dialog {
				return
			}
			if err != nil || len(paths) == 0 {
				w.clearSnippetImport()
				if err != nil {
					w.toast(locales.SnippetsImportFailed(err.Error()))
				}
				return
			}
			dialog.path = paths[0]
			w.previewSnippetImport("")
		})
	}()
}

func (w *Workbench) previewSnippetImport(language string) {
	pg := &w.snippets.page
	d := pg.importer
	if d.readCancel != nil {
		d.readCancel()
	}
	pg.opGen++
	gen := pg.opGen
	ctx, cancel := context.WithCancel(w.ctx)
	d.readCancel, d.preview, d.err = cancel, nil, nil
	opts := snippets.ImportOptions{Path: d.path, Language: language}
	dirs := snippets.Dirs{User: w.snippetsDir()}
	w.snippets.jobs.Add(1)
	go func() {
		defer w.snippets.jobs.Done()
		defer cancel()
		preview, err := snippets.PreviewImport(ctx, dirs, opts)
		w.updateLive(func() {
			if pg.importer != d || pg.opGen != gen {
				return
			}
			d.readCancel, d.preview, d.err = nil, preview, err
			if err != nil {
				w.logf(outputApp, true, locales.SnippetsImportFailed(err.Error()))
			} else if len(preview.Invalid) != 0 {
				w.logf(outputApp, true, snippetProblemMessage(preview.Invalid[0]))
			}
		})
	}()
}

func (w *Workbench) clearSnippetImport() {
	pg := &w.snippets.page
	if d := pg.importer; d != nil && d.readCancel != nil {
		d.readCancel()
	}
	if w.menu.id == snippetImportMenu {
		w.closePopupMenu()
	}
	pg.importer = nil
}

func (w *Workbench) cancelSnippetImport() {
	pg := &w.snippets.page
	if pg.saving {
		pg.importer.stopping = true
		pg.opCancel()
		return
	}
	w.clearSnippetImport()
}

func (d *snippetImportDialog) canImport() bool {
	p := d.preview
	return p != nil && p.Count() > 0 && (!p.HasUnscoped || p.Language != "")
}

func (w *Workbench) saveSnippetImport() {
	pg := &w.snippets.page
	d := pg.importer
	if w.shutDown || pg.saving || d == nil || !d.canImport() {
		return
	}
	pg.opGen++
	gen, preview := pg.opGen, *d.preview
	ctx, cancel := context.WithCancel(w.ctx)
	pg.saving, pg.opCancel = true, cancel
	w.snippets.jobs.Add(1)
	go func() {
		defer w.snippets.jobs.Done()
		defer cancel()
		err := preview.Save(ctx)
		w.updateLive(func() {
			if pg.opGen != gen {
				return
			}
			pg.saving, pg.opCancel = false, nil
			w.clearSnippetImport()
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					w.logf(outputApp, true, locales.SnippetsImportFailed(err.Error()))
					w.toast(snippetImportError(err))
				}
				w.abortSnippetsClose(gen, false)
				return
			}
			if !pg.dirty() && pg.form.mode != snippetFormNew {
				pg.levelFilter, pg.langFilter, pg.query = snippetFilterUser, "", ""
			}
			w.reloadSnippets()
			w.toast(locales.VsCodeImportPartResult(locales.VsCodeImportSnippets(), preview.Count(), len(preview.Conflicts)+len(preview.Invalid)))
			w.continueClose()
		})
	}()
}

func snippetImportError(err error) string {
	switch {
	case errors.Is(err, snippets.ErrImportFormat):
		return locales.SnippetsImportFormat()
	case errors.Is(err, snippets.ErrImportEmpty):
		return locales.SnippetsImportEmpty()
	case errors.Is(err, snippets.ErrConflict):
		return locales.SnippetsImportChanged()
	default:
		return locales.SnippetsImportFailed(err.Error())
	}
}

func (w *Workbench) snippetImportView(c *ui.Context, p *theme.Palette) {
	pg := &w.snippets.page
	d := pg.importer
	if d == nil || d.path == "" {
		return
	}
	open := true
	ui.DialogBase(c.Key("snippet-import"), &open, func(backdrop, panel ui.Element) {
		styleSetupDialog(backdrop, panel, p, locales.SnippetsImportTitle())
		panel.Children(func() {
			setupHeading(c, p, locales.SnippetsImportTitle(), filepath.Base(d.path))
			setupDialogScroll(c.Key("preview")).MaxHeight(theme.SetupDialogBodyMax).Gap(theme.Space8).Children(func() {
				w.snippetImportContent(c, p, d)
			})
			ui.Row(c).Gap(theme.Space8).Justify(ui.End).Children(func() {
				cancel := textButton(c.Key("cancel"), p, locales.ActionCancel(), buttonNormal)
				setButtonDisabled(cancel, d.stopping).OnClick(w.cancelSnippetImport)
				if pg.saving || d.preview == nil || !d.preview.HasUnscoped {
					cancel.AutoFocus()
				}
				confirm := textButton(c.Key("confirm"), p, locales.VsCodeImportButton(), buttonPrimary)
				setButtonDisabled(confirm, pg.saving || !d.canImport()).OnClick(w.saveSnippetImport)
			})
		})
	})
	if !open {
		w.cancelSnippetImport()
	}
}

func (w *Workbench) snippetImportContent(c *ui.Context, p *theme.Palette, d *snippetImportDialog) {
	switch {
	case d.stopping:
		ui.Text(c, locales.VsCodeImportStopping()).FontSize(theme.FontUI).TextColor(p.Text2)
	case w.snippets.page.saving:
		ui.Text(c, locales.VsCodeImportRunning()).FontSize(theme.FontUI).TextColor(p.Text2)
	case d.err != nil:
		ui.Text(c, snippetImportError(d.err)).FontSize(theme.FontUI).TextColor(p.Deleted)
	case d.preview == nil:
		ui.Text(c, locales.SnippetsImportReading()).FontSize(theme.FontUI).TextColor(p.Text2)
	default:
		// Keyboard activation can start a new preview inside the menu build.
		preview := d.preview
		if preview.HasUnscoped {
			w.snippetImportLanguagePicker(c, p, d)
		}
		snippetImportSummary(c, p, preview)
	}
}

func snippetImportSummary(c *ui.Context, p *theme.Palette, preview *snippets.ImportPreview) {
	if !preview.HasUnscoped || preview.Language != "" {
		ui.Text(c, locales.SnippetsImportPreview(preview.Count())).FontSize(theme.FontUI).TextColor(p.Text)
		if len(preview.Languages) != 0 {
			var names []string
			for _, id := range preview.Languages {
				names = append(names, importLanguageName(id))
			}
			ui.Text(c, locales.SnippetsLangFilterLabel(strings.Join(names, ", "))).FontSize(theme.FontUI).TextColor(p.Text2)
		}
	}
	if n := len(preview.Conflicts); n > 0 {
		msg := locales.SnippetsImportConflicts(n, snippetImportExamples(preview.Conflicts))
		ui.Text(c, msg).FontSize(theme.FontUI).TextColor(p.Text2)
	}
	if n := len(preview.Invalid); n > 0 {
		var names []string
		for _, invalid := range preview.Invalid[:min(n, snippetImportExampleLimit+1)] {
			names = append(names, invalid.Name)
		}
		msg := locales.SnippetsImportInvalid(n, snippetImportExamples(names))
		ui.Text(c, msg).FontSize(theme.FontUI).TextColor(p.Deleted)
		ui.Text(c, locales.SnippetsImportFormat()).FontSize(theme.FontSmall).TextColor(p.Text2)
	}
}

// Show the total and example names without laying out a whole duplicate pack.
const snippetImportExampleLimit = 5

func snippetImportExamples(names []string) string {
	if len(names) > snippetImportExampleLimit {
		return strings.Join(names[:snippetImportExampleLimit], ", ") + "…"
	}
	return strings.Join(names, ", ")
}

func importLanguageName(id string) string {
	switch id {
	case "":
		return locales.SnippetsImportSelect()
	case snippets.ImportAllLanguages:
		return locales.SnippetsAllLanguages()
	default:
		return snippetLanguageName(id)
	}
}

func (w *Workbench) snippetImportLanguagePicker(c *ui.Context, p *theme.Palette, d *snippetImportDialog) {
	ui.Text(c, locales.SnippetsImportLanguage()).FontSize(theme.FontUI).TextColor(p.Text2)
	btn := snippetLanguageTrigger(c, p, importLanguageName(d.preview.Language))
	btn.Label(locales.SnippetsImportLanguage()).AutoFocus()
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID: snippetImportMenu, At: ui.AnchorBottomStart, Self: ui.AnchorTopStart,
		MarginTop: theme.Space4, MinWidth: theme.SettingControl, MaxWidth: theme.MenuMaxWidth,
		MaxHeight: theme.StatusMenuMaxHeight, OnClose: func() { d.search = "" },
	}, func() []menuEntry {
		entries := []menuEntry{{Search: &d.search, Label: locales.SnippetsLangSearchPlaceholder()}}
		all := snippets.Language{ID: snippets.ImportAllLanguages, Name: locales.SnippetsAllLanguages()}
		for _, lang := range append([]snippets.Language{all}, snippets.Languages()...) {
			selected := d.preview.Language == lang.ID
			entries = append(entries, menuEntry{
				Label: lang.Name, InlineNote: lang.ID, Selected: selected, Checked: selected,
				Do: func() { w.previewSnippetImport(lang.ID) },
			})
		}
		return entries
	})
}
