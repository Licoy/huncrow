package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// commitInfoTester shows a graph of n commits whose details are read already.
// The graph is built while shown is true.
func commitInfoTester(t *testing.T, n int) (w *Workbench, tt *ui.Tester, shown *bool) {
	t.Helper()
	w = newTestWorkbench(t, "")
	g := &w.git
	g.details = map[string]gitx.CommitDetail{}
	for i := range n {
		hash := fmt.Sprintf("%040d", i)
		cm := gitx.LogCommit{Hash: hash, Short: hash[33:], Subject: fmt.Sprintf("commit %d", i), Author: "Sample", When: time.Now()}
		g.history = append(g.history, cm)
		g.details[hash] = gitx.CommitDetail{Hash: hash, Short: cm.Short, Subject: cm.Subject, Body: fmt.Sprintf("body %d", i),
			Author: "Sample", Email: "sample@example.test", When: cm.When, Files: []gitx.CommitFile{{Path: "a.go", Status: 'M'}, {Path: "b.go", Status: 'A'}}}
	}
	g.historyGraph = gitx.BuildGraph(g.history)
	w.rebuildGraphRows()
	visible := true
	tt = ui.NewTester(func(c *ui.Context) {
		w.services = c.Services()
		p := theme.Of(c)
		ui.Column(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
			if visible {
				w.gitGraphList(c, p)
			}
		})
		g.endCommitInfoPass()
	}, 900, 400)
	return w, tt, &visible
}

func hasText(tt *ui.Tester, text string) bool {
	return slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.Contains(s, text) })
}

