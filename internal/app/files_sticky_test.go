package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
)

type testStickyRow struct {
	path  string
	depth int
}

func testStickySource(rows []testStickyRow) treeStickySource {
	return treeStickySource{
		Count: func() int { return len(rows) },
		Item:  func(i int) string { return rows[i].path },
		Depth: func(i int) int { return rows[i].depth },
	}
}

func stickyPaths(st treeStickyState) []string {
	out := make([]string, len(st.Entries))
	for i, e := range st.Entries {
		out[i] = e.Path
	}
	return out
}

func TestTreeStickyEmptyAndSmallTrees(t *testing.T) {
	const rowH = float32(24)

	// Nil callbacks and empty tree.
	if st := computeTreeSticky(treeStickySource{}, 50, rowH, 400, 7, 0.4); len(st.Entries) != 0 {
		t.Fatalf("nil source sticky = %+v, want empty", st)
	}
	if st := computeTreeSticky(testStickySource(nil), 50, rowH, 400, 7, 0.4); len(st.Entries) != 0 {
		t.Fatalf("empty tree sticky = %+v, want empty", st)
	}

	// Flat files, collapsed folders, and empty open folders (none have deeper following rows).
	flat := []testStickyRow{
		{path: "collapsed_dir", depth: 0},
		{path: "empty_dir", depth: 0},
		{path: "a.go", depth: 0},
		{path: "b.go", depth: 0},
		{path: "c.go", depth: 0},
	}
	for _, scrollY := range []float32{-10, 0, 1, 24, 36, 96, 500} {
		if st := computeTreeSticky(testStickySource(flat), scrollY, rowH, 400, 7, 0.4); len(st.Entries) != 0 {
			t.Fatalf("flat tree at scrollY=%v sticky = %+v, want empty", scrollY, st)
		}
	}

	// Nested tree at top of list (scrollY == 0) or invalid/tiny viewport caps.
	nested := []testStickyRow{
		{path: "a", depth: 0},
		{path: "a/f1", depth: 1},
		{path: "a/f2", depth: 1},
	}
	if st := computeTreeSticky(testStickySource(nested), 0, rowH, 400, 7, 0.4); len(st.Entries) != 0 {
		t.Fatalf("top of list sticky = %+v, want empty", st)
	}
	if st := computeTreeSticky(testStickySource(nested), 12, rowH, 50, 7, 0.4); len(st.Entries) != 0 {
		t.Fatalf("tiny viewport (50*0.4=20 < 24) sticky = %+v, want empty", st)
	}
	if st := computeTreeSticky(testStickySource(nested), 12, rowH, 0, 7, 0.4); len(st.Entries) != 0 {
		t.Fatalf("zero viewport sticky = %+v, want empty", st)
	}
	if st := computeTreeSticky(testStickySource(nested), 12, rowH, 400, 0, 0.4); len(st.Entries) != 0 {
		t.Fatalf("zero maxLines sticky = %+v, want empty", st)
	}
	if st := computeTreeSticky(testStickySource(nested), 12, 0, 400, 7, 0.4); len(st.Entries) != 0 {
		t.Fatalf("zero rowHeight sticky = %+v, want empty", st)
	}
}

