package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func setupDiffRefreshRepo(t *testing.T, files map[string]string) (*Workbench, *repoState, chan func(), string) {
	t.Helper()
	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, files)
	if out, err := exec.Command(bin.Path, "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	repo, err := bin.Open(root)
	if err != nil {
		t.Fatalf("gitx.Open: %v", err)
	}
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	w.set.EditorDiffOverview = true
	w.wrap = true

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	ctx, cancel := context.WithCancel(context.Background())
	rs := &repoState{
		repo:    repo,
		gen:     w.git.allocGen(),
		ctx:     ctx,
		cancel:  cancel,
		wsRoot:  root,
		real:    realRoot,
		sub:     ".",
		pending: map[string]bool{},
		byRel:   map[string]gitx.FileStatus{},
	}
	t.Cleanup(cancel)
	w.activateRepoState(rs)
	return w, rs, updates, root
}

func drainDiffUpdatesUntil(t *testing.T, updates <-chan func(), cond func() bool, label string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-updates:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for %s", label)
		}
	}
}

func TestDiffBackgroundRefreshKeepsOverviewScrollAndActionsStable(t *testing.T) {
	var body strings.Builder
	for i := range 140 {
		body.WriteString("line ")
		body.WriteString(strconv.Itoa(i))
		body.WriteString(" ")
		body.WriteString(strings.Repeat("wordwrap_segment_", 6))
		body.WriteByte('\n')
	}
	w, rs, updates, root := setupDiffRefreshRepo(t, map[string]string{
		"untracked.txt": body.String(),
	})
	filePath := filepath.Join(root, "untracked.txt")

	w.openDiffFor(rs, diffWorking, filePath, -1)
	tab := w.activeTab()
	if tab == nil || tab.diff == nil {
		t.Fatal("expected active diff tab")
	}
	d := tab.diff
	if !d.loading || !d.blocking {
		t.Fatalf("initial loadDiff: loading=%v blocking=%v, want true/true", d.loading, d.blocking)
	}
	drainDiffUpdatesUntil(t, updates, func() bool { return !d.loading && d.st != nil }, "initial diff load")
	if d.blocking {
		t.Fatal("expected blocking=false after initial diff load")
	}

	tt := ui.NewTester(w.View, 1000, 520)
	tt.Frame()
	tt.Frame()

	// Scroll to the bottom region of the wrapped untracked file.
	contentH := d.st.LineTop(editor.DiffNew, d.st.New.LineCount())
	targetScroll := max(0, contentH-d.st.ViewportHeight()/2)
	d.st.SetScrollY(targetScroll)
	wantSel := editor.DiffLineRange{Side: editor.DiffNew, Start: 1, End: 3}
	d.st.SetSelectedLines(wantSel, true)
	tt.Frame()
	tt.Frame()

	scrollBefore := d.st.ScrollY()
	contentHBefore := d.st.LineTop(editor.DiffNew, d.st.New.LineCount())
	if scrollBefore <= 0 || contentHBefore <= 0 {
		t.Fatalf("expected positive ScrollY and content height near bottom, got scroll=%v contentH=%v", scrollBefore, contentHBefore)
	}
	oldVerBefore := d.st.Old.Version()
	newVerBefore := d.st.New.Version()
	if _, ok := tt.Access(locales.DiffOverviewLabel()); !ok {
		t.Fatalf("expected overview strip %q before refresh", locales.DiffOverviewLabel())
	}

	// Trigger background Git status diff refresh without draining its completion yet.
	w.refreshDiffsFor(rs)
	if !d.loading || d.blocking {
		t.Fatalf("background refreshDiffsFor: loading=%v blocking=%v, want true/false", d.loading, d.blocking)
	}

	// Render frames while the background diff read is in flight.
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access(locales.DiffOverviewLabel()); !ok {
		t.Fatal("overview strip disappeared during background diff refresh")
	}
	if got := d.st.ScrollY(); got != scrollBefore {
		t.Fatalf("ScrollY jumped during background refresh: got %v, want %v", got, scrollBefore)
	}
	if got := d.st.LineTop(editor.DiffNew, d.st.New.LineCount()); got != contentHBefore {
		t.Fatalf("wrapped content height shifted during background refresh: got %v, want %v", got, contentHBefore)
	}
	if !d.st.HunkActions || !d.st.LineSelection {
		t.Fatalf("expected HunkActions and LineSelection to stay enabled during background refresh, got %v/%v", d.st.HunkActions, d.st.LineSelection)
	}
	if prevBtn, ok := tt.Access(locales.GitPrevChange()); !ok || prevBtn.Disabled {
		t.Fatalf("prev change button during background refresh: ok=%v disabled=%v", ok, prevBtn.Disabled)
	}
	if nextBtn, ok := tt.Access(locales.GitNextChange()); !ok || nextBtn.Disabled {
		t.Fatalf("next change button during background refresh: ok=%v disabled=%v", ok, nextBtn.Disabled)
	}
	if stageSel, ok := tt.Access(locales.GitStageSelectedLines()); !ok || stageSel.Disabled {
		t.Fatalf("selected-lines stage button during background refresh: ok=%v disabled=%v", ok, stageSel.Disabled)
	}

	// Complete the unchanged background reload and verify state remains untouched.
	drainDiffUpdatesUntil(t, updates, func() bool { return !d.loading }, "background diff reload")
	tt.Frame()
	tt.Frame()
	if d.blocking {
		t.Fatal("expected blocking=false after background reload")
	}
	if d.st.Old.Version() != oldVerBefore || d.st.New.Version() != newVerBefore {
		t.Fatalf("unchanged reload mutated buffer versions: old %d->%d new %d->%d",
			oldVerBefore, d.st.Old.Version(), newVerBefore, d.st.New.Version())
	}
	if got := d.st.ScrollY(); got != scrollBefore {
		t.Fatalf("ScrollY shifted after unchanged background reload: got %v, want %v", got, scrollBefore)
	}
	if got := d.st.LineTop(editor.DiffNew, d.st.New.LineCount()); got != contentHBefore {
		t.Fatalf("wrapped content height shifted after unchanged background reload: got %v, want %v", got, contentHBefore)
	}
	if sel, ok := d.st.SelectedLines(); !ok || sel != wantSel {
		t.Fatalf("SelectedLines = (%+v, %v), want (%+v, true)", sel, ok, wantSel)
	}
	if _, ok := tt.Access(locales.DiffOverviewLabel()); !ok {
		t.Fatal("overview strip missing after background reload completed")
	}
}

