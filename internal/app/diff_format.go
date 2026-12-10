package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// diffFormat is how the sides of d are stored differently while the viewer
// finds no change between their texts: none while it compares, or finds
// changes. A New linked to the editor is stored as the editor saves it.
func (w *Workbench) diffFormat(d *diffDoc) document.FormatChange {
	snap, ready := d.currentToolbar()
	if !ready || snap.comparing || snap.total != 0 || d.formatHidden {
		return document.FormatChange{}
	}
	if d.linked == nil {
		return d.format
	}
	src := w.diffEditorSource(d)
	if src == nil || src.st.Buffer != d.linked || src.lossy || !d.oldKnown {
		return document.FormatChange{}
	}
	return document.CompareFormats(d.oldFormat, editorFormat(src, d.oldFormat.Breaks), false)
}

// editorFormat is how t's editor saves its text, whose line separators are
// none when the other side, of the same text, has none.
func editorFormat(t *docTab, other document.LineBreaks) document.TextFormat {
	breaks := document.BreaksNone
	if other != document.BreaksNone {
		breaks = t.eol.Breaks()
	}
	return document.TextFormat{Encoding: effectiveEncoding(t.enc), Breaks: breaks}
}

// diffFormatMessage tells how change stores the same text differently.
func diffFormatMessage(change document.FormatChange) string {
	switch {
	case change.EOL && change.Encoding:
		return locales.DiffFormatOnlyBoth(formatName(change.Old), formatName(change.New))
	case change.Encoding:
		return locales.DiffFormatOnlyEncoding(encodingName(change.Old.Encoding), encodingName(change.New.Encoding))
	}
	return locales.DiffFormatOnlyEOL(breaksName(change.Old.Breaks), breaksName(change.New.Breaks))
}

func formatName(f document.TextFormat) string {
	return locales.DiffFormatPair(encodingName(f.Encoding), breaksName(f.Breaks))
}

func breaksName(b document.LineBreaks) string {
	switch b {
	case document.BreaksCRLF:
		return locales.StatusEOLCRLF()
	case document.BreaksMixed:
		return locales.DiffBreaksMixed()
	}
	return locales.StatusEOLLF()
}

// restorableFormat is the encoding and line ending that store text as old
// does, false for mixed line separators, which no save makes. Text without
// separators keeps the line ending eol.
func restorableFormat(old document.TextFormat, eol document.EOL) (document.Encoding, document.EOL, bool) {
	switch old.Breaks {
	case document.BreaksMixed:
		return "", "", false
	case document.BreaksLF:
		eol = document.LF
	case document.BreaksCRLF:
		eol = document.CRLF
	}
	return old.Encoding, eol, true
}

// diffFormatBanner tells, under the toolbar of t's diff, that its sides
// differ only in how they are stored, with what can be done about it.
func (w *Workbench) diffFormatBanner(c *ui.Context, p *theme.Palette, t *docTab) {
	d := t.diff
	change := w.diffFormat(d)
	if !change.Changed() {
		return
	}
	key := "diff-format-" + strconv.Itoa(t.id)
	banner(c.Key(key), p, icons.Info, p.Text3, diffFormatMessage(change), func() {
		w.diffFormatActions(c, p, t, change, key)
		IconButton{Icon: icons.Close, Label: locales.DiffFormatHide()}.Build(c.Key(key + "-hide")).
			OnClick(func() { d.formatHidden = true })
	})
}

func (w *Workbench) diffFormatActions(c *ui.Context, p *theme.Palette, t *docTab, change document.FormatChange, key string) {
	d := t.diff
	restored := false
	if src := w.diffEditorSource(d); d.linked != nil && src != nil && src.canSaveOriginal() {
		if enc, eol, ok := restorableFormat(change.Old, src.eol); ok {
			restored = true
			label := locales.DiffFormatRestore(breaksName(change.Old.Breaks))
			if change.Encoding {
				label = locales.DiffFormatRestore(encodingName(enc))
				if change.EOL {
					label = locales.DiffFormatRestore(formatName(change.Old))
				}
			}
			setButtonDisabled(textButton(c.Key(key+"-restore"), p, label, buttonSmallPrimary), src.saving).
				OnClick(func() {
					if w.hasTab(src) && src.canSaveOriginal() {
						w.setTabMetadata(src, enc, eol)
						w.saveTab(src, true)
					}
				})
		}
	}
	if d.mode != diffWorking && d.mode != diffStaged {
		return
	}
	rs, closed := w.diffRepo(d)
	if closed || rs == nil || rs.repo == nil {
		return
	}
	rel, ok := rs.relPath(w.git.discovery.Repos, d.file)
	f, tracked := rs.byRel[rel]
	if !ok || !tracked || f.Conflict {
		return
	}
	items := []gitChangeItem{{repo: rs, file: f}}
	busy := rs.busy || rs.pending[f.Path]
	cap := gitCapabilities([]gitx.FileStatus{f})
	if d.mode == diffStaged {
		if cap.unstage {
			setButtonDisabled(textButton(c.Key(key+"-unstage"), p, locales.GitUnstage(), buttonSmall), busy).
				OnClick(func() { w.stageChangeItems(items, true) })
		}
		return
	}
	if !restored {
		setButtonDisabled(textButton(c.Key(key+"-rollback"), p, locales.GitRollback(), buttonSmall), busy).
			OnClick(func() { w.rollbackGitChangeItems(items) })
	}
	if cap.stage {
		setButtonDisabled(textButton(c.Key(key+"-stage"), p, locales.GitStage(), buttonSmall), busy).
			OnClick(func() { w.stageChangeItems(items, false) })
	}
}