func TestTreeStickyNestedHierarchyAndTransitions(t *testing.T) {
	const (
		rowH = float32(24)
		vpH  = float32(480)
	)
	// Row layout (each 24 DIPs):
	// 0: a          [0, 24)
	// 1:   a/b      [24, 48)
	// 2:     a/b/c  [48, 72)
	// 3:       f1   [72, 96)
	// 4:       f2   [96, 120)
	// 5:       f3   [120, 144)
	// 6:       f4   [144, 168)   <- end of c (168)
	// 7:     sib    [168, 192)   <- end of b (192)
	// 8:   tail     [192, 216)   <- end of a (216)
	// 9: x          [216, 240)
	// 10:  x1       [240, 264)
	// 11:  x2       [264, 288)
	rows := []testStickyRow{
		{path: "a", depth: 0},
		{path: "a/b", depth: 1},
		{path: "a/b/c", depth: 2},
		{path: "a/b/c/f1", depth: 3},
		{path: "a/b/c/f2", depth: 3},
		{path: "a/b/c/f3", depth: 3},
		{path: "a/b/c/f4", depth: 3},
		{path: "a/b/sib", depth: 2},
		{path: "a/tail", depth: 1},
		{path: "x", depth: 0},
		{path: "x/x1", depth: 1},
		{path: "x/x2", depth: 1},
	}
	src := testStickySource(rows)

	cases := []struct {
		name       string
		scrollY    float32
		wantPaths  []string
		wantOffset float32
		wantHeight float32
	}{
		{"top", 0, nil, 0, 0},
		{"just scrolled 1px", 1, []string{"a", "a/b", "a/b/c"}, 0, 72},
		{"mid nested", 72, []string{"a", "a/b", "a/b/c"}, 0, 72},
		{"exact end of c touching bottom", 96, []string{"a", "a/b", "a/b/c"}, 0, 72},
		{"c pushing up halfway", 108, []string{"a", "a/b", "a/b/c"}, -12, 60},
		{"c gone, sib under b", 120, []string{"a", "a/b"}, 0, 48},
		{"exact end of b touching bottom", 144, []string{"a", "a/b"}, 0, 48},
		{"b pushing up halfway", 156, []string{"a", "a/b"}, -12, 36},
		{"b gone, tail under a", 168, []string{"a"}, 0, 24},
		{"exact end of a touching bottom", 192, []string{"a"}, 0, 24},
		{"a pushing up halfway", 204, []string{"a"}, -12, 12},
		{"exact top of x", 216, nil, 0, 0},
		{"1px into x", 217, []string{"x"}, 0, 24},
		{"mid x", 240, []string{"x"}, 0, 24},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := computeTreeSticky(src, tc.scrollY, rowH, vpH, 7, 0.4)
			if !slices.Equal(stickyPaths(got), tc.wantPaths) {
				t.Fatalf("scrollY=%v paths = %v, want %v", tc.scrollY, stickyPaths(got), tc.wantPaths)
			}
			if got.LastNodeOffset != tc.wantOffset {
				t.Fatalf("scrollY=%v LastNodeOffset = %v, want %v", tc.scrollY, got.LastNodeOffset, tc.wantOffset)
			}
			if got.TotalHeight != tc.wantHeight {
				t.Fatalf("scrollY=%v TotalHeight = %v, want %v", tc.scrollY, got.TotalHeight, tc.wantHeight)
			}
		})
	}
}

func TestTreeStickySharedScopeEndPushUp(t *testing.T) {
	const (
		rowH = float32(24)
		vpH  = float32(480)
	)
	// Both a and a/b end at row 3 (y=96), immediately followed by root sibling x.
	rows := []testStickyRow{
		{path: "a", depth: 0},
		{path: "a/b", depth: 1},
		{path: "a/b/f1", depth: 2},
		{path: "a/b/f2", depth: 2},
		{path: "x", depth: 0},
		{path: "x/x1", depth: 1},
	}
	src := testStickySource(rows)

	cases := []struct {
		scrollY    float32
		wantPaths  []string
		wantOffset float32
		wantHeight float32
	}{
		{48, []string{"a", "a/b"}, 0, 48},
		{60, []string{"a", "a/b"}, -12, 36},
		{72, []string{"a"}, 0, 24},
		{84, []string{"a"}, -12, 12},
		{96, nil, 0, 0},
		{97, []string{"x"}, 0, 24},
	}
	for _, tc := range cases {
		got := computeTreeSticky(src, tc.scrollY, rowH, vpH, 7, 0.4)
		if !slices.Equal(stickyPaths(got), tc.wantPaths) || got.LastNodeOffset != tc.wantOffset || got.TotalHeight != tc.wantHeight {
			t.Fatalf("scrollY=%v got=%+v (paths=%v), want paths=%v offset=%v height=%v",
				tc.scrollY, got, stickyPaths(got), tc.wantPaths, tc.wantOffset, tc.wantHeight)
		}
	}
}

