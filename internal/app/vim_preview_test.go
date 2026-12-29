package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/vim"
	"github.com/Licoy/huncrow/locales"
)

func TestVimIncrementalSearchCancel(t *testing.T) {
	prefix := "start old\n" + strings.Repeat("bar\n", 100)
	tab := makeEditorTab(1, "search", prefix+"中 Foo\n")
	w, q := vimTestWorkbench(tab)
	tt, body, prompt := vimCommandBarTester(w)
	tt.ClickAt(80, 10)
	tab.st.Select(0, 0)
	tt.Type("/")
	tt.Type("old")
	tt.Key(0, ui.KeyEnter)
	q.runOne(t)
	tt.Frame()
	tt.Type(":")
	tt.Type("set incsearch ignorecase smartcase")
	tt.Key(0, ui.KeyEnter)
	v := tab.vim
	before := v.status()
	tab.st.SetScrollY(tab.st.LineTop(8))
	original, scroll := tab.st.Selection(), tab.st.ScrollY()
	tt.Type("?")
	tab.st.SetScrollY(tab.st.LineTop(20))
	tt.Type("f")
	q.runOne(t)
	tt.Frame()
	if !*prompt || v.preview == nil || v.preview.hit == nil || v.preview.hit.Start != len(prefix+"中 ") ||
		v.previewHint() != locales.StatusCursor(102, 3) || tab.st.ScrollY() <= scroll || len(tab.st.TextBackgrounds) != 1 {
		t.Fatalf("backward preview = %+v, %q, scroll %g", v.preview, v.previewHint(), tab.st.ScrollY())
	}
	tt.Type("z")
	q.runOne(t)
	tt.Frame()
	if !*prompt || v.previewHint() != locales.VimMsgNotFound() || tab.st.ScrollY() != scroll || len(tab.st.TextBackgrounds) != 0 {
		t.Fatalf("no match closed prompt or retained a hit: %+v", v.preview)
	}
	tt.Key(0, ui.KeyBackspace)
	q.runOne(t)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	got := v.status()
	if !*body || *prompt || tab.st.Selection() != original || tab.st.ScrollY() != scroll || v.preview != nil ||
		got.LastQuery != "old" || got.LastDirection != vim.Forward || got.SearchOutcome != before.SearchOutcome ||
		got.Match == nil || *got.Match != *before.Match || len(tab.st.TextBackgrounds) != 0 {
		t.Fatalf("cancel changed cursor, viewport or history: %+v, %+v, scroll %g vs %g", got, tab.st.Selection(), tab.st.ScrollY(), scroll)
	}
}

func TestVimIncrementalSearchSubmit(t *testing.T) {
	tab := makeEditorTab(1, "search", "x foo Foo FOO")
	w, q := vimTestWorkbench(tab)
	tt, body, _ := vimCommandBarTester(w)
	tt.ClickAt(80, 10)
	tab.st.Select(0, 0)
	if err := vimEx(w, tab, "set incsearch ignorecase smartcase hlsearch"); err != nil {
		t.Fatal(err)
	}
	tt.Type("/")
	tt.Type("f")
	q.runOne(t)
	tt.Frame()
	tt.Type("oo")
	q.runOne(t)
	tt.Frame()
	v := tab.vim
	if v.preview == nil || v.preview.hit == nil || v.preview.hit.Start != 2 || tab.st.Cursor() != 0 {
		t.Fatalf("draft did not search from the original selection: %+v", v.preview)
	}
	tt.Key(0, ui.KeyEnter)
	q.runOne(t)
	tt.Frame()
	q.runOne(t)
	tt.Frame()
	st := v.status()
	if !*body || v.preview != nil || tab.st.Cursor() != 2 || st.LastQuery != "foo" ||
		st.LastDirection != vim.Forward || st.SearchOutcome.Seq != 1 {
		t.Fatalf("submit skipped preview hit or polluted history: %+v", st)
	}
	checkVimHighlights(t, v, 2)
	tt.Type("?")
	tt.Type("F")
	q.runOne(t)
	tt.Frame()
	tt.Key(0, ui.KeyBackspace)
	if v.preview != nil || tab.st.Cursor() != 2 || v.status().LastQuery != "foo" {
		t.Fatalf("clearing draft lost original search: %+v", v.status())
	}
	checkVimHighlights(t, v, 2)
}

func TestVimIncrementalSearchStaleWork(t *testing.T) {
	for _, action := range []string{"draft", "cancel", "submit", "edit", "selection", "focus", "close"} {
		t.Run(action, func(t *testing.T) {
			tab := makeEditorTab(1, "search", "x foo bar foo")
			w, q := vimTestWorkbench(tab)
			v := w.vimViewFor(tab)
			if err := vimEx(w, tab, "set incsearch"); err != nil {
				t.Fatal(err)
			}
			vimKeys(t, w, tab, "/")
			id := v.status().PromptID
			w.setVimPromptText(id, "foo")
			switch action {
			case "draft":
				w.setVimPromptText(id, "bar")
				q.runOne(t)
			case "cancel":
				w.cancelVimPrompt(id)
			case "submit":
				w.submitVimPrompt(id)
				q.runOne(t)
			case "edit":
				tab.st.Buffer.Set("foo x")
			case "selection":
				tab.st.Select(1, 1)
				w.submitVimPrompt(id)
			case "focus":
				w.leaveVimFocus(v)
			case "close":
				tab.resetVim()
			}
			q.runOne(t)
			w.configureVimInput(tab)
			switch action {
			case "draft":
				if v.preview == nil || v.preview.hit == nil || v.preview.hit.Start != 6 {
					t.Fatalf("stale preview superseded new draft: %+v", v.preview)
				}
			case "submit":
				if v.preview != nil || tab.st.Cursor() != 2 || v.status().SearchOutcome.Seq != 1 {
					t.Fatalf("late preview after submit: %+v", v.status())
				}
			default:
				if v.preview != nil || len(tab.st.TextBackgrounds) != 0 || v.status().LastQuery != "" {
					t.Fatalf("late preview = %+v, %+v", v.preview, v.status())
				}
			}
		})
	}
}
