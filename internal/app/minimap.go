package app

import (
	"context"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/minimap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// editorMinimapState holds the per-tab state for the code editor minimap.
type editorMinimapState struct {
	track minimapTrack
	cache minimapCache
	git   minimapGitCache
}

func (m *editorMinimapState) clear() {
	m.track.resetHover()
	m.track.dragging = false
	m.cache.clear()
	m.git.clear()
}

// minimapCache caches tokenized LineRuns for a buffer version.
// All fields are mutated only on the UI thread; background workers only read
// immutable Buffer snapshots and stateless Language.Tokenizer instances.
type minimapCache struct {
	buf        *editor.Buffer
	version    uint64
	lang       *editor.Language
	tabSize    int
	maxCols    int
	runs       []minimap.Run
	offsets    []int
	lineCount  int
	syntaxUsed bool

	pending     bool
	pendingBuf  *editor.Buffer
	pendingVer  uint64
	pendingLang *editor.Language
	pendingTab  int
	pendingCols int
	gen         uint64
	cancel      context.CancelFunc
}

func (mc *minimapCache) clear() {
	if mc.cancel != nil {
		mc.cancel()
		mc.cancel = nil
	}
	mc.gen++
	mc.buf = nil
	mc.version = 0
	mc.lang = nil
	mc.tabSize = 0
	mc.maxCols = 0
	mc.runs = nil
	mc.offsets = nil
	mc.lineCount = 0
	mc.syntaxUsed = false
	mc.pending = false
	mc.pendingBuf = nil
}

func (mc *minimapCache) lineRuns(line int) []minimap.Run {
	if line < 0 || line >= mc.lineCount || line+1 >= len(mc.offsets) {
		return nil
	}
	return mc.runs[mc.offsets[line]:mc.offsets[line+1]]
}

// sync ensures mc holds or is computing runs for buf at its current version.
// For small files (<= minimapAsyncThreshold lines) or when publish is nil, it
// computes synchronously; for larger files it computes in a goroutine and
// publishes via publish (Window.Update), discarding stale generations.
func (mc *minimapCache) sync(buf *editor.Buffer, tabSize, maxCols int, publish func(func())) {
	if buf == nil {
		mc.clear()
		return
	}
	ver := buf.Version()
	lang := buf.Language()
	if !mc.pending && mc.buf == buf && mc.version == ver && mc.lang == lang && mc.tabSize == tabSize && mc.maxCols == maxCols {
		return
	}
	if mc.pending && mc.pendingBuf == buf && mc.pendingVer == ver && mc.pendingLang == lang && mc.pendingTab == tabSize && mc.pendingCols == maxCols {
		return
	}
	if mc.cancel != nil {
		mc.cancel()
		mc.cancel = nil
	}
	mc.gen++
	seq := mc.gen
	snap := buf.Snapshot()

	if snap.LineCount() <= minimapAsyncThreshold || publish == nil {
		runs, offsets, n, syntaxUsed := computeMinimapRuns(context.Background(), snap, lang, tabSize, maxCols)
		mc.apply(seq, buf, ver, lang, tabSize, maxCols, runs, offsets, n, syntaxUsed)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	mc.cancel = cancel
	mc.pending = true
	mc.pendingBuf = buf
	mc.pendingVer = ver
	mc.pendingLang = lang
	mc.pendingTab = tabSize
	mc.pendingCols = maxCols

	go func() {
		defer cancel()
		runs, offsets, n, syntaxUsed := computeMinimapRuns(ctx, snap, lang, tabSize, maxCols)
		if ctx.Err() != nil {
			return
		}
		publish(func() {
			mc.apply(seq, buf, ver, lang, tabSize, maxCols, runs, offsets, n, syntaxUsed)
		})
	}()
}

func (mc *minimapCache) apply(seq uint64, buf *editor.Buffer, ver uint64, lang *editor.Language, tabSize, maxCols int, runs []minimap.Run, offsets []int, n int, syntaxUsed bool) {
	if mc.gen != seq {
		return
	}
	mc.cancel = nil
	mc.pending = false
	mc.pendingBuf = nil
	if buf == nil || buf.Version() != ver || buf.Language() != lang {
		return
	}
	mc.buf = buf
	mc.version = ver
	mc.lang = lang
	mc.tabSize = tabSize
	mc.maxCols = maxCols
	mc.runs = runs
	mc.offsets = offsets
	mc.lineCount = n
	mc.syntaxUsed = syntaxUsed
}

// computeMinimapRuns tokenizes snap (when lang has a Tokenizer and line count
// does not exceed minimapMaxSyntaxLines) and packs minimap.LineRuns for every
// line into a flat slice. Safe to run in a background goroutine.
func computeMinimapRuns(ctx context.Context, snap editor.Snapshot, lang *editor.Language, tabSize, maxCols int) (runs []minimap.Run, offsets []int, lineCount int, syntaxUsed bool) {
	n := snap.LineCount()
	offsets = make([]int, n+1)
	if n == 0 {
		return nil, offsets, 0, false
	}
	var tok editor.Tokenizer
	if lang != nil && lang.Tokenizer != nil && n <= minimapMaxSyntaxLines {
		tok = lang.Tokenizer
		syntaxUsed = true
	}
	runs = make([]minimap.Run, 0, n*2)
	var (
		toks  []editor.Token
		spans []minimap.Span
		state uint64
	)
	for i := 0; i < n; i++ {
		if i&511 == 0 && ctx.Err() != nil {
			return nil, nil, 0, false
		}
		line := snap.Line(i)
		spans = spans[:0]
		if tok != nil {
			toks, state = tok.Tokenize(line, state, toks[:0])
			for _, tk := range toks {
				spans = append(spans, minimap.Span{End: tk.End, Kind: uint8(tk.Kind)})
			}
		}
		offsets[i] = len(runs)
		runs = minimap.LineRuns(runs, line, tabSize, spans, maxCols)
	}
	offsets[n] = len(runs)
	return runs, offsets, n, syntaxUsed
}

// minimapGitCache caches git line change hunks between DiffBase and Buffer.
type minimapGitCache struct {
	base    *editor.Buffer
	baseVer uint64
	buf     *editor.Buffer
	bufVer  uint64
	hunks   []gitx.Hunk

	pending     bool
	pendingBase *editor.Buffer
	pendingBVer uint64
	pendingBuf  *editor.Buffer
	pendingVer  uint64
	gen         uint64
	cancel      context.CancelFunc
}

func (gc *minimapGitCache) clear() {
	if gc.cancel != nil {
		gc.cancel()
		gc.cancel = nil
	}
	gc.gen++
	gc.base = nil
	gc.buf = nil
	gc.hunks = nil
	gc.pending = false
	gc.pendingBase = nil
	gc.pendingBuf = nil
}

func (gc *minimapGitCache) sync(base, buf *editor.Buffer, publish func(func())) {
	if base == nil || buf == nil {
		gc.clear()
		return
	}
	bVer, ver := base.Version(), buf.Version()
	if !gc.pending && gc.base == base && gc.baseVer == bVer && gc.buf == buf && gc.bufVer == ver {
		return
	}
	if gc.pending && gc.pendingBase == base && gc.pendingBVer == bVer && gc.pendingBuf == buf && gc.pendingVer == ver {
		return
	}
	if gc.cancel != nil {
		gc.cancel()
		gc.cancel = nil
	}
	gc.gen++
	seq := gc.gen
	baseSnap, curSnap := base.Snapshot(), buf.Snapshot()
	if baseSnap.LineCount()+curSnap.LineCount() <= minimapAsyncThreshold*2 || publish == nil {
		hunks := gitx.LineChanges(baseSnap.String(), curSnap.String())
		gc.apply(seq, base, bVer, buf, ver, hunks)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	gc.cancel = cancel
	gc.pending = true
	gc.pendingBase = base
	gc.pendingBVer = bVer
	gc.pendingBuf = buf
	gc.pendingVer = ver
	go func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		hunks := gitx.LineChanges(baseSnap.String(), curSnap.String())
		if ctx.Err() != nil {
			return
		}
		publish(func() {
			gc.apply(seq, base, bVer, buf, ver, hunks)
		})
	}()
}

func (gc *minimapGitCache) apply(seq uint64, base *editor.Buffer, bVer uint64, buf *editor.Buffer, ver uint64, hunks []gitx.Hunk) {
	if gc.gen != seq {
		return
	}
	gc.cancel = nil
	gc.pending = false
	gc.pendingBase = nil
	gc.pendingBuf = nil
	if base == nil || buf == nil || base.Version() != bVer || buf.Version() != ver {
		return
	}
	gc.base = base
	gc.baseVer = bVer
	gc.buf = buf
	gc.bufVer = ver
	gc.hunks = hunks
}

func editorMinimapGeometry(st *editor.State, height float64) minimap.Geometry {
	if st == nil || st.Buffer == nil || height <= 0 {
		return minimap.Geometry{}
	}
	n := st.Buffer.LineCount()
	contentH := st.LineTop(n)
	edLineH := editorLineHeight(st)
	scale := float64(theme.MinimapRowHeight) / max(edLineH, 1)
	var maxScroll float64
	if !st.NoScrollPastEnd && !st.FitContent {
		maxScroll = max(0, contentH-edLineH)
	}
	return minimap.Geometry{
		ContentHeight:  contentH,
		ViewportHeight: st.ViewportHeight(),
		ScrollY:        st.ScrollY(),
		MaxScroll:      maxScroll,
		Height:         height,
		Scale:          scale,
		MinSlider:      float64(theme.MinimapSliderMin),
	}
}

func (w *Workbench) editorMinimapView(c *ui.Context, p *theme.Palette, t *docTab) {
	st := t.st
	if st == nil || st.Buffer == nil {
		return
	}
	m := &t.minimap
	tabSize := st.TabSize
	if tabSize <= 0 {
		if lang := st.Buffer.Language(); lang != nil && lang.TabSize > 0 {
			tabSize = lang.TabSize
		} else {
			tabSize = 4
		}
	}
	publish := func(fn func()) {
		w.update(func() {
			if w.hasTab(t) && w.set.EditorMinimap {
				fn()
			}
		})
	}
	m.cache.sync(st.Buffer, tabSize, theme.MinimapMaxCols, publish)
	m.git.sync(st.DiffBase, st.Buffer, publish)

	tr := &m.track
	box := ui.Box(c.Key("editor-minimap-" + strconv.Itoa(t.id))).
		Bind(&tr.handle).
		Width(theme.MinimapWidth).FillHeight().Shrink(0).
		Background(p.InsetFill()).
		Cursor(ui.CursorPointer).KeepFocus().
		Role(ui.RoleSlider).Label(locales.EditorMinimapLabel())

	hovered := box.Hovered()
	px, py, over := box.PointerPosition()
	tr.trackPointer(px, py, over, c.Now())
	bounds := tr.handle.Bounds(c)
	if bounds.H > 0 {
		tr.geom = editorMinimapGeometry(st, float64(bounds.H))
	}
	tr.syncHover(c, hovered, st.ScrollY(), st.Buffer.Version())

	now := c.Now()
	box.HandleInput(func(ev ui.InputEvent) bool {
		return tr.handleInput(ev, now, st.ScrollY, st.SetScrollY)
	})

	edTheme := w.editorTheme(p)
	diags := st.Diagnostics()
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		painter.Fill(ui.Rect{X: r.X, Y: r.Y, W: theme.Hairline, H: r.H}, p.Line, 0)
		geom := editorMinimapGeometry(st, float64(r.H))
		tr.geom = geom
		layout := geom.Layout()
		if layout.Scale <= 0 {
			return
		}
		n := st.Buffer.LineCount()
		if n > 0 && m.cache.lineCount > 0 {
			first := minimap.LineAt(n, st.LineTop, geom.ContentY(0))
			last := minimap.LineAt(n, st.LineTop, geom.ContentY(float64(r.H)))
			last = min(last, m.cache.lineCount-1)
			maxX := r.X + r.W - theme.MinimapPadX
			for i := first; i <= last; i++ {
				top := st.LineTop(i)
				nextTop := st.LineTop(i + 1)
				if nextTop <= top {
					continue
				}
				y := r.Y + float32(top*layout.Scale-layout.Offset)
				if y+theme.MinimapBlockHeight < r.Y || y > r.Y+r.H {
					continue
				}
				for _, run := range m.cache.lineRuns(i) {
					x := r.X + theme.MinimapPadX + float32(run.Start)*theme.MinimapColWidth
					if x >= maxX {
						break
					}
					rw := min(float32(run.End-run.Start)*theme.MinimapColWidth, maxX-x)
					if rw <= 0 {
						continue
					}
					col := edTheme.TokenColor(editor.TokenKind(run.Kind)).Alpha(theme.MinimapTokenAlpha)
					painter.Fill(ui.Rect{X: x, Y: y, W: rw, H: theme.MinimapBlockHeight}, col, 0)
				}
			}
		}

		// Git change markers on left edge.
		drawMinimapGitMarks(painter, r, p, st, layout, m.git.hunks)

		// Diagnostic markers (error/warning) on right edge.
		drawMinimapDiagMarks(painter, r, p, st, layout, diags)

		// Viewport slider.
		tr.drawSlider(painter, r, p, layout, hovered, true)
	})

	if tr.previewOpen && bounds.H > 0 && st.Buffer.LineCount() > 0 {
		geom := editorMinimapGeometry(st, float64(bounds.H))
		target := minimap.LineAt(st.Buffer.LineCount(), st.LineTop, geom.ContentY(tr.hoverY))
		w.minimapPreview = &minimapPreviewSpec{
			anchorBounds:    bounds,
			hoverY:          tr.hoverY,
			buf:             st.Buffer,
			targetLine:      target,
			tabSize:         tabSize,
			lineBackgrounds: []editor.LineBackground{{First: target, Last: target, Color: p.Hover}},
		}
	}
}