func TestTreeStickyAdjacentSiblingSubfolders(t *testing.T) {
	const (
		rowH = float32(24)
		vpH  = float32(480)
	)
	// 0: a      [0, 24)
	// 1:   b1   [24, 48)
	// 2:     f1 [48, 72)
	// 3:   b2   [72, 96)
	// 4:     f2 [96, 120)
	// 5:     f3 [120, 144)
	rows := []testStickyRow{
		{path: "a", depth: 0},
		{path: "a/b1", depth: 1},
		{path: "a/b1/f1", depth: 2},
		{path: "a/b2", depth: 1},
		{path: "a/b2/f2", depth: 2},
		{path: "a/b2/f3", depth: 2},
	}
	src := testStickySource(rows)

	if got := computeTreeSticky(src, 36, rowH, vpH, 7, 0.4); !slices.Equal(stickyPaths(got), []string{"a", "a/b1"}) || got.LastNodeOffset != -12 {
		t.Fatalf("scrollY=36 got=%+v, want [a a/b1] offset=-12", got)
	}
	if got := computeTreeSticky(src, 48, rowH, vpH, 7, 0.4); !slices.Equal(stickyPaths(got), []string{"a"}) || got.LastNodeOffset != 0 {
		t.Fatalf("scrollY=48 got=%+v, want [a] offset=0", got)
	}
	if got := computeTreeSticky(src, 49, rowH, vpH, 7, 0.4); !slices.Equal(stickyPaths(got), []string{"a", "a/b2"}) || got.LastNodeOffset != 0 {
		t.Fatalf("scrollY=49 got=%+v, want [a a/b2] offset=0", got)
	}
}

func TestTreeStickyDeepNestingAndViewportRatioCap(t *testing.T) {
	const rowH = float32(24)
	var rows []testStickyRow
	for d := range 10 {
		rows = append(rows, testStickyRow{path: fmt.Sprintf("d%d", d), depth: d})
	}
	for i := range 20 {
		rows = append(rows, testStickyRow{path: fmt.Sprintf("file%02d.go", i), depth: 10})
	}
	// Sibling at depth 3 right after the deep subtree so d3's scope ends at row 30 (y=720).
	rows = append(rows, testStickyRow{path: "d3_sibling", depth: 3})
	src := testStickySource(rows)

	// Large viewport (800px, 40% = 320px -> 13 rows), capped by maxLines = 7.
	got := computeTreeSticky(src, 300, rowH, 800, 7, 0.4)
	want7 := []string{"d0", "d1", "d2", "d3", "d4", "d5", "d6"}
	if !slices.Equal(stickyPaths(got), want7) || got.TotalHeight != 7*rowH {
		t.Fatalf("maxLines cap: got paths=%v height=%v, want %v (%v)", stickyPaths(got), got.TotalHeight, want7, 7*rowH)
	}

	// Compact viewport (240px, 40% = 96px -> 4 rows), capped by viewport ratio.
	got = computeTreeSticky(src, 300, rowH, 240, 7, 0.4)
	want4 := []string{"d0", "d1", "d2", "d3"}
	if !slices.Equal(stickyPaths(got), want4) || got.TotalHeight != 4*rowH {
		t.Fatalf("viewport ratio cap: got paths=%v height=%v, want %v (%v)", stickyPaths(got), got.TotalHeight, want4, 4*rowH)
	}

	// Push-up still tracks the capped innermost ancestor (d3, scope ends at y=30*24=720).
	// At scrollY=636, 4 sticky slots occupy [636, 732), so d3 pushes up by 720-732 = -12.
	got = computeTreeSticky(src, 636, rowH, 240, 7, 0.4)
	if !slices.Equal(stickyPaths(got), want4) || got.LastNodeOffset != -12 || got.TotalHeight != 4*rowH-12 {
		t.Fatalf("capped push-up: got=%+v (paths=%v), want %v offset=-12 height=%v", got, stickyPaths(got), want4, 4*rowH-12)
	}
}

