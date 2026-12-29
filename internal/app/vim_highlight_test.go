package app

import (
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/vim"
)

func setupVimHighlights(t *testing.T, v *vimView, q *uiQueue) {
	t.Helper()
	w, tab := v.w, v.tab
	if err := vimEx(w, tab, "set ignorecase smartcase hlsearch"); err != nil {
		t.Fatal(err)
	}
	vimKeys(t, w, tab, "/")
	id := v.status().PromptID
	w.setVimPromptText(id, "foo")
	w.submitVimPrompt(id)
	q.runOne(t)
	w.configureVimInput(tab)
	q.runOne(t)
	w.configureVimInput(tab)
}

func checkVimHighlights(t *testing.T, v *vimView, want int) {
	t.Helper()
	v.w.configureVimInput(v.tab)
	ranges := v.state.TextBackgrounds
	if len(v.backgrounds) != 3 || len(ranges) != 4 || ranges[3].Start != want || ranges[3].End != want+3 {
		t.Fatalf("highlighted hits = %+v, active start should be %d", ranges, want)
	}
}

func TestVimHighlightLifecycle(t *testing.T) {
	tab := makeEditorTab(1, "search", "x foo Foo FOO")
	w, q := vimTestWorkbench(tab)
	v := w.vimViewFor(tab)
	setupVimHighlights(t, v, q)
	checkVimHighlights(t, v, 2)
	ex := func(text string) {
		t.Helper()
		if err := vimEx(w, tab, text); err != nil {
			t.Fatal(err)
		}
		w.configureVimInput(tab)
	}
	gen := v.highlightGen
	for _, key := range []string{"n", "N"} {
		vimKeys(t, w, tab, key)
		w.configureVimInput(tab)
		q.runOne(t)
		if key == "n" {
			checkVimHighlights(t, v, 6)
		} else {
			checkVimHighlights(t, v, 2)
		}
		if gen != v.highlightGen {
			t.Fatal("navigation rescanned unchanged text")
		}
	}
	for _, cmd := range []string{"noh", "nohlsearch"} {
		ex(cmd)
		ex("set hlsearch?")
		st := v.status()
		if len(tab.st.TextBackgrounds) != 0 || st.LastQuery != "foo" || vimMessageText(st.Message) != "hlsearch" {
			t.Fatalf(":%s lost history or changed option: %+v", cmd, st)
		}
		vimKeys(t, w, tab, "n")
		q.runOne(t)
		w.configureVimInput(tab)
		q.runOne(t)
		checkVimHighlights(t, v, tab.st.Cursor())
	}
	ex("set nohlsearch")
	vimKeys(t, w, tab, "n")
	q.runOne(t)
	w.configureVimInput(tab)
	if len(tab.st.TextBackgrounds) != 0 || v.session.HighlightQuery() != (vim.HighlightQuery{}) {
		t.Fatal("n restored a disabled option")
	}
}

func TestVimHighlightStaleResults(t *testing.T) {
	tab := makeEditorTab(1, "search", "x foo Foo")
	w, q := vimTestWorkbench(tab)
	v := w.vimViewFor(tab)
	if err := vimEx(w, tab, "set ignorecase hlsearch"); err != nil {
		t.Fatal(err)
	}
	vimKeys(t, w, tab, "/")
	id := v.status().PromptID
	w.setVimPromptText(id, "foo")
	w.submitVimPrompt(id)
	q.runOne(t)
	w.configureVimInput(tab)
	tab.st.Buffer.Set("foo x")
	q.runOne(t)
	if len(v.backgrounds) != 0 {
		t.Fatal("scan published old offsets after the edit")
	}
	w.configureVimInput(tab)
	q.runOne(t)
	w.configureVimInput(tab)
	if ranges := tab.st.TextBackgrounds; len(ranges) != 1 || ranges[0].Start != 0 || ranges[0].End != 3 {
		t.Fatalf("edited snapshot retained old active match: %+v", ranges)
	}
	tab.st.Buffer.Set("foo foo")
	w.configureVimInput(tab)
	tab.resetVim()
	q.runOne(t)
	if len(tab.st.TextBackgrounds) != 0 || len(v.backgrounds) != 0 {
		t.Fatal("closed session accepted a delayed scan")
	}
}

func TestVimHighlightScrollAndCaseChange(t *testing.T) {
	const line = "x FOO foo\n"
	tab := makeEditorTab(1, "search", strings.Repeat(line, 1000))
	w, q := vimTestWorkbench(tab)
	tt, _, _ := vimCommandBarTester(w)
	tt.ClickAt(80, 10)
	tab.st.Select(0, 0)
	v := w.vimViewFor(tab)
	setupVimHighlights(t, v, q)
	if len(v.backgrounds) == 0 || len(v.backgrounds) >= 2000 || tab.st.Cursor() != 2 {
		t.Fatalf("first scan kept %d hits at %d", len(v.backgrounds), tab.st.Cursor())
	}
	if err := vimEx(w, tab, "set noignorecase"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	q.runOne(t)
	tt.Frame()
	for _, hit := range tab.st.TextBackgrounds {
		if hit.Start%len(line) != 6 {
			t.Fatalf("stale case-insensitive hit after changing options: %+v", hit)
		}
	}
	const target = 800
	tab.st.SetScrollY(tab.st.LineTop(target))
	tt.Frame()
	q.runOne(t)
	tt.Frame()
	for _, hit := range tab.st.TextBackgrounds {
		if hit.Start == len(line)*target+6 {
			return
		}
	}
	t.Fatalf("missing match on line %d after scrolling, lines %+v", target, v.highlights.lines)
}
