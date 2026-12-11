package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/locales"
)

func TestFormatProblemLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    problemEntry
		want string
	}{
		{
			name: "source and code",
			e:    problemEntry{severity: editor.SeverityError, message: "declared and not used: x", source: "compiler", code: "UnusedVar", line: 5, col1: 2},
			want: "cmd/main.go:6:2: error: declared and not used: x (compiler [UnusedVar])",
		},
		{
			name: "no source",
			e:    problemEntry{severity: editor.SeverityWarning, message: "shadowed", line: 0, col1: 0},
			want: "cmd/main.go:1:1: warning: shadowed",
		},
		{
			name: "multi-line message joins into one line",
			e:    problemEntry{severity: editor.SeverityHint, message: "first\n\n  second  \r\nthird", source: "lint", line: 9, col1: 4},
			want: "cmd/main.go:10:4: hint: first second third (lint)",
		},
		{
			name: "info with code only",
			e:    problemEntry{severity: editor.SeverityInfo, message: "note", code: "E1", line: 2, col1: 7},
			want: "cmd/main.go:3:7: info: note (E1)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatProblemLine("cmd/main.go", tc.e); got != tc.want {
				t.Fatalf("formatProblemLine = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestFormatProblemLines(t *testing.T) {
	entries := []problemEntry{
		{severity: editor.SeverityError, message: "a", source: "s", line: 0, col1: 1},
		{severity: editor.SeverityWarning, message: "b", line: 1, col1: 3},
	}
	want := "x.go:1:1: error: a (s)\nx.go:2:3: warning: b"
	if got := formatProblemLines("x.go", entries); got != want {
		t.Fatalf("formatProblemLines = %q; want %q", got, want)
	}
	if got := formatProblemLines("x.go", nil); got != "" {
		t.Fatalf("formatProblemLines(nil) = %q; want empty", got)
	}
}

// TestHoverCardTextCopies checks that text selected in the editor's hover card
// keeps the keyboard, so Mod+C copies it: the card is an overlay outside
// rootHandle, and the window's focus guard used to take the focus back.
func TestHoverCardTextCopies(t *testing.T) {
	const msg = "declared and not used: foo"
	w, tab := makeColumnTestWorkbench("first line\nsecond line\nfoo := bar()\n", "line")
	w.attachEditorLSP(tab)
	tt := ui.NewTester(w.View, 900, 600)
	tt.Frame()
	tab.st.SetDiagnostics(tab.st.Buffer.Version(), []editor.Diagnostic{{Start: 23, End: 26, Severity: editor.SeverityError, Message: msg, Source: "compiler"}})
	tab.st.SetSelections(editor.Selection{Anchor: 24, Head: 24})
	tab.st.Run(editor.ShowHover)
	tt.Frame()
	r, ok := tt.Find(msg)
	if !ok {
		t.Fatalf("no hover card: %q", tt.Texts())
	}

	tt.Move(r.X+1, r.Y+r.H/2)
	tt.Press(r.X+1, r.Y+r.H/2)
	tt.Move(r.X+r.W-1, r.Y+r.H/2)
	tt.Release(r.X+r.W-1, r.Y+r.H/2)
	tt.Frame()
	if !tt.Focused(msg) {
		t.Fatal("the hover card's text lost the keyboard after it was selected")
	}
	tt.Key(ui.Cmd, ui.KeyC)
	if got := tt.Clipboard(); got != msg {
		t.Fatalf("copied %q from the hover card; want %q", got, msg)
	}
	if _, ok := tt.Find(msg); !ok {
		t.Fatal("the hover card closed while its text was selected")
	}

	tt.SetClipboard("")
	if err := tt.Click(locales.ProblemsCopyMessage()); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != msg {
		t.Fatalf("copy button wrote %q; want %q", got, msg)
	}

	// Escape closes the card and gives the keyboard back to the editor.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := tt.Find(msg); ok || !tab.st.Focused() {
		t.Fatalf("after Escape: card shown %v, editor focused %v", ok, tab.st.Focused())
	}
}