func TestTreeStickyMultiRootComposition(t *testing.T) {
	const (
		rowH = float32(24)
		vpH  = float32(480)
	)
	rows := []testStickyRow{
		{path: "/repoA", depth: 0},
		{path: "/repoA/pkg", depth: 1},
		{path: "/repoA/pkg/a1.go", depth: 2},
		{path: "/repoA/pkg/a2.go", depth: 2},
		{path: "/repoA/pkg/a3.go", depth: 2},
		{path: "/repoB", depth: 0},
		{path: "/repoB/cmd", depth: 1},
		{path: "/repoB/cmd/main.go", depth: 2},
		{path: "/repoB/cmd/util.go", depth: 2},
	}
	src := testStickySource(rows)

	// Inside repoA/pkg.
	if got := computeTreeSticky(src, 24, rowH, vpH, 7, 0.4); !slices.Equal(stickyPaths(got), []string{"/repoA", "/repoA/pkg"}) {
		t.Fatalf("inside repoA/pkg: got %v, want [/repoA /repoA/pkg]", stickyPaths(got))
	}
	// Exact start of repoB (row 5 -> y=120): repoA is gone.
	if got := computeTreeSticky(src, 120, rowH, vpH, 7, 0.4); len(got.Entries) != 0 {
		t.Fatalf("at start of repoB: got %v, want empty", stickyPaths(got))
	}
	// Inside repoB/cmd.
	if got := computeTreeSticky(src, 121, rowH, vpH, 7, 0.4); !slices.Equal(stickyPaths(got), []string{"/repoB", "/repoB/cmd"}) {
		t.Fatalf("inside repoB/cmd: got %v, want [/repoB /repoB/cmd]", stickyPaths(got))
	}
}

func TestTreeStickyScrollTopRowClearsAncestors(t *testing.T) {
	const (
		rowH = float32(24)
		vpH  = float32(480)
	)
	rows := []testStickyRow{
		{path: "a", depth: 0},
		{path: "a/f0", depth: 1},
		{path: "a/f1", depth: 1},
		{path: "a/b", depth: 1},
		{path: "a/b/f2", depth: 2},
		{path: "a/b/c", depth: 2},
		{path: "a/b/c/f3", depth: 3},
		{path: "a/b/c/f4", depth: 3},
	}
	src := testStickySource(rows)

	st := computeTreeSticky(src, 120, rowH, vpH, 7, 0.4)
	if !slices.Equal(stickyPaths(st), []string{"a", "a/b", "a/b/c"}) {
		t.Fatalf("initial sticky = %v, want [a a/b a/b/c]", stickyPaths(st))
	}

	// Scrolling to stickyScrollTopRow for each sticky entry reveals that entry
	// right below its parent sticky rows, unobstructed.
	for slot, entry := range st.Entries {
		topRow := stickyScrollTopRow(entry.RowIndex, slot)
		after := computeTreeSticky(src, float32(topRow)*rowH, rowH, vpH, 7, 0.4)
		if slices.Contains(stickyPaths(after), entry.Path) {
			t.Fatalf("after scrolling to %q (slot=%d topRow=%d), sticky still contains it: %v",
				entry.Path, slot, topRow, stickyPaths(after))
		}
		entryScreenY := float32(entry.RowIndex-topRow) * rowH
		if entryScreenY < after.TotalHeight {
			t.Fatalf("after scrolling to %q, entryScreenY=%v < sticky.TotalHeight=%v",
				entry.Path, entryScreenY, after.TotalHeight)
		}
	}
}

