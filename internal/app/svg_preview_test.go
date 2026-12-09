package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/outline"
	"github.com/Licoy/huncrow/internal/theme"
)

const testSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 12"><rect width="24" height="12"/></svg>`

func TestSVGPreviewModes(t *testing.T) {
	w := New(Options{})
	svgTab := makeEditorTab(1, "/tmp/icon.SVG", testSVG)
	txtTab := makeEditorTab(2, "/tmp/notes.txt", testSVG)
	w.tabs = []*docTab{svgTab, txtTab}
	w.active = svgTab.id

	if w.initialMarkdownMode(svgTab.path) != mdModePreview || w.initialMarkdownMode(txtTab.path) != mdModeEdit {
		t.Fatal("an SVG opens in preview, other text in source edit")
	}
	if !isSVGTab(svgTab) || !isPreviewTab(svgTab) || isMarkdownTab(svgTab) || isPreviewTab(txtTab) {
		t.Fatal("only the .svg tab has the SVG preview")
	}
	svgTab.mdMode = mdModePreview
	w.toggleMarkdownPreview(svgTab)
	if svgTab.mdMode != mdModeEdit {
		t.Fatalf("toggle from preview = %v, want source edit", svgTab.mdMode)
	}
	w.toggleMarkdownSplit(svgTab)
	if svgTab.mdMode != mdModeSplit {
		t.Fatalf("toggle split = %v, want split", svgTab.mdMode)
	}
	w.setMarkdownMode(txtTab, mdModePreview)
	if txtTab.mdMode != mdModeEdit {
		t.Fatal("plain text has no preview mode")
	}

	svgCmds := 0
	for _, cmd := range w.omniCommands() {
		if strings.HasPrefix(cmd.name, "SVG") {
			svgCmds++
		}
	}
	if svgCmds != 3 {
		t.Fatalf("SVG omnibar commands = %d, want 3", svgCmds)
	}

	svgTab.mdMode = mdModePreview
	w.jumpToOutlineSymbol(svgTab, outline.Symbol{})
	if svgTab.mdMode != mdModeEdit {
		t.Fatal("going to a symbol of an SVG in preview shows its source")
	}
}

func TestSVGPreviewSessionModes(t *testing.T) {
	for _, path := range []string{"/tmp/icon.svg", "/tmp/README.md"} {
		for _, mode := range []markdownMode{mdModeEdit, mdModeSplit, mdModePreview} {
			if got := parseMarkdownModeForPath(path, markdownModeName(path, mode)); got != mode {
				t.Errorf("%s: mode %v restores as %v", path, mode, got)
			}
		}
	}
	if parseMarkdownModeForPath("/tmp/icon.svg", "") != mdModePreview {
		t.Error("an SVG saved without a mode restores in preview")
	}
	if parseMarkdownModeForPath("/tmp/notes.txt", "preview") != mdModeEdit {
		t.Error("plain text restores in source edit")
	}
}

func TestSVGFit(t *testing.T) {
	room := ui.Rect{X: 10, Y: 20, W: 800, H: 600}
	for _, tt := range []struct {
		name string
		w, h float32
		want ui.Rect
	}{
		{"small enlarges at most the max zoom", 24, 12, ui.Rect{X: 314, Y: 272, W: 24 * theme.SVGPreviewMaxZoom, H: 12 * theme.SVGPreviewMaxZoom}},
		{"large shrinks to fit", 2000, 1000, ui.Rect{X: 10, Y: 120, W: 800, H: 400}},
		{"tall fits the height", 300, 1200, ui.Rect{X: 335, Y: 20, W: 150, H: 600}},
		{"no size", 0, 10, ui.Rect{}},
	} {
		if got := svgFit(room, tt.w, tt.h); !nearRect(got, tt.want) {
			t.Errorf("%s: svgFit = %+v, want %+v", tt.name, got, tt.want)
		}
	}
	if got := svgFit(ui.Rect{}, 24, 24); got != (ui.Rect{}) {
		t.Errorf("svgFit in an empty room = %+v", got)
	}
}

func nearRect(a, b ui.Rect) bool {
	return absFloat32(a.X-b.X) < 0.01 && absFloat32(a.Y-b.Y) < 0.01 && absFloat32(a.W-b.W) < 0.01 && absFloat32(a.H-b.H) < 0.01
}