func drawMinimapGitMarks(painter *ui.Painter, r ui.Rect, p *theme.Palette, st *editor.State, layout minimap.Layout, hunks []gitx.Hunk) {
	if len(hunks) == 0 || st.Buffer == nil {
		return
	}
	n := st.Buffer.LineCount()
	for _, h := range hunks {
		var col ui.Color
		switch h.Kind {
		case gitx.Added:
			col = p.Added
		case gitx.Modified:
			col = p.Modified
		case gitx.Deleted:
			col = p.Deleted
		default:
			continue
		}
		startLine := max(0, min(h.Start, n))
		endLine := max(startLine, min(h.Start+h.Count, n))
		y0 := r.Y + float32(st.LineTop(startLine)*layout.Scale-layout.Offset)
		y1 := r.Y + float32(st.LineTop(endLine)*layout.Scale-layout.Offset)
		mh := max(y1-y0, theme.MinimapMarkMinHeight)
		if y0+mh < r.Y || y0 > r.Y+r.H {
			continue
		}
		painter.Fill(ui.Rect{X: r.X + theme.Hairline, Y: y0, W: theme.MinimapMarkWidth, H: mh}, col, 0)
	}
}

func drawMinimapDiagMarks(painter *ui.Painter, r ui.Rect, p *theme.Palette, st *editor.State, layout minimap.Layout, diags []editor.Diagnostic) {
	if len(diags) == 0 || st.Buffer == nil {
		return
	}
	buf := st.Buffer
	n := buf.LineCount()
	if n == 0 {
		return
	}
	// Draw warnings first so errors paint on top if both exist on the same line.
	for _, sev := range [...]editor.Severity{editor.SeverityWarning, editor.SeverityError} {
		col := p.Warning
		if sev == editor.SeverityError {
			col = p.Deleted
		}
		lastLine := -1
		for _, d := range diags {
			if d.Severity != sev {
				continue
			}
			line := buf.Pos(min(max(d.Start, 0), buf.Len())).Line
			if line == lastLine || line >= n {
				continue
			}
			lastLine = line
			y0 := r.Y + float32(st.LineTop(line)*layout.Scale-layout.Offset)
			y1 := r.Y + float32(st.LineTop(line+1)*layout.Scale-layout.Offset)
			mh := max(y1-y0, theme.MinimapMarkMinHeight)
			if y0+mh < r.Y || y0 > r.Y+r.H {
				continue
			}
			painter.Fill(ui.Rect{
				X: r.X + r.W - theme.MinimapMarkWidth - theme.Hairline,
				Y: y0,
				W: theme.MinimapMarkWidth,
				H: mh,
			}, col, 0)
		}
	}
}