func buildNestedStickyWorkspace(t *testing.T) (*Workbench, string, map[string]string) {
	t.Helper()
	w := newTestWorkbench(t, "")
	files := map[string]string{
		"alpha/aa_dir/d0.txt": "d0",
		"alpha/aa_dir/d1.txt": "d1",
		"alpha/aa_dir/d2.txt": "d2",
		"alpha/aa_dir/d3.txt": "d3",
		"alpha/a_head.txt":    "head",
		"zeta/z01.txt":        "z1",
		"zeta/z02.txt":        "z2",
		"zeta/z03.txt":        "z3",
	}
	for i := range 24 {
		files[fmt.Sprintf("alpha/beta/gamma/f%02d.txt", i)] = fmt.Sprintf("file %d", i)
	}
	root := attachTestWorkspace(t, w, files)

	paths := map[string]string{
		"alpha":  filepath.Join(root, "alpha"),
		"aa_dir": filepath.Join(root, "alpha", "aa_dir"),
		"beta":   filepath.Join(root, "alpha", "beta"),
		"gamma":  filepath.Join(root, "alpha", "beta", "gamma"),
		"zeta":   filepath.Join(root, "zeta"),
	}
	for _, dir := range []string{paths["alpha"], paths["aa_dir"], paths["beta"], paths["gamma"], paths["zeta"]} {
		entries, err := w.ws.List(dir)
		if err != nil {
			t.Fatal(err)
		}
		w.tree.setEntries(dir, entries)
		w.tree.state.Open.Add(dir)
	}
	return w, root, paths
}

