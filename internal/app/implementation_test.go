package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func implementationWorkbench(t *testing.T) (w *Workbench, src *docTab, target string, updates chan func()) {
	t.Helper()
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	source := filepath.Join(ws.Root(), "shape.go")
	target = filepath.Join(ws.Root(), "square.go")
	for path, text := range map[string]string{
		source: "package p\n\ntype Shape interface{ Area() int }\n",
		target: "package p\n\ntype Square struct{}\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w = New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.ws, w.wsCtx = ws, t.Context()
	updates = make(chan func(), 64)
	w.updateFn = func(f func()) { updates <- f }
	src = w.openFile(source, false)
	pumpUpdatesUntil(t, updates, func() bool { return src.kind == kindText })
	return w, src, target, updates
}

func beginImplementation(w *Workbench, tab *docTab) uint64 {
	return w.lsp.def.begin(time.Now(), tab, 0, tab.st.Cursor(), tab.st.Buffer.Version(), lookupImplementation)
}

func TestImplementationSingleResultJumps(t *testing.T) {
	w, src, target, updates := implementationWorkbench(t)
	from := w.place()
	gen := beginImplementation(w, src)
	loc := lsp.Location{Path: target, Range: lsp.Range{Start: 16, End: 22}}
	w.finishLookup(src, w.lsp.gen, gen, lookupResult{locs: []lsp.Location{loc}, kind: lookupImplementation}, nil)

	tab := w.activeTab()
	if tab == nil || tab.path != target || w.lsp.defPicker.open {
		t.Fatalf("active tab = %+v, picker open = %t, want %s without a picker", tab, w.lsp.defPicker.open, target)
	}
	pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
	if got := tab.st.SelectedText(); got != "Square" {
		t.Errorf("selected %q, want Square", got)
	}
	w.goBack()
	if got := w.place(); got != from {
		t.Errorf("back = %+v, want %+v", got, from)
	}
}

func TestImplementationSeveralResultsOpenPicker(t *testing.T) {
	w, src, target, _ := implementationWorkbench(t)
	gen := beginImplementation(w, src)
	locs := []lsp.Location{{Path: target, Range: lsp.Range{Start: 16, End: 22}}, {Path: src.path, Range: lsp.Range{Start: 16, End: 21}}}
	targets := []defTarget{{loc: locs[0], line: 3}, {loc: locs[1], line: 3}}
	w.finishLookup(src, w.lsp.gen, gen, lookupResult{locs: locs, kind: lookupImplementation}, targets)

	picker := &w.lsp.defPicker
	if !picker.open || picker.kind != lookupImplementation || len(picker.items) != 2 || w.activeTab() != src {
		t.Fatalf("picker = %+v, active = %+v, want two implementations over the source", picker, w.activeTab())
	}
	if got := picker.kind.text().title(2); got != locales.LspImplementationsTitle(2) {
		t.Errorf("picker title = %q", got)
	}
}

func TestImplementationWithoutTargetExplains(t *testing.T) {
	w, src, _, _ := implementationWorkbench(t)
	for _, tc := range []struct {
		name  string
		res   lookupResult
		phase defPhase
		want  string
	}{
		{"empty", lookupResult{}, defEmpty, locales.LspNoImplementation()},
		{"unsupported", lookupResult{err: lsp.ErrUnsupported}, defEmpty, locales.LspImplementationUnsupported()},
		{"server error", lookupResult{err: errors.New("boom")}, defError, locales.LspImplementationFailed("boom")},
		{"timeout", lookupResult{timedOut: true}, defTimeout, locales.LspImplementationTimeout()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gen := beginImplementation(w, src)
			w.lsp.def.tick(time.Now().Add(definitionPendingDelay))
			if got := w.lsp.def.message; got != locales.LspImplementationPending() {
				t.Errorf("pending message = %q", got)
			}
			tc.res.kind = lookupImplementation
			w.finishLookup(src, w.lsp.gen, gen, tc.res, nil)
			if d := &w.lsp.def; d.phase != tc.phase || d.message != tc.want {
				t.Errorf("phase = %d, message = %q, want %d, %q", d.phase, d.message, tc.phase, tc.want)
			}
			if w.activeTab() != src || w.lsp.defPicker.open {
				t.Error("a lookup without a target left the source")
			}
		})
	}

	w.run("editor.implementation")
	if d := &w.lsp.def; d.phase != defEmpty || d.message != locales.LspImplementationNoServer() {
		t.Errorf("without a server: phase = %d, message = %q", d.phase, d.message)
	}
}

func TestImplementationDropsStaleResults(t *testing.T) {
	w, src, target, _ := implementationWorkbench(t)
	res := lookupResult{locs: []lsp.Location{{Path: target}}, kind: lookupImplementation}
	stale := beginImplementation(w, src)
	gen := beginImplementation(w, src)
	w.finishLookup(src, w.lsp.gen, stale, res, nil)
	w.finishLookup(src, w.lsp.gen+1, gen, res, nil)
	w.finishLookup(&docTab{id: -1}, w.lsp.gen, gen, res, nil)
	if w.activeTab() != src || w.lsp.def.gen != gen || !w.lsp.def.inFlight() {
		t.Fatalf("a stale result was applied: active = %+v, state = %+v", w.activeTab(), w.lsp.def)
	}
}