func TestGitCommitInfoPopover(t *testing.T) {
	w, tt, _ := commitInfoTester(t, 3)
	g := &w.git
	if err := tt.Click("commit 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if g.expandedHash != g.history[1].Hash || hasText(tt, "body 1") || !hasText(tt, "a.go") {
		t.Fatalf("expanding a commit must list only its files: %q", tt.Texts())
	}
	if err := tt.Click(locales.GitCommitDetails()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if g.expandedHash != g.history[1].Hash {
		t.Fatal("the details button collapsed its commit")
	}
	d := g.details[g.history[1].Hash]
	for _, want := range []string{d.Short, "Sample <sample@example.test>", d.Subject, d.Body, historyDisplayDate(d.When), locales.GitCommitFilesCount(2)} {
		if !hasText(tt, want) {
			t.Errorf("popover misses %q: %q", want, tt.Texts())
		}
	}
	if err := tt.Click(locales.GitCopyHash()); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != d.Hash {
		t.Fatalf("copied %q, want %q", got, d.Hash)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if g.commitInfo.open || hasText(tt, "body 1") {
		t.Fatal("Escape left the popover open")
	}

	w.toggleCommitInfo(g.history[1].Hash)
	tt.Frame()
	if err := tt.Click("commit 2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if g.commitInfo.open {
		t.Fatal("a press outside left the popover open")
	}
}

func TestGitCommitInfoKeyboard(t *testing.T) {
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeySpace} {
		w, tt, _ := commitInfoTester(t, 3)
		g := &w.git
		tt.Key(0, ui.KeyTab)
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyTab)
		tt.Key(0, key)
		tt.Frame()
		if !g.commitInfo.open || g.commitInfo.hash != g.history[*g.historyList.Selected].Hash || g.expandedHash != "" {
			t.Fatalf("key %v: info=%+v selected=%d expanded=%q", key, g.commitInfo, *g.historyList.Selected, g.expandedHash)
		}
		// The popover follows its button in the focus order.
		tt.Key(0, ui.KeyTab)
		tt.Key(0, ui.KeyEnter)
		if tt.Clipboard() != g.commitInfo.hash {
			t.Fatal("Tab did not reach the copy button")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if g.commitInfo.open || !tt.Focused(locales.GitCommitDetails()) {
			t.Fatalf("key %v: Escape must close the popover and give the focus back", key)
		}
	}
}

func TestGitGraphSelectionFollowsItsCommit(t *testing.T) {
	w, tt, _ := commitInfoTester(t, 4)
	g := &w.git
	for _, i := range []int{0, 2} {
		if err := tt.Click(g.history[i].Subject); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if row := g.graphRows[*g.historyList.Selected]; row.kind != graphRowCommit || row.commitIdx != i {
			t.Fatalf("clicked commit %d, selected %+v", i, row)
		}
	}
	g.history = slices.Delete(g.history, 0, 1)
	g.historyGraph = gitx.BuildGraph(g.history)
	w.rebuildGraphRows()
	tt.Frame()
	if row := g.graphRows[*g.historyList.Selected]; row.hash != g.history[1].Hash {
		t.Fatalf("selection moved to %+v", row)
	}
	g.history, g.historyGraph = nil, nil
	w.rebuildGraphRows()
	tt.Frame()
	if got := *g.historyList.Selected; got != -1 {
		t.Fatalf("selected row %d of an empty graph", got)
	}
}

func TestGitCommitInfoStates(t *testing.T) {
	w, tt, _ := commitInfoTester(t, 2)
	g := &w.git
	hash := g.history[0].Hash
	delete(g.details, hash)
	w.toggleCommitInfo(hash)
	tt.Frame()
	if !hasText(tt, locales.GitCommitLoading()) {
		t.Fatalf("no loading state: %q", tt.Texts())
	}
	g.commitInfo.err = "bad object"
	tt.Frame()
	if hasText(tt, locales.GitCommitLoading()) || !hasText(tt, "bad object") {
		t.Fatalf("no error state: %q", tt.Texts())
	}
	w.toggleCommitInfo(hash)
	if g.commitInfo.open {
		t.Fatal("the button did not close its popover")
	}
	w.toggleCommitInfo(hash)
	if g.commitInfo.err != "" {
		t.Fatal("opening again must retry, not show the old error")
	}
}

func TestGitCommitInfoReadsDetails(t *testing.T) {
	w, updates := mixedChangeWorkbench(t)
	g := &w.git
	w.loadGitHistory(true)
	waitUpdateUntil(t, updates, func() bool { return g.historyLoaded }, "history")
	hash := g.history[0].Hash
	w.toggleCommitInfo(hash)
	waitUpdateUntil(t, updates, func() bool { return g.details[hash].Subject == "initial" }, "commit details")
	if g.expandedHash != "" || !g.commitInfo.open {
		t.Fatalf("expanded=%q info=%+v", g.expandedHash, g.commitInfo)
	}

	// The failure of a commit left behind must not reach the current one.
	missing := strings.Repeat("0", 40)
	w.toggleCommitInfo(missing)
	waitUpdateUntil(t, updates, func() bool { return g.commitInfo.err != "" }, "failure")
	w.toggleCommitInfo(missing)
	w.toggleCommitInfo(missing)
	w.toggleCommitInfo(hash)
	(<-updates)()
	if g.commitInfo.hash != hash || g.commitInfo.err != "" {
		t.Fatalf("stale failure reached %+v", g.commitInfo)
	}
}

func TestGitCommitInfoFollowsItsCommit(t *testing.T) {
	open := func(t *testing.T, w *Workbench, tt *ui.Tester, i int) {
		t.Helper()
		w.toggleCommitInfo(w.git.history[i].Hash)
		tt.Frame()
		tt.Frame()
		if !w.git.commitInfo.open || !hasText(tt, w.git.details[w.git.history[i].Hash].Body) {
			t.Fatalf("popover of commit %d is not shown", i)
		}
	}
	t.Run("scrolled away", func(t *testing.T) {
		w, tt, _ := commitInfoTester(t, 100)
		open(t, w, tt, 1)
		w.git.historyList.ScrollTo(60, ui.Start)
		tt.Frame()
		tt.Frame()
		if w.git.commitInfo.open {
			t.Fatal("popover outlived its scrolled out commit")
		}
	})
	t.Run("just outside the view", func(t *testing.T) {
		w, tt, _ := commitInfoTester(t, 100)
		open(t, w, tt, 1)
		w.git.historyList.ScrollTo(2, ui.Start)
		tt.Frame()
		tt.Frame()
		if w.git.commitInfo.open {
			t.Fatal("popover hangs over a commit above the view")
		}
	})
	t.Run("refresh inserts a commit above", func(t *testing.T) {
		w, tt, _ := commitInfoTester(t, 3)
		g := &w.git
		open(t, w, tt, 1)
		hash := g.commitInfo.hash
		g.history = append([]gitx.LogCommit{{Hash: strings.Repeat("f", 40), Subject: "newer"}}, g.history...)
		g.historyGraph = gitx.BuildGraph(g.history)
		w.rebuildGraphRows()
		tt.Frame()
		tt.Frame()
		if !g.commitInfo.open || g.commitInfo.hash != hash || g.commitInfo.row != 2 || !hasText(tt, "body 1") {
			t.Fatalf("popover lost its commit: %+v", g.commitInfo)
		}
	})
	t.Run("commit gone", func(t *testing.T) {
		w, tt, _ := commitInfoTester(t, 3)
		g := &w.git
		open(t, w, tt, 1)
		g.history = slices.Delete(g.history, 1, 2)
		g.historyGraph = gitx.BuildGraph(g.history)
		w.rebuildGraphRows()
		tt.Frame()
		if g.commitInfo.open || hasText(tt, "body 1") {
			t.Fatal("popover outlived its commit")
		}
	})
	t.Run("graph hidden", func(t *testing.T) {
		w, tt, shown := commitInfoTester(t, 3)
		open(t, w, tt, 1)
		*shown = false
		tt.Frame()
		*shown = true
		tt.Frame()
		if w.git.commitInfo.open {
			t.Fatal("popover came back with the graph")
		}
	})
	t.Run("repository closed", func(t *testing.T) {
		w, tt, _ := commitInfoTester(t, 3)
		open(t, w, tt, 1)
		w.clearActiveRepoViewState()
		if w.git.commitInfo.open {
			t.Fatal("popover outlived its repository")
		}
	})
}
