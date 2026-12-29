package app

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// A peek owns a second editor view, never the source's caret or viewport.
// Only the selected location needs a buffer, including over SSH.
type symbolPeek struct {
	source        *editor.State
	path          string
	locs          []lsp.PeekLocation
	sel           int
	target        *docTab
	targetVer     uint64
	st            *editor.State
	line          int
	message       string
	jumpWhenReady bool
}

func (w *Workbench) peekSymbol(t *docTab, kind lookupKind) {
	if !lspEligible(t) || t.mdMode == mdModePreview || w.activeTab() != t {
		return
	}
	w.cancelCodeActions()
	w.lookupSymbol(t, t.st.Cursor(), kind)
}

// The normal lookup resolves offsets for every target and may ask for
// usages at a declaration. Peek requests positions only.
func (w *Workbench) queryPeek(t *docTab, kind lookupKind) {
	query, timeout := w.lsp.mgr.PeekDefinition, definitionTimeout
	if kind == lookupPeekImplementation {
		query, timeout = w.lsp.mgr.PeekImplementation, implementationTimeout
	}
	ctx, cancel := context.WithTimeout(w.workspaceOpContext(), timeout)
	w.lsp.defCancel = cancel
	lspGen, path, offset := w.lsp.gen, t.path, t.st.Cursor()
	gen := w.lsp.def.begin(time.Now(), t, offset, offset, t.st.Buffer.Version(), kind)
	go func() {
		defer cancel()
		locs, err := query(ctx, path, offset)
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		res := lookupResult{kind: kind, peek: locs, err: err,
			timedOut: errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)}
		w.updateLive(func() { w.finishLookup(t, lspGen, gen, res, nil) })
	}()
}

func (w *Workbench) peekCurrent(s *symbolPeek) bool {
	t := w.lsp.def.tab
	if t.path != s.path || t.st != s.source || t.mdMode == mdModePreview ||
		w.omni.open || w.menu.ctx || w.menu.id != "" || w.hasModalDialog() ||
		w.repoPicker.open || w.lsp.codeActions.open || w.lsp.rename != nil || w.bottomOpen && w.bottomMax {
		return false
	}
	target := s.target
	return target == nil || w.hasTab(target) && target.st != nil &&
		target.st.Buffer == s.st.Buffer && target.st.Buffer.Version() == s.targetVer &&
		w.pathStyle().Equal(target.path, s.locs[s.sel].Path)
}

func (w *Workbench) showPeek(locs []lsp.PeekLocation) {
	d := &w.lsp.def
	d.phase = defPeeking
	d.peek.locs = locs
	w.movePeek(0)
}

// locationFile keeps out-of-workspace locations on their original host.
func locationFile(ws *workspace.Workspace, path string) document.File {
	f := document.File{Path: path, Workspace: ws}
	if ws != nil && !ws.Contains(ws.Style().Clean(path)) {
		if ws.IsRemote() {
			f.ExternalRemote = true
		} else {
			f.Workspace = nil
		}
	}
	return f
}

func (w *Workbench) peekTab(path string) *docTab {
	style := w.pathStyle()
	src := w.lsp.def.tab
	if style.Equal(src.path, path) {
		return src
	}
	remote := src.isRemoteTab()
	var target *docTab
	for _, t := range w.tabs {
		if t.kind != kindText || t.st == nil || t.isRemoteTab() != remote ||
			remote && t.scope != w.ws || !style.Equal(t.path, path) {
			continue
		}
		if t.dirty() {
			return t
		}
		if target == nil || t.group == w.activeGroup {
			target = t
		}
	}
	return target
}

func (w *Workbench) movePeek(delta int) {
	d := &w.lsp.def
	s := d.peek
	if d.phase != defPeeking || !w.lookupCurrent() {
		return
	}
	if w.lsp.defCancel != nil {
		w.lsp.defCancel()
		w.lsp.defCancel = nil
	}
	d.gen++
	s.sel = (s.sel + delta + len(s.locs)) % len(s.locs)
	s.st, s.message, s.jumpWhenReady = nil, "", false
	s.line = s.locs[s.sel].Start.Line + 1
	path := s.locs[s.sel].Path
	s.target = w.peekTab(path)
	if t := s.target; t != nil {
		s.targetVer = t.st.Buffer.Version()
		size, _ := w.indentOf(t)
		s.preview(t.st.Buffer, size)
		return
	}

	w.loadPeek(path)
}