func TestSVGPixels(t *testing.T) {
	if w, h := svgPixels(192, 96, 2); w != 384 || h != 192 {
		t.Errorf("svgPixels at 2x = %dx%d, want 384x192", w, h)
	}
	if w, h := svgPixels(100, 50, 0); w != 100 || h != 50 {
		t.Errorf("svgPixels at unknown scale = %dx%d, want 100x50", w, h)
	}
	if w, h := svgPixels(0, 50, 2); w != 0 || h != 0 {
		t.Errorf("svgPixels of nothing = %dx%d", w, h)
	}
	for _, size := range [][2]float32{{4000, 4000}, {20000, 10}, {3000, 2500}} {
		w, h := svgPixels(size[0], size[1], 2)
		if w < 1 || h < 1 || w > svgMaxSide || h > svgMaxSide || w*h > svgMaxPixels {
			t.Errorf("svgPixels(%v) = %dx%d, over the limits", size, w, h)
		}
		if ratio, want := float64(w)/float64(h), float64(size[0]/size[1]); want < 1000 && (ratio < want*0.99 || ratio > want*1.01) {
			t.Errorf("svgPixels(%v) = %dx%d, changes the aspect ratio", size, w, h)
		}
	}
}

func TestParseSVGPreview(t *testing.T) {
	r := parseSVGPreview(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 20"><filter id="f"/><rect filter="url(#f)" width="5" height="5"/></svg>`)
	if r.err != nil || r.svg == nil || r.w != 10 || r.h != 20 || !strings.Contains(r.unsupported, "filter") {
		t.Fatalf("parse = %+v", r)
	}
	if r := parseSVGPreview("<svg>" + strings.Repeat("<rect/>", document.SVGMaxElements) + "</svg>"); !errors.Is(r.err, document.ErrSVGTooComplex) || r.svg != nil {
		t.Errorf("too complex = %+v", r)
	}
	for _, src := range []string{"", `<svg viewBox="0 0 10 10"><rect`, `<html/>`} {
		if r := parseSVGPreview(src); r.err == nil || r.svg != nil {
			t.Errorf("parse %q = %+v, want an error", src, r)
		}
	}
}

func TestSVGPreviewFollowsEdits(t *testing.T) {
	w := New(Options{})
	updates := make(chan func(), 8)
	w.updateFn = func(fn func()) { updates <- fn }
	tab := makeEditorTab(1, "/tmp/icon.svg", testSVG)
	w.tabs = []*docTab{tab}
	pump := func() {
		t.Helper()
		select {
		case fn := <-updates:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("no update")
		}
	}

	w.syncSVGPreview(tab)
	if !tab.svg.parsing {
		t.Fatal("the first parse starts at once")
	}
	pump()
	s := &tab.svg
	if s.parsing || !s.parsed || s.err != nil || s.svg == nil || s.w != 24 || s.h != 12 || s.ver != tab.st.Buffer.Version() {
		t.Fatalf("after the first parse: %+v", s)
	}
	first, seq := s.svg, s.seq
	w.syncSVGPreview(tab)
	if s.parsing {
		t.Fatal("an unchanged source parses once")
	}

	tab.st.Buffer.Set(`<svg viewBox="0 0 10 10"><rect`)
	w.syncSVGPreview(tab)
	pump() // edits settle
	pump() // parse done
	if s.err == nil || s.svg != first || s.seq != seq || s.ver != tab.st.Buffer.Version() {
		t.Fatalf("a source in error keeps the last preview: %+v", s)
	}

	tab.st.Buffer.Set(strings.Replace(testSVG, "0 0 24 12", "0 0 40 10", 1))
	w.syncSVGPreview(tab)
	pump()
	pump()
	if s.err != nil || s.svg == first || s.seq != seq+1 || s.w != 40 || s.h != 10 {
		t.Fatalf("a fixed source previews again: %+v", s)
	}
}

func TestSVGPreviewDrawsAtPaneSize(t *testing.T) {
	w := New(Options{})
	updates := make(chan func(), 8)
	w.updateFn = func(fn func()) { updates <- fn }
	tab := makeEditorTab(1, "/tmp/icon.svg", testSVG)
	w.tabs = []*docTab{tab}
	pump := func() {
		t.Helper()
		select {
		case fn := <-updates:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("no update")
		}
	}
	w.syncSVGPreview(tab)
	pump()
	s := &tab.svg

	want := svgRaster{seq: s.seq, w: 48, h: 24}
	w.drawSVGPreview(tab, want)
	if !s.drawing {
		t.Fatal("the first bitmap draws at once")
	}
	w.drawSVGPreview(tab, svgRaster{seq: s.seq, w: 96, h: 48})
	pump()
	if s.drawing || s.bmp == nil || s.have != want {
		t.Fatalf("after drawing: have %+v, bitmap %v", s.have, s.bmp != nil)
	}
	if w, h := ui.ImageSize(s.bmp); w != 48 || h != 24 {
		t.Fatalf("bitmap = %vx%v, want 48x24", w, h)
	}

	// The pane asked for another size meanwhile: it draws once it settles.
	bigger := svgRaster{seq: s.seq, w: 96, h: 48}
	w.drawSVGPreview(tab, bigger)
	pump() // the pane settles
	pump() // drawn
	if s.have != bigger {
		t.Fatalf("after resizing: have %+v, want %+v", s.have, bigger)
	}
	w.drawSVGPreview(tab, bigger)
	if s.drawing {
		t.Fatal("a bitmap of the size wanted is not drawn again")
	}
}