func TestDiffBlockingLoadAndRepoCloseStateTransitions(t *testing.T) {
	var body strings.Builder
	for i := range 120 {
		body.WriteString("row ")
		body.WriteString(strconv.Itoa(i))
		body.WriteString(" ")
		body.WriteString(strings.Repeat("blocking_wrap_check_", 5))
		body.WriteByte('\n')
	}
	w, rs, updates, root := setupDiffRefreshRepo(t, map[string]string{
		"file.txt": body.String(),
	})
	filePath := filepath.Join(root, "file.txt")

	w.openDiffFor(rs, diffWorking, filePath, -1)
	tab := w.activeTab()
	d := tab.diff
	drainDiffUpdatesUntil(t, updates, func() bool { return !d.loading && d.st != nil }, "initial diff load")

	tt := ui.NewTester(w.View, 1000, 520)
	tt.Frame()
	contentH := d.st.LineTop(editor.DiffNew, d.st.New.LineCount())
	d.st.SetScrollY(max(0, contentH-d.st.ViewportHeight()/2))
	tt.Frame()
	tt.Frame()
	scrollBefore := d.st.ScrollY()
	contentHBefore := d.st.LineTop(editor.DiffNew, d.st.New.LineCount())

	// Explicit blocking reload (e.g. after line stage/revert) sets blocking=true,
	// disables line actions and nav, yet still keeps the overview strip and scroll stable.
	w.loadDiff(tab)
	if !d.loading || !d.blocking {
		t.Fatalf("explicit loadDiff: loading=%v blocking=%v, want true/true", d.loading, d.blocking)
	}
	// A concurrent background refresh must not clear an active blocking load.
	prevGen := d.gen
	w.refreshDiffsFor(rs)
	if d.gen == prevGen || !d.loading || !d.blocking {
		t.Fatalf("background refresh over blocking load: gen=%d->%d loading=%v blocking=%v, want bumped/true/true",
			prevGen, d.gen, d.loading, d.blocking)
	}

	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access(locales.DiffOverviewLabel()); !ok {
		t.Fatal("overview strip disappeared during blocking reload")
	}
	if got := d.st.ScrollY(); got != scrollBefore {
		t.Fatalf("ScrollY jumped during blocking reload: got %v, want %v", got, scrollBefore)
	}
	if got := d.st.LineTop(editor.DiffNew, d.st.New.LineCount()); got != contentHBefore {
		t.Fatalf("wrapped content height shifted during blocking reload: got %v, want %v", got, contentHBefore)
	}
	if d.st.HunkActions || d.st.LineSelection {
		t.Fatalf("expected HunkActions/LineSelection disabled during blocking reload, got %v/%v", d.st.HunkActions, d.st.LineSelection)
	}
	if prevBtn, ok := tt.Access(locales.GitPrevChange()); !ok || !prevBtn.Disabled {
		t.Fatalf("expected prev change button disabled during blocking reload, ok=%v disabled=%v", ok, prevBtn.Disabled)
	}

	// Closing the repository while a reload is in flight clears both loading and blocking.
	w.closeRepoState(rs)
	if d.loading || d.blocking {
		t.Fatalf("after closeRepoState: loading=%v blocking=%v, want false/false", d.loading, d.blocking)
	}
}

