package app

import (
	"testing"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/locales"
)

func TestGitDiffFormatChange(t *testing.T) {
	lf, crlf := []byte("a\nb\n"), []byte("a\r\nb\r\n")
	for _, tc := range []struct {
		name          string
		mode          diffMode
		from          gitx.FileVersions
		linked        bool
		eol, encoding bool
	}{
		{name: "lf to crlf", mode: diffWorking, from: gitx.FileVersions{Index: lf, Worktree: crlf, InIndex: true, InWorktree: true}, eol: true},
		{name: "staged crlf to lf", mode: diffStaged, from: gitx.FileVersions{Head: crlf, Index: lf, InHead: true, InIndex: true}, eol: true},
		{name: "bom added", mode: diffWorking, from: gitx.FileVersions{Index: lf, Worktree: []byte("\xef\xbb\xbfa\nb\n"), InIndex: true, InWorktree: true}, encoding: true},
		{name: "mixed separators moved", mode: diffWorking, from: gitx.FileVersions{Index: []byte("a\r\nb\n"), Worktree: []byte("a\nb\r\n"), InIndex: true, InWorktree: true}, eol: true},
		{name: "same bytes", mode: diffWorking, from: gitx.FileVersions{Index: lf, Worktree: lf, InIndex: true, InWorktree: true}},
		{name: "text changed", mode: diffWorking, from: gitx.FileVersions{Index: lf, Worktree: []byte("a\r\nc\r\n"), InIndex: true, InWorktree: true}},
		{name: "linked editor", mode: diffWorking, from: gitx.FileVersions{Index: lf, Worktree: crlf, InIndex: true, InWorktree: true}, linked: true},
		{name: "new empty file with bom", mode: diffWorking, from: gitx.FileVersions{Worktree: []byte("\xef\xbb\xbf"), InWorktree: true}},
		{name: "lossy", mode: diffWorking, from: gitx.FileVersions{Index: []byte("a\xff\n"), Worktree: []byte("a\xff\r\n"), InIndex: true, InWorktree: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := decodeGitDiff(tc.mode, "file.txt", tc.from, document.UTF8, tc.linked).formatChange()
			if got.EOL != tc.eol || got.Encoding != tc.encoding {
				t.Fatalf("format change %+v, want EOL %t, encoding %t", got, tc.eol, tc.encoding)
			}
		})
	}
}

func TestDiffFormatMessage(t *testing.T) {
	lf := document.TextFormat{Encoding: document.UTF8, Breaks: document.BreaksLF}
	crlf := document.TextFormat{Encoding: document.UTF8, Breaks: document.BreaksCRLF}
	bom := document.TextFormat{Encoding: document.UTF8BOM, Breaks: document.BreaksLF}
	mixed := document.TextFormat{Encoding: document.UTF8BOM, Breaks: document.BreaksMixed}
	for _, tc := range []struct {
		change document.FormatChange
		want   string
	}{
		{document.CompareFormats(lf, crlf, true), locales.DiffFormatOnlyEOL(locales.StatusEOLLF(), locales.StatusEOLCRLF())},
		{document.CompareFormats(lf, bom, true), locales.DiffFormatOnlyEncoding(encodingName(document.UTF8), encodingName(document.UTF8BOM))},
		{document.CompareFormats(crlf, mixed, true), locales.DiffFormatOnlyBoth(
			locales.DiffFormatPair(encodingName(document.UTF8), locales.StatusEOLCRLF()),
			locales.DiffFormatPair(encodingName(document.UTF8BOM), locales.DiffBreaksMixed()))},
	} {
		if got := diffFormatMessage(tc.change); got != tc.want {
			t.Errorf("diffFormatMessage(%+v) = %q, want %q", tc.change, got, tc.want)
		}
	}
}

func TestRestorableFormat(t *testing.T) {
	for _, tc := range []struct {
		old     document.TextFormat
		current document.EOL
		enc     document.Encoding
		eol     document.EOL
		ok      bool
	}{
		{document.TextFormat{Encoding: document.UTF8, Breaks: document.BreaksLF}, document.CRLF, document.UTF8, document.LF, true},
		{document.TextFormat{Encoding: document.GBK, Breaks: document.BreaksCRLF}, document.LF, document.GBK, document.CRLF, true},
		{document.TextFormat{Encoding: document.UTF8BOM, Breaks: document.BreaksNone}, document.CRLF, document.UTF8BOM, document.CRLF, true},
		{document.TextFormat{Encoding: document.UTF8, Breaks: document.BreaksMixed}, document.LF, "", "", false},
	} {
		enc, eol, ok := restorableFormat(tc.old, tc.current)
		if enc != tc.enc || eol != tc.eol || ok != tc.ok {
			t.Errorf("restorableFormat(%+v, %q) = %q, %q, %t", tc.old, tc.current, enc, eol, ok)
		}
	}
}

func TestEditorFormat(t *testing.T) {
	tab := &docTab{enc: "", eol: document.CRLF}
	if got := editorFormat(tab, document.BreaksLF); got != (document.TextFormat{Encoding: document.UTF8, Breaks: document.BreaksCRLF}) {
		t.Errorf("editor format = %+v", got)
	}
	if got := editorFormat(tab, document.BreaksNone); got.Breaks != document.BreaksNone {
		t.Errorf("text without separators has %d", got.Breaks)
	}
}

func TestHistoryDiffFormatChange(t *testing.T) {
	repo, _, write, git := gitEditorFeatureFixture(t)
	git("config", "core.autocrlf", "false")
	write("a.ts", "alpha\nbeta\n")
	git("add", "--", "a.ts")
	git("commit", "-qm", "base")
	write("a.ts", "alpha\r\nbeta\r\n")
	git("add", "--", "a.ts")
	git("commit", "-qm", "crlf")
	head, err := resolveComparisonRevision(t.Context(), repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	old, next, format, binary, err := readHistoryDiff(t.Context(), repo, head, "a.ts", document.UTF8)
	if err != nil || binary || old != next || !format.EOL || format.Encoding ||
		format.Old.Breaks != document.BreaksLF || format.New.Breaks != document.BreaksCRLF {
		t.Fatalf("history diff %q -> %q, format %+v, binary %t, %v", old, next, format, binary, err)
	}
}