func (w *Workbench) loadPeek(path string) {
	d := &w.lsp.def
	s := d.peek
	ctx, cancel := context.WithCancel(w.workspaceOpContext())
	w.lsp.defCancel = cancel
	gen := d.gen
	file := locationFile(w.ws, path)
	opts := document.LoadOptions{Context: ctx, Fallback: w.fallbackEncoding(), TextOnly: true}
	go func() {
		defer cancel()
		doc, err := file.Load(opts)
		var buf *editor.Buffer
		if ctx.Err() == nil && err == nil && doc.Kind == document.Text {
			buf = editor.NewBuffer(doc.Text)
			if doc.Stamp.Size < noHighlightSize && longestLine(doc.Text) <= longLineSize {
				buf.SetLanguage(languageForDoc(path, doc.Text))
			}
		}
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			if gen != d.gen || d.phase != defPeeking || !w.lookupCurrent() {
				return
			}
			w.lsp.defCancel = nil
			switch {
			case err != nil:
				s.message = locales.LspPeekFailed(err.Error())
			case doc.Kind == document.TooLarge:
				s.message = locales.NoticeTooLargeTitle()
			case doc.Kind != document.Text:
				s.message = locales.NoticeBinaryHint()
			default:
				size, _ := w.indentOf(&docTab{indent: doc.Indent})
				s.preview(buf, size)
				if s.jumpWhenReady {
					w.jumpToPeek()
				}
			}
		})
	}()
}

func (s *symbolPeek) preview(buf *editor.Buffer, tabSize int) {
	loc := s.locs[s.sel]
	s.st = &editor.State{
		Buffer: buf, TabSize: tabSize, ReadOnly: true, Label: loc.Path,
		NoActiveLine: true, NoFolding: true, NoPointerHover: true, NoScrollPastEnd: true,
		NoDefinitionClick: true, NoDefinitionLink: true, LineNumbers: editor.LineNumbersOn,
	}
	pos := buf.Pos(s.location().Range.Start)
	s.line = pos.Line + 1
	s.st.GoTo(pos)
}

// Resolve just the two relevant lines, so a UTF-16 position in an unsaved
// document does not require copying and scanning the whole buffer.
func (s *symbolPeek) location() lsp.Location {
	loc := s.locs[s.sel]
	snap := s.st.Buffer.Snapshot()
	offset := func(p lsp.Position) int {
		if p.Line >= snap.LineCount() {
			return snap.Len()
		}
		col := lsp.PositionToOffset(snap.Line(p.Line), lsp.Position{Character: p.Character}, loc.Encoding)
		return snap.LineStart(p.Line) + col
	}
	return lsp.Location{Path: loc.Path, Range: lsp.Range{Start: offset(loc.Start), End: offset(loc.End)}}
}

func (w *Workbench) closePeek() {
	if d := &w.lsp.def; d.phase == defPeeking {
		d.tab.focusEditor = true
		w.cancelDefinition()
	}
}

func (w *Workbench) jumpToPeek() {
	d := &w.lsp.def
	if d.phase != defPeeking || !w.lookupCurrent() {
		return
	}
	s := d.peek
	if s.st == nil {
		s.jumpWhenReady = s.message == ""
		return
	}
	loc := s.location()
	w.cancelDefinition()
	// The same-file lookup also works without a workspace. Reuse the
	// displayed tab for unsaved external files and files in a split.
	if t := s.target; t != nil {
		w.nav.Visit(w.place())
		w.activate(t.id, false)
		ensureMarkdownSourceVisible(t)
		applyByteRange(t.st, loc.Range)
		t.focusEditor = true
		return
	}
	if t := w.jumpToLocation(loc); t != nil {
		t.focusEditor = true
	}
}