func TestDiffOverviewKeepsSlotWhileUnavailable(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	w.set.EditorDiffOverview = true
	w.wrap = true

	var body strings.Builder
	for i := range 140 {
		body.WriteString("line ")
		body.WriteString(strconv.Itoa(i))
		body.WriteString(" ")
		body.WriteString(strings.Repeat("overview_placeholder_wrap_", 5))
		body.WriteByte('\n')
	}
	diffSt := &editor.DiffState{
		Old:             editor.NewBuffer(""),
		New:             editor.NewBuffer(body.String()),
		Layout:          editor.DiffSplit,
		Wrap:            true,
		ExpandUnchanged: true,
		ScrollPastEnd:   true,
	}
	var tr minimapTrack
	overviewSt := diffSt

	tt := ui.NewTester(func(c *ui.Context) {
		p := theme.For(false)
		ui.Row(c.Key("diff-placeholder-row")).Fill().AlignItems(ui.Stretch).Children(func() {
			editor.DiffView(c.Key("diff-placeholder-view"), diffSt).Grow(1).MinHeight(0).MinWidth(0)
			w.diffOverviewStrip(c, p, overviewSt, &tr, "diff-placeholder-overview")
		})
	}, 900, 480)
	tt.Frame()
	tt.Frame()

	if _, ok := tt.Access(locales.DiffOverviewLabel()); !ok {
		t.Fatal("expected interactive overview strip when DiffState is ready")
	}
	contentH := diffSt.LineTop(editor.DiffNew, diffSt.New.LineCount())
	diffSt.SetScrollY(max(0, contentH-diffSt.ViewportHeight()/2))
	tt.Frame()
	tt.Frame()
	scrollBefore := diffSt.ScrollY()
	contentHBefore := diffSt.LineTop(editor.DiffNew, diffSt.New.LineCount())
	if scrollBefore <= 0 || contentHBefore <= 0 {
		t.Fatalf("expected positive ScrollY and wrapped content height, got scroll=%v contentH=%v", scrollBefore, contentHBefore)
	}

	// Enter the unavailable/comparing placeholder branch while hover/drag are active.
	tr.previewOpen = true
	tr.dragging = true
	overviewSt = nil
	tt.Frame()
	tt.Frame()
	if tr.previewOpen || tr.dragging {
		t.Fatalf("expected overview hover/drag reset in placeholder branch, got preview=%v dragging=%v", tr.previewOpen, tr.dragging)
	}
	if _, ok := tt.Access(locales.DiffOverviewLabel()); ok {
		t.Fatal("expected overview placeholder to be non-interactive")
	}
	if got := diffSt.ScrollY(); got != scrollBefore {
		t.Fatalf("ScrollY jumped during placeholder branch: got %v, want %v", got, scrollBefore)
	}
	if got := diffSt.LineTop(editor.DiffNew, diffSt.New.LineCount()); got != contentHBefore {
		t.Fatalf("wrapped content height shifted during placeholder branch: got %v, want %v", got, contentHBefore)
	}

	// Return to the ready DiffState and verify interactive overview restores without layout shift.
	overviewSt = diffSt
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access(locales.DiffOverviewLabel()); !ok {
		t.Fatal("expected interactive overview strip restored after placeholder branch")
	}
	if got := diffSt.ScrollY(); got != scrollBefore {
		t.Fatalf("ScrollY shifted after returning from placeholder branch: got %v, want %v", got, scrollBefore)
	}
	if got := diffSt.LineTop(editor.DiffNew, diffSt.New.LineCount()); got != contentHBefore {
		t.Fatalf("wrapped content height shifted after returning from placeholder branch: got %v, want %v", got, contentHBefore)
	}
}