func TestFileTreeStickyScrollInteractionAndThemes(t *testing.T) {
	w, _, paths := buildNestedStickyWorkspace(t)
	mode := theme.ModeLight
	var viewportH float32
	tt := ui.NewTester(func(c *ui.Context) {
		w.services = c.Services()
		p := theme.Apply(c, mode)
		w.filesView(c, p)
		w.contextMenuView(c, p)
		viewportH = w.tree.state.List.Bounds(c).H
	}, 320, 300)
	tt.Frame()
	tt.Frame()
	if viewportH <= 0 {
		t.Fatalf("expected positive outline viewport height, got %v", viewportH)
	}

	// At top of tree, no sticky folders are pinned.
	if st := w.currentTreeSticky(viewportH); len(st.Entries) != 0 {
		t.Fatalf("at top, sticky = %+v, want empty", st)
	}

	// Scroll down into alpha/beta/gamma (beta is at row 6, gamma at row 7).
	tt.Scroll(160, 120, 0, 260)
	tt.Frame()
	if w.tree.scroll.Y <= 0 {
		t.Fatalf("expected tree scroll.Y > 0 after scroll, got %v", w.tree.scroll.Y)
	}
	if got := stickyPaths(w.currentTreeSticky(viewportH)); !slices.Equal(got, []string{paths["alpha"], paths["beta"], paths["gamma"]}) {
		t.Fatalf("scrolled sticky ancestors = %v, want [alpha beta gamma]", got)
	}

	// Both dark and light themes render cleanly with sticky overlay active.
	mode = theme.ModeDark
	tt.Frame()
	mode = theme.ModeLight
	tt.Frame()

	// Mouse wheel scrolling while hovering directly over the sticky overlay scrolls the tree.
	beforeWheelY := w.tree.scroll.Y
	tt.Scroll(160, 40, 0, 48)
	tt.Frame()
	if w.tree.scroll.Y <= beforeWheelY {
		t.Fatalf("scrolling over sticky overlay did not scroll outline: before=%v after=%v", beforeWheelY, w.tree.scroll.Y)
	}

	// Right-clicking sticky row "beta" opens its folder context menu without
	// yanking scroll position or collapsing beta.
	beforeCtxScrollY := w.tree.scroll.Y
	if err := tt.RightClick("beta"); err != nil {
		t.Fatalf("right-click sticky beta: %v", err)
	}
	tt.Frame()
	if !w.menu.ctx {
		t.Fatal("right-clicking sticky beta did not open context menu")
	}
	if w.tree.scroll.Y != beforeCtxScrollY {
		t.Fatalf("right-clicking sticky beta changed scroll.Y from %v to %v", beforeCtxScrollY, w.tree.scroll.Y)
	}
	w.closePopupMenu()
	tt.Frame()

	// Left-clicking sticky row "beta" (row 6, slot 1) selects it, keeps it open,
	// and scrolls to topRow=5 (scrollY=120) so beta sits cleanly below alpha.
	betaRow := w.tree.rowIndex(paths["beta"])
	if betaRow != 6 {
		t.Fatalf("beta row = %d, want 6", betaRow)
	}
	if err := tt.Click("beta"); err != nil {
		t.Fatalf("click sticky beta: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if got := w.selectedPath(); got != paths["beta"] {
		t.Fatalf("selectedPath after clicking sticky beta = %q, want %q", got, paths["beta"])
	}
	if !w.tree.state.Open.Has(paths["beta"]) {
		t.Fatal("left-clicking sticky beta row body unexpectedly collapsed beta")
	}
	wantScrollY := float32(stickyScrollTopRow(betaRow, 1)) * theme.TreeRowHeight
	if wantScrollY <= 0 || w.tree.scroll.Y != wantScrollY {
		t.Fatalf("scroll.Y after clicking sticky beta = %v, want %v (> 0)", w.tree.scroll.Y, wantScrollY)
	}
	if got := stickyPaths(w.currentTreeSticky(viewportH)); !slices.Equal(got, []string{paths["alpha"]}) {
		t.Fatalf("after clicking sticky beta, sticky = %v, want [alpha] only", got)
	}

	// Scroll deep again, then click sticky beta's chevron to collapse it.
	tt.Scroll(160, 160, 0, 240)
	tt.Frame()
	tt.Frame()
	stickyNow := w.currentTreeSticky(viewportH)
	if !slices.Equal(stickyPaths(stickyNow), []string{paths["alpha"], paths["beta"], paths["gamma"]}) {
		t.Fatalf("before chevron collapse, sticky = %v (scrollY=%v maxY=%v rows=%d), want [alpha beta gamma]",
			stickyPaths(stickyNow), w.tree.scroll.Y, w.tree.scroll.MaxY, w.tree.state.Rows())
	}
	betaRect, ok := tt.Find("beta")
	if !ok {
		t.Fatal("could not locate sticky beta row")
	}
	// Chevron sits at row.X + TreeInset + depth*TreeIndent + TreeChevron/2.
	chevronX := betaRect.X + theme.TreeInset + theme.TreeIndent + theme.TreeChevron/2
	chevronY := betaRect.Y + betaRect.H/2
	tt.ClickAt(chevronX, chevronY)
	tt.Frame()
	tt.Frame()
	if w.tree.state.Open.Has(paths["beta"]) {
		t.Fatal("clicking sticky beta chevron did not collapse beta")
	}
	if !w.tree.state.Open.Has(paths["gamma"]) {
		t.Fatal("plain chevron click should not collapse nested gamma")
	}
	if got := w.selectedPath(); got != paths["beta"] {
		t.Fatalf("selectedPath after collapsing sticky beta = %q, want %q", got, paths["beta"])
	}

	// Re-expand beta, scroll deep, and Alt-click sticky beta's chevron to collapse recursively.
	w.tree.state.Open.Add(paths["beta"])
	tt.Frame()
	tt.Scroll(160, 160, 0, 240)
	tt.Frame()
	tt.Frame()
	betaRect, ok = tt.Find("beta")
	if !ok {
		t.Fatal("could not locate sticky beta row for Alt-click")
	}
	tt.ClickAtWith(ui.Alt, betaRect.X+theme.TreeInset+theme.TreeIndent+theme.TreeChevron/2, betaRect.Y+betaRect.H/2)
	tt.Frame()
	tt.Frame()
	if w.tree.state.Open.Has(paths["beta"]) || w.tree.state.Open.Has(paths["gamma"]) {
		t.Fatalf("Alt-clicking sticky beta chevron should recursively collapse beta and gamma; open=%v",
			slices.Collect(w.tree.state.Open.All()))
	}

	// Re-expand beta and gamma, then verify keyboard Up and Left navigation keep
	// the selected row unobstructed below the sticky overlay.
	w.tree.state.Open.Add(paths["beta"])
	w.tree.state.Open.Add(paths["gamma"])
	tt.Frame()
	w.scrollTreeToTopRow(15, viewportH, true)
	tt.Frame()
	tt.Frame()
	// At topRow=15 (scrollY=360), sticky shows [alpha, beta, gamma] (72px = 3 rows),
	// so rows 15, 16, 17 are under sticky and row 18 is the first unobstructed row.
	firstUnobstructed := 18
	firstUnobstructedPath := w.tree.state.Item(firstUnobstructed)
	w.tree.selectOnly(firstUnobstructedPath)
	w.tree.lastSelectedPath = firstUnobstructedPath
	w.tree.focusOutline = true
	tt.Frame()
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	tt.Frame()
	if w.tree.selected != firstUnobstructed-1 {
		t.Fatalf("after KeyUp selected = %d, want %d", w.tree.selected, firstUnobstructed-1)
	}
	selRowTop := float32(w.tree.selected) * theme.TreeRowHeight
	afterSticky := w.currentTreeSticky(viewportH)
	if selRowTop < w.tree.scroll.Y+afterSticky.TotalHeight {
		t.Fatalf("KeyUp left selected row %d (top=%v) obscured under sticky (scrollY=%v + stickyH=%v)",
			w.tree.selected, selRowTop, w.tree.scroll.Y, afterSticky.TotalHeight)
	}

	// Pressing Left from a file inside gamma jumps selection to parent gamma (row 7)
	// and reveals gamma right below sticky [alpha, beta].
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	tt.Frame()
	if got := w.selectedPath(); got != paths["gamma"] {
		t.Fatalf("after KeyLeft selectedPath = %q, want %q", got, paths["gamma"])
	}
	gammaRow := w.tree.rowIndex(paths["gamma"])
	gammaTop := float32(gammaRow) * theme.TreeRowHeight
	afterLeftSticky := w.currentTreeSticky(viewportH)
	if gammaTop < w.tree.scroll.Y+afterLeftSticky.TotalHeight {
		t.Fatalf("KeyLeft left gamma row %d (top=%v) obscured under sticky (scrollY=%v + stickyH=%v)",
			gammaRow, gammaTop, w.tree.scroll.Y, afterLeftSticky.TotalHeight)
	}

	// revealPath on a row above the sticky header brings it into view below sticky.
	w.scrollTreeToTopRow(20, viewportH, true)
	tt.Frame()
	tt.Frame()
	targetPath := filepath.Join(paths["gamma"], "f02.txt")
	targetIdx := w.tree.rowIndex(targetPath)
	if targetIdx < 0 {
		t.Fatal("f02.txt row not found")
	}
	w.revealPath(targetPath)
	tt.Frame()
	tt.Frame()
	revealTop := float32(targetIdx) * theme.TreeRowHeight
	afterRevealSticky := w.currentTreeSticky(viewportH)
	if revealTop < w.tree.scroll.Y+afterRevealSticky.TotalHeight {
		t.Fatalf("revealPath left row %d (top=%v) obscured under sticky (scrollY=%v + stickyH=%v)",
			targetIdx, revealTop, w.tree.scroll.Y, afterRevealSticky.TotalHeight)
	}

	// collapseAll and forgetAll cleanly clear sticky state.
	w.collapseAll()
	tt.Frame()
	if got := w.currentTreeSticky(viewportH); len(got.Entries) != 0 {
		t.Fatalf("after collapseAll, sticky = %+v, want empty", got)
	}
	w.tree.forgetAll()
	tt.Frame()
	if w.tree.scroll.Y != 0 {
		t.Fatalf("after forgetAll, scroll.Y = %v, want 0", w.tree.scroll.Y)
	}
}
