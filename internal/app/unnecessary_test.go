package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
)

func TestNormalizeUnnecessaryRanges(t *testing.T) {
	got := normalizeUnnecessaryRanges([]editor.Range{
		{Start: 20, End: 25},
		{Start: -5, End: 4},
		{Start: 10, End: 10}, // empty
		{Start: 8, End: 6},   // inverted
		{Start: 4, End: 9},   // adjacent to [0,4)
		{Start: 22, End: 40}, // overlapping and beyond bufLen
	}, 30)
	want := []editor.Range{
		{Start: 0, End: 9},
		{Start: 20, End: 30},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("normalizeUnnecessaryRanges = %+v, want %+v", got, want)
	}
	if got := normalizeUnnecessaryRanges([]editor.Range{{Start: 0, End: 5}}, 0); got != nil {
		t.Fatalf("empty buffer ranges = %+v, want nil", got)
	}
}

func TestMapUnnecessaryRanges(t *testing.T) {
	// "let money = 3" -> "money" is [4, 9)
	base := []editor.Range{{Start: 4, End: 9}}

	t.Run("insert before shifts range", func(t *testing.T) {
		got := mapUnnecessaryRanges(base, []editor.Change{{OldStart: 0, OldEnd: 0, NewStart: 0, NewEnd: 5}}, 18)
		want := []editor.Range{{Start: 9, End: 14}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("insert at start boundary does not swallow prefix", func(t *testing.T) {
		got := mapUnnecessaryRanges(base, []editor.Change{{OldStart: 4, OldEnd: 4, NewStart: 4, NewEnd: 6}}, 15)
		want := []editor.Range{{Start: 6, End: 11}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("insert at end boundary does not swallow suffix", func(t *testing.T) {
		got := mapUnnecessaryRanges(base, []editor.Change{{OldStart: 9, OldEnd: 9, NewStart: 9, NewEnd: 11}}, 15)
		want := []editor.Range{{Start: 4, End: 9}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("insert inside expands range", func(t *testing.T) {
		got := mapUnnecessaryRanges(base, []editor.Change{{OldStart: 6, OldEnd: 6, NewStart: 6, NewEnd: 8}}, 15)
		want := []editor.Range{{Start: 4, End: 11}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("partial delete shrinks range", func(t *testing.T) {
		got := mapUnnecessaryRanges(base, []editor.Change{{OldStart: 7, OldEnd: 9, NewStart: 7, NewEnd: 7}}, 11)
		want := []editor.Range{{Start: 4, End: 7}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("full replacement drops range", func(t *testing.T) {
		got := mapUnnecessaryRanges(base, []editor.Change{{OldStart: 4, OldEnd: 9, NewStart: 4, NewEnd: 10}}, 14)
		if len(got) != 0 {
			t.Fatalf("got %+v, want empty", got)
		}
	})

	t.Run("deleting gap merges adjacent ranges", func(t *testing.T) {
		ranges := []editor.Range{{Start: 0, End: 3}, {Start: 5, End: 8}}
		got := mapUnnecessaryRanges(ranges, []editor.Change{{OldStart: 3, OldEnd: 5, NewStart: 3, NewEnd: 3}}, 6)
		want := []editor.Range{{Start: 0, End: 6}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}

func tokenKindForSubstring(t *testing.T, line string, toks []editor.Token, sub string) editor.TokenKind {
	t.Helper()
	idx := strings.Index(line, sub)
	if idx < 0 {
		t.Fatalf("substring %q not found in line %q", sub, line)
	}
	kind, ok := tokenKindAt(toks, idx)
	if !ok {
		t.Fatalf("no token covers byte %d (%q) in %q: %+v", idx, sub, line, toks)
	}
	return kind
}

func TestUnnecessaryHighlighterTypeScriptIssue69(t *testing.T) {
	src := strings.Join([]string{
		`import CccOwn from "./CccOwn";`,
		`import Project from "./Project";`,
		``,
		`export default new class Quick {`,
		`  private _nextAd = 0`,
		`  private _slideFrozenLayouts = new WeakSet<cc.Layout>()`,
		``,
		`  slideListItems(content: cc.Node, direction: 'left' | 'right', coin: number) {`,
		`    let money = 3`,
		`    content.getComponent(cc.Layout)?.updateLayout()`,
		`  }`,
		`}`,
	}, "\n")

	rangeOf := func(sub string) editor.Range {
		idx := strings.Index(src, sub)
		if idx < 0 {
			t.Fatalf("missing %q in source", sub)
		}
		return editor.Range{Start: idx, End: idx + len(sub)}
	}

	tsLang := languageFor("quick.ts")
	if tsLang == nil {
		t.Fatal("missing TypeScript language")
	}
	buf := editor.NewBuffer(src)
	state := &unnecessaryState{
		ranges: normalizeUnnecessaryRanges([]editor.Range{
			rangeOf(`import Project from "./Project";`),
			rangeOf(`_slideFrozenLayouts`),
			rangeOf(`coin`),
			rangeOf(`money`),
		}, len(src)),
		version: buf.Version(),
	}
	wrapped := wrapUnnecessaryLanguage(tsLang, unnecessaryTokenModeFor(tsLang), state)
	snap := buf.Snapshot()
	hl := wrapped.Highlighter(snap, func() {})
	hl.Highlight(snap.LineCount()-1, time.Second)

	tokensOf := func(lineIdx int) (string, []editor.Token) {
		line := snap.Line(lineIdx)
		toks, _ := hl.Tokens(lineIdx, line, nil)
		return line, toks
	}

	// Active import line remains full brightness.
	line0, toks0 := tokensOf(0)
	if got := tokenKindForSubstring(t, line0, toks0, "import"); got != editor.TokenKeyword {
		t.Errorf("active import keyword = %v, want TokenKeyword", got)
	}
	if got := tokenKindForSubstring(t, line0, toks0, `"./CccOwn"`); got != editor.TokenString {
		t.Errorf("active import string = %v, want TokenString", got)
	}

	// Unused import line preserves syntax hues in dimmed slots.
	line1, toks1 := tokensOf(1)
	if got := tokenKindForSubstring(t, line1, toks1, "import"); got != theme.DimTokenKind(editor.TokenKeyword, theme.UnnecessaryTokensFull) {
		t.Errorf("unused import keyword = %v, want dimmed keyword", got)
	}
	if got := tokenKindForSubstring(t, line1, toks1, "Project"); got != theme.DimTokenKind(editor.TokenType, theme.UnnecessaryTokensFull) {
		t.Errorf("unused import identifier = %v, want dimmed type", got)
	}
	if got := tokenKindForSubstring(t, line1, toks1, `"./Project"`); got != theme.DimTokenKind(editor.TokenString, theme.UnnecessaryTokensFull) {
		t.Errorf("unused import string = %v, want dimmed string (TokenCode)", got)
	}
	if got := tokenKindForSubstring(t, line1, toks1, ";"); got != theme.DimTokenKind(editor.TokenPunctuation, theme.UnnecessaryTokensFull) {
		t.Errorf("unused import semicolon = %v, want dimmed punct", got)
	}

	// Unused private field dims only the identifier, leaving keyword and initializer normal.
	line5, toks5 := tokensOf(5)
	if got := tokenKindForSubstring(t, line5, toks5, "private"); got != editor.TokenKeyword {
		t.Errorf("private keyword = %v, want TokenKeyword", got)
	}
	if got := tokenKindForSubstring(t, line5, toks5, "_slideFrozenLayouts"); got != theme.DimTokenKind(editor.TokenVariable, theme.UnnecessaryTokensFull) {
		t.Errorf("unused private field = %v, want dimmed variable", got)
	}
	if got := tokenKindForSubstring(t, line5, toks5, "WeakSet"); got != editor.TokenType {
		t.Errorf("WeakSet type = %v, want TokenType", got)
	}

	// Unused parameter dims coin while keeping used params and type normal.
	line7, toks7 := tokensOf(7)
	if got := tokenKindForSubstring(t, line7, toks7, "content"); got != editor.TokenVariable {
		t.Errorf("used parameter content = %v, want TokenVariable", got)
	}
	if got := tokenKindForSubstring(t, line7, toks7, "coin"); got != theme.DimTokenKind(editor.TokenVariable, theme.UnnecessaryTokensFull) {
		t.Errorf("unused parameter coin = %v, want dimmed variable", got)
	}
	if got := tokenKindForSubstring(t, line7, toks7, "number"); got != editor.TokenType {
		t.Errorf("parameter type number = %v, want TokenType", got)
	}

	// Unused local variable dims money while keeping let and 3 normal.
	line8, toks8 := tokensOf(8)
	if got := tokenKindForSubstring(t, line8, toks8, "let"); got != editor.TokenKeyword {
		t.Errorf("let keyword = %v, want TokenKeyword", got)
	}
	if got := tokenKindForSubstring(t, line8, toks8, "money"); got != theme.DimTokenKind(editor.TokenVariable, theme.UnnecessaryTokensFull) {
		t.Errorf("unused local money = %v, want dimmed variable", got)
	}
	if got := tokenKindForSubstring(t, line8, toks8, "3"); got != editor.TokenNumber {
		t.Errorf("number literal 3 = %v, want TokenNumber", got)
	}
}

func TestUnnecessaryHighlighterPreservesFunctionAndPropertySlots(t *testing.T) {
	src := "function deadFn() { return obj.prop + 42 }\n"
	tsLang := languageFor("dead.ts")
	buf := editor.NewBuffer(src)
	state := &unnecessaryState{
		ranges:  []editor.Range{{Start: 0, End: len(src) - 1}},
		version: buf.Version(),
	}
	wrapped := wrapUnnecessaryLanguage(tsLang, theme.UnnecessaryTokensFull, state)
	snap := buf.Snapshot()
	hl := wrapped.Highlighter(snap, func() {})
	hl.Highlight(0, time.Second)
	line := snap.Line(0)
	toks, _ := hl.Tokens(0, line, nil)

	if got := tokenKindForSubstring(t, line, toks, "function"); got != theme.DimTokenKind(editor.TokenKeyword, theme.UnnecessaryTokensFull) {
		t.Errorf("dead keyword = %v, want dimmed keyword", got)
	}
	if got := tokenKindForSubstring(t, line, toks, "deadFn"); got != theme.DimTokenKind(editor.TokenFunction, theme.UnnecessaryTokensFull) {
		t.Errorf("dead function = %v, want dimmed function", got)
	}
	if got := tokenKindForSubstring(t, line, toks, "prop"); got != theme.DimTokenKind(editor.TokenProperty, theme.UnnecessaryTokensFull) {
		t.Errorf("dead property = %v, want dimmed property", got)
	}
	if got := tokenKindForSubstring(t, line, toks, "42"); got != theme.DimTokenKind(editor.TokenNumber, theme.UnnecessaryTokensFull) {
		t.Errorf("dead number = %v, want dimmed number", got)
	}
}

func TestUnnecessaryHighlighterMultiLineEditPlainTextAndMarkdown(t *testing.T) {
	t.Run("multiline range and edit tracking", func(t *testing.T) {
		src := "const a = 1\nconst dead1 = 2\nconst dead2 = 3\nconst b = 4\n"
		start := strings.Index(src, "dead1")
		end := strings.Index(src, "dead2") + len("dead2")
		tsLang := languageFor("dead.ts")
		buf := editor.NewBuffer(src)
		state := &unnecessaryState{
			ranges:  []editor.Range{{Start: start, End: end}},
			version: buf.Version(),
		}
		wrapped := wrapUnnecessaryLanguage(tsLang, theme.UnnecessaryTokensFull, state)
		oldSnap := buf.Snapshot()
		hl := wrapped.Highlighter(oldSnap, func() {})
		hl.Highlight(oldSnap.LineCount()-1, time.Second)

		// Line 1: "const " normal, "dead1 = 2" dimmed.
		line1 := oldSnap.Line(1)
		toks1, _ := hl.Tokens(1, line1, nil)
		if got := tokenKindForSubstring(t, line1, toks1, "const"); got != editor.TokenKeyword {
			t.Errorf("line1 const = %v, want TokenKeyword", got)
		}
		if got := tokenKindForSubstring(t, line1, toks1, "dead1"); got != theme.DimTokenKind(editor.TokenVariable, theme.UnnecessaryTokensFull) {
			t.Errorf("line1 dead1 = %v, want dimmed variable", got)
		}
		if got := tokenKindForSubstring(t, line1, toks1, "2"); got != theme.DimTokenKind(editor.TokenNumber, theme.UnnecessaryTokensFull) {
			t.Errorf("line1 2 = %v, want dimmed number", got)
		}

		// Line 2: "const dead2" dimmed, " = 3" normal.
		line2 := oldSnap.Line(2)
		toks2, _ := hl.Tokens(2, line2, nil)
		if got := tokenKindForSubstring(t, line2, toks2, "const"); got != theme.DimTokenKind(editor.TokenKeyword, theme.UnnecessaryTokensFull) {
			t.Errorf("line2 const = %v, want dimmed keyword", got)
		}
		if got := tokenKindForSubstring(t, line2, toks2, "dead2"); got != theme.DimTokenKind(editor.TokenVariable, theme.UnnecessaryTokensFull) {
			t.Errorf("line2 dead2 = %v, want dimmed variable", got)
		}
		if got := tokenKindForSubstring(t, line2, toks2, "3"); got != editor.TokenNumber {
			t.Errorf("line2 3 = %v, want TokenNumber", got)
		}

		// Insert a line at the top; dimmed range shifts down by one line.
		prefix := "// header\n"
		buf.Edit(editor.Edit{Start: 0, End: 0, Text: prefix})
		nextSnap := buf.Snapshot()
		hl.Edit(oldSnap, nextSnap, []editor.Change{{OldStart: 0, OldEnd: 0, NewStart: 0, NewEnd: len(prefix)}})
		hl.Highlight(nextSnap.LineCount()-1, time.Second)

		shifted := nextSnap.Line(2)
		shiftedToks, _ := hl.Tokens(2, shifted, nil)
		if got := tokenKindForSubstring(t, shifted, shiftedToks, "dead1"); got != theme.DimTokenKind(editor.TokenVariable, theme.UnnecessaryTokensFull) {
			t.Errorf("after insert, line2 dead1 = %v, want dimmed variable", got)
		}
		if state.version != nextSnap.Version() {
			t.Errorf("state.version = %d, want %d", state.version, nextSnap.Version())
		}
	})

	t.Run("plain text buffer splits partial line", func(t *testing.T) {
		src := "keep unused keep\n"
		start := strings.Index(src, "unused")
		buf := editor.NewBuffer(src)
		state := &unnecessaryState{
			ranges:  []editor.Range{{Start: start, End: start + len("unused")}},
			version: buf.Version(),
		}
		wrapped := wrapUnnecessaryLanguage(nil, unnecessaryTokenModeFor(nil), state)
		snap := buf.Snapshot()
		hl := wrapped.Highlighter(snap, func() {})
		toks, exact := hl.Tokens(0, snap.Line(0), nil)
		if !exact {
			t.Fatal("expected exact=true for plain text highlighter")
		}
		want := []editor.Token{
			{End: start, Kind: editor.TokenText},
			{End: start + len("unused"), Kind: editor.TokenInvalid},
			{End: len(snap.Line(0)), Kind: editor.TokenText},
		}
		if !slices.Equal(toks, want) {
			t.Fatalf("plain text tokens = %+v, want %+v", toks, want)
		}
	})

	t.Run("markdown and diff use minimal dimming mode", func(t *testing.T) {
		mdLang := languageFor("notes.md")
		if got := unnecessaryTokenModeFor(mdLang); got != theme.UnnecessaryTokensMinimal {
			t.Fatalf("markdown mode = %v, want Minimal", got)
		}
		diffLang := languageFor("change.diff")
		if got := unnecessaryTokenModeFor(diffLang); got != theme.UnnecessaryTokensMinimal {
			t.Fatalf("diff mode = %v, want Minimal", got)
		}
		src := "# Title\n**bold** stale\n"
		start := strings.Index(src, "stale")
		buf := editor.NewBuffer(src)
		state := &unnecessaryState{
			ranges:  []editor.Range{{Start: start, End: start + len("stale")}},
			version: buf.Version(),
		}
		wrapped := wrapUnnecessaryLanguage(mdLang, theme.UnnecessaryTokensMinimal, state)
		snap := buf.Snapshot()
		hl := wrapped.Highlighter(snap, func() {})
		hl.Highlight(snap.LineCount()-1, time.Second)
		toks0, _ := hl.Tokens(0, snap.Line(0), nil)
		if got := tokenKindForSubstring(t, snap.Line(0), toks0, "Title"); got != editor.TokenHeading {
			t.Errorf("markdown heading = %v, want TokenHeading", got)
		}
		toks1, _ := hl.Tokens(1, snap.Line(1), nil)
		if got := tokenKindForSubstring(t, snap.Line(1), toks1, "bold"); got != editor.TokenStrong {
			t.Errorf("markdown bold = %v, want TokenStrong", got)
		}
		if got := tokenKindForSubstring(t, snap.Line(1), toks1, "stale"); got != editor.TokenInvalid {
			t.Errorf("markdown unnecessary = %v, want TokenInvalid", got)
		}
	})
}

func TestWorkbenchDiagnosticsUnnecessaryLifecycle(t *testing.T) {
	src := "import Unused from './u';\nlet money = 3;\n"
	tsLang := languageFor("app.ts")
	jsLang := languageFor("app.js")
	buf := editor.NewBuffer(src)
	buf.SetLanguage(tsLang)

	tab := &docTab{
		id:   1,
		path: "/ws/app.ts",
		kind: kindText,
		st:   &editor.State{Buffer: buf},
	}
	peer := &docTab{
		id:    2,
		group: 1,
		path:  "/ws/app.ts",
		kind:  kindText,
		st:    &editor.State{Buffer: buf},
	}
	w := &Workbench{
		tabs:        []*docTab{tab, peer},
		active:      tab.id,
		groupActive: [2]int{tab.id, peer.id},
	}

	moneyStart := strings.Index(src, "money")
	importEnd := strings.Index(src, "\n")

	// Publish unsorted diagnostics: money first, then import (both unnecessary) plus a normal warning.
	w.onDiagnostics(tab.path, 1, []lsp.Diagnostic{
		{
			Range:    lsp.Range{Start: moneyStart, End: moneyStart + len("money")},
			Severity: 4,
			Message:  "'money' is declared but its value is never read.",
			Source:   "ts",
			Code:     "6133",
			Tags:     []lsp.DiagnosticTag{lsp.DiagnosticTagUnnecessary},
		},
		{
			Range:    lsp.Range{Start: 0, End: importEnd},
			Severity: 4,
			Message:  "All imports in import declaration are unused.",
			Source:   "ts",
			Code:     "6192",
			Tags:     []lsp.DiagnosticTag{lsp.DiagnosticTagUnnecessary},
		},
	})

	if got := w.bufferUnnecessaryMode(buf); got != theme.UnnecessaryTokensFull {
		t.Fatalf("mode = %v, want Full", got)
	}
	if got := w.bufferBaseLanguage(buf); got != tsLang {
		t.Fatalf("base language = %v, want TypeScript", got)
	}
	if buf.Language() == tsLang {
		t.Fatal("expected wrapped language on buffer while unnecessary diagnostics are active")
	}
	if buf.Language().Name != tsLang.Name {
		t.Fatalf("wrapped language name = %q, want %q", buf.Language().Name, tsLang.Name)
	}

	// Peer tab shares the same buffer and automatically gets the dimmed editor theme.
	darkDim := w.editorThemeFor(&theme.Dark, peer.st.Buffer)
	darkDimAgain := w.editorThemeFor(&theme.Dark, tab.st.Buffer)
	if darkDim != darkDimAgain {
		t.Fatal("editorThemeFor should reuse cached pointer for unchanged palette and mode")
	}
	if darkDim.Tokens[editor.TokenInvalid].Color != theme.Dark.Text.Alpha(theme.EditorUnnecessaryAlpha) {
		t.Fatalf("dark dimmed text = %+v, want %+v", darkDim.Tokens[editor.TokenInvalid].Color, theme.Dark.Text.Alpha(theme.EditorUnnecessaryAlpha))
	}
	lightDim := w.editorThemeFor(&theme.Light, tab.st.Buffer)
	if lightDim.Tokens[editor.TokenInvalid].Color != theme.Light.Text.Alpha(theme.EditorUnnecessaryAlpha) {
		t.Fatalf("light dimmed text = %+v, want %+v", lightDim.Tokens[editor.TokenInvalid].Color, theme.Light.Text.Alpha(theme.EditorUnnecessaryAlpha))
	}

	// Repeating identical diagnostics reuses the existing wrapped language pointer.
	wrapped1 := buf.Language()
	w.onDiagnostics(tab.path, 1, []lsp.Diagnostic{
		{
			Range:    lsp.Range{Start: 0, End: importEnd},
			Severity: 4,
			Message:  "All imports in import declaration are unused.",
			Source:   "ts",
			Code:     "6192",
			Tags:     []lsp.DiagnosticTag{lsp.DiagnosticTagUnnecessary},
		},
		{
			Range:    lsp.Range{Start: moneyStart, End: moneyStart + len("money")},
			Severity: 4,
			Message:  "'money' is declared but its value is never read.",
			Source:   "ts",
			Code:     "6133",
			Tags:     []lsp.DiagnosticTag{lsp.DiagnosticTagUnnecessary},
		},
	})
	if buf.Language() != wrapped1 {
		t.Fatal("identical unnecessary ranges should not replace wrapped language")
	}

	// Manual language override keeps unnecessary dimming active on the new language.
	w.setTabLanguage(tab, jsLang)
	if got := w.bufferBaseLanguage(buf); got != jsLang {
		t.Fatalf("base language after override = %v, want JavaScript", got)
	}
	if got := w.bufferUnnecessaryMode(buf); got != theme.UnnecessaryTokensFull {
		t.Fatalf("mode after override = %v, want Full", got)
	}
	if tab.customLang != jsLang || peer.customLang != jsLang {
		t.Fatalf("customLang not synced on peers: tab=%v peer=%v", tab.customLang, peer.customLang)
	}

	// Edit buffer, then deliver a diagnostic computed against the pre-edit version:
	// SetDiagnostics maps offsets forward and dimming uses the moved range.
	preEditVer := lspVersion(buf.Version())
	prefix := "// note\n"
	buf.Edit(editor.Edit{Start: 0, End: 0, Text: prefix})
	w.onDiagnostics(tab.path, preEditVer, []lsp.Diagnostic{
		{
			Range:    lsp.Range{Start: moneyStart, End: moneyStart + len("money")},
			Severity: 4,
			Message:  "'money' is declared but its value is never read.",
			Source:   "ts",
			Code:     "6133",
			Tags:     []lsp.DiagnosticTag{lsp.DiagnosticTagUnnecessary},
		},
	})
	ov := w.unnecessary[buf]
	wantMoved := []editor.Range{{Start: moneyStart + len(prefix), End: moneyStart + len(prefix) + len("money")}}
	if ov == nil || ov.state == nil || !slices.Equal(ov.state.ranges, wantMoved) {
		t.Fatalf("moved unnecessary ranges = %+v, want %+v", ov, wantMoved)
	}

	// Clearing unnecessary diagnostics restores the exact base language pointer.
	w.onDiagnostics(tab.path, lspVersion(buf.Version()), nil)
	if buf.Language() != jsLang {
		t.Fatalf("language after clearing diagnostics = %v, want JavaScript", buf.Language())
	}
	if got := w.bufferUnnecessaryMode(buf); got != theme.UnnecessaryTokensNone {
		t.Fatalf("mode after clearing diagnostics = %v, want None", got)
	}
	if got := w.editorThemeFor(&theme.Dark, buf); got != w.editorTheme(&theme.Dark) {
		t.Fatal("editorThemeFor should return standard editorTheme when no unnecessary ranges exist")
	}

	// Save As case: changing buf.SetLanguage before lspCloseTab must not clobber the new language.
	w.onDiagnostics(tab.path, lspVersion(buf.Version()), []lsp.Diagnostic{
		{
			Range:    lsp.Range{Start: 0, End: 4},
			Severity: 4,
			Message:  "unused",
			Tags:     []lsp.DiagnosticTag{lsp.DiagnosticTagUnnecessary},
		},
	})
	buf.SetLanguage(tsLang)
	w.lspCloseTab(tab)
	if buf.Language() != tsLang {
		t.Fatalf("lspCloseTab clobbered updated language: got %v, want TypeScript", buf.Language())
	}
	if len(w.unnecessary) != 0 {
		t.Fatalf("expected empty unnecessary map after lspCloseTab, got %d entries", len(w.unnecessary))
	}

	// stopLSP clears remaining overlays and restores base language.
	w.onDiagnostics(tab.path, lspVersion(buf.Version()), []lsp.Diagnostic{
		{
			Range:    lsp.Range{Start: 0, End: 4},
			Severity: 4,
			Message:  "unused",
			Tags:     []lsp.DiagnosticTag{lsp.DiagnosticTagUnnecessary},
		},
	})
	w.stopLSP()
	if buf.Language() != tsLang || len(w.unnecessary) != 0 {
		t.Fatalf("stopLSP did not restore base language: lang=%v overlays=%d", buf.Language(), len(w.unnecessary))
	}
}
