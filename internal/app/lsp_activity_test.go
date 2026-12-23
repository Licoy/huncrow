package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/locales"
)

func TestFormatLSPProgressItem(t *testing.T) {
	setLocale("en")

	tests := []struct {
		name string
		in   lsp.Progress
		want string
	}{
		{
			name: "title only no percent",
			in:   lsp.Progress{Title: "Indexing", Percentage: -1},
			want: "Indexing",
		},
		{
			name: "title with percent",
			in:   lsp.Progress{Title: "Indexing", Percentage: 42},
			want: "Indexing 42%",
		},
		{
			name: "title and message with percent",
			in:   lsp.Progress{Title: "Loading packages", Message: "pkg/foo", Percentage: 50},
			want: locales.StatusLSPProgressDetail("Loading packages", "pkg/foo") + " 50%",
		},
		{
			name: "jdtls message already contains percent",
			in:   lsp.Progress{Title: "Initialize Workspace", Message: "Importing Maven project(s) - 24%", Percentage: 23},
			want: locales.StatusLSPProgressDetail("Initialize Workspace", "Importing Maven project(s) - 24%"),
		},
		{
			name: "jdtls language status title contains percent",
			in:   lsp.Progress{Title: "24% Starting Java Language Server - Importing project robot-api-device", Percentage: -1},
			want: "24% Starting Java Language Server - Importing project robot-api-device",
		},
		{
			name: "jdtls message starts with title and contains percent",
			in:   lsp.Progress{Title: "Building", Message: "Building - 0%", Percentage: 0},
			want: "Building - 0%",
		},
		{
			name: "message starts with title without percent appends percent",
			in:   lsp.Progress{Title: "Building", Message: "Building workspace", Percentage: 75},
			want: "Building workspace 75%",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatLSPProgressItem(tc.in); got != tc.want {
				t.Fatalf("formatLSPProgressItem(%+v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFormatLSPStatusProgressAndTooltip(t *testing.T) {
	setLocale("en")

	items := []lsp.Progress{
		{Title: "Initialize Workspace", Message: "Importing Maven project(s) - 24%", Percentage: 23},
		{Title: "Building", Message: "Building - 0%", Percentage: 0},
	}
	gotStatus := formatLSPStatusProgress("jdtls", items)
	wantStatus := locales.StatusLSPProgress("jdtls", "Building - 0%")
	if gotStatus != wantStatus {
		t.Fatalf("formatLSPStatusProgress = %q, want %q", gotStatus, wantStatus)
	}
	if empty := formatLSPStatusProgress("jdtls", nil); empty != "" {
		t.Fatalf("expected empty status for no progress, got %q", empty)
	}

	tip := formatLSPTooltip("jdtls", items, "Project config issue")
	wantLines := []string{
		locales.StatusLSPTooltip("jdtls"),
		locales.StatusLSPProgressDetail("Initialize Workspace", "Importing Maven project(s) - 24%"),
		"Building - 0%",
		locales.StatusLSPWarningTooltip("Project config issue"),
	}
	if wantTip := strings.Join(wantLines, "\n"); tip != wantTip {
		t.Fatalf("formatLSPTooltip =\n%s\nwant:\n%s", tip, wantTip)
	}

	w := &Workbench{}
	entries := w.lspStatusMenuEntries(lsp.ServerStatus{Name: "jdtls", Progress: items}, "1.63.0")
	// Expected: version, progress[0], progress[1], sep, restart, open output
	if len(entries) != 6 {
		t.Fatalf("len(entries) = %d, want 6", len(entries))
	}
	if !entries[1].Disabled || entries[1].Label != wantLines[1] {
		t.Fatalf("entry[1] = %+v, want disabled %q", entries[1], wantLines[1])
	}
	if !entries[2].Disabled || entries[2].Label != wantLines[2] {
		t.Fatalf("entry[2] = %+v, want disabled %q", entries[2], wantLines[2])
	}
	if !entries[3].Sep {
		t.Fatalf("entry[3] should be separator, got %+v", entries[3])
	}
}

func TestDefStateMachine(t *testing.T) {
	setLocale("en")
	base := time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC)

	t.Run("fast result before 300ms never shows pending", func(t *testing.T) {
		var s defState
		gen := s.begin(base, nil, 10, 10, 1, lookupDefinition)
		if s.tick(base.Add(299 * time.Millisecond)) {
			t.Fatal("should not transition before 300ms")
		}
		if s.showPopover() || s.showStatus() {
			t.Fatalf("expected hidden before 300ms, phase=%v", s.phase)
		}
		if !s.finishFound(gen) {
			t.Fatal("finishFound should succeed for current gen")
		}
		if s.phase != defIdle || s.showPopover() {
			t.Fatalf("expected idle after found, got phase=%v", s.phase)
		}
	})

	t.Run("pending after 300ms then empty and auto expire", func(t *testing.T) {
		var s defState
		gen := s.begin(base, nil, 10, 10, 1, lookupDefinition)
		if !s.tick(base.Add(definitionPendingDelay)) {
			t.Fatal("expected transition to pending at 300ms")
		}
		if s.phase != defPending || !s.showPopover() || !s.showStatus() {
			t.Fatalf("expected pending state, got %+v", s)
		}
		if s.popoverKey() != "definition-pending" {
			t.Fatalf("popoverKey = %q, want definition-pending", s.popoverKey())
		}
		if s.message != locales.LspDefinitionPending() {
			t.Fatalf("message = %q, want %q", s.message, locales.LspDefinitionPending())
		}

		doneAt := base.Add(500 * time.Millisecond)
		if !s.finishEmpty(gen, doneAt, "gopls", nil) {
			t.Fatal("finishEmpty should succeed")
		}
		if s.phase != defEmpty || s.showStatus() || !s.showPopover() {
			t.Fatalf("expected defEmpty popover without status, got %+v", s)
		}
		if s.popoverKey() != "definition-empty" {
			t.Fatalf("popoverKey = %q, want definition-empty", s.popoverKey())
		}
		if s.message != locales.LspNoDefinition() {
			t.Fatalf("message = %q, want %q", s.message, locales.LspNoDefinition())
		}

		if s.tick(doneAt.Add(definitionResultTTL - time.Millisecond)) {
			t.Fatal("should not expire before 2s")
		}
		if !s.tick(doneAt.Add(definitionResultTTL)) {
			t.Fatal("should expire at 2s")
		}
		if s.phase != defIdle || s.showPopover() {
			t.Fatalf("expected idle after expiry, got %+v", s)
		}
	})

	t.Run("empty while server has progress includes progress title", func(t *testing.T) {
		var s defState
		gen := s.begin(base, nil, 10, 10, 1, lookupDefinition)
		prog := []lsp.Progress{
			{Title: "Initialize Workspace", Percentage: -1},
			{Title: "Importing Maven projects", Percentage: 40},
		}
		if !s.finishEmpty(gen, base.Add(time.Second), "jdtls", prog) {
			t.Fatal("finishEmpty should succeed")
		}
		want := locales.LspNoDefinitionBusy("jdtls", "Importing Maven projects")
		if s.message != want {
			t.Fatalf("message = %q, want %q", s.message, want)
		}
	})

	t.Run("timeout and error terminal states", func(t *testing.T) {
		var s defState
		gen := s.begin(base, nil, 10, 10, 1, lookupDefinition)
		if !s.finishTimeout(gen, base.Add(definitionTimeout)) {
			t.Fatal("finishTimeout should succeed")
		}
		if s.phase != defTimeout || s.message != locales.LspDefinitionTimeout() {
			t.Fatalf("unexpected timeout state: %+v", s)
		}
		s.dismissResult()
		if s.phase != defIdle {
			t.Fatalf("dismissResult should clear timeout, got %+v", s)
		}

		gen2 := s.begin(base, nil, 10, 10, 1, lookupDefinition)
		rawErr := "rpc error:\nmethod not supported"
		if !s.finishError(gen2, base.Add(time.Second), rawErr) {
			t.Fatal("finishError should succeed")
		}
		wantMsg := locales.LspDefinitionFailed("rpc error: method not supported")
		if s.phase != defError || s.message != wantMsg || s.tooltip != rawErr {
			t.Fatalf("unexpected error state: %+v", s)
		}
	})

	t.Run("cancel and stale generation are discarded", func(t *testing.T) {
		var s defState
		gen1 := s.begin(base, nil, 10, 10, 1, lookupDefinition)
		s.cancel()
		if s.phase != defIdle {
			t.Fatalf("expected idle after cancel, got %v", s.phase)
		}
		if s.finishEmpty(gen1, base.Add(time.Second), "gopls", nil) {
			t.Fatal("stale gen1 should be ignored after cancel")
		}
		if s.finishTimeout(gen1, base.Add(time.Second)) {
			t.Fatal("stale gen1 timeout should be ignored")
		}
		if s.finishError(gen1, base.Add(time.Second), "boom") {
			t.Fatal("stale gen1 error should be ignored")
		}

		gen2 := s.begin(base, nil, 20, 20, 2, lookupDefinition)
		if s.finishFound(gen1) {
			t.Fatal("stale gen1 should not clear active gen2")
		}
		if s.phase != defWaiting || s.gen != gen2 {
			t.Fatalf("gen2 should remain active, got %+v", s)
		}
	})
}

func TestLSPServerMessageHandling(t *testing.T) {
	setLocale("en")

	w := &Workbench{}

	// Info and Log messages are ignored by the UI layer.
	w.onLSPMessage(lsp.ServerMessage{Server: "jdtls", Type: lsp.MessageInfo, Message: "info"})
	w.onLSPMessage(lsp.ServerMessage{Server: "jdtls", Type: lsp.MessageLog, Message: "log"})
	if len(w.toasts) != 0 || len(w.output.lines(outputLSP)) != 0 || w.lspWarningFor("jdtls") != "" {
		t.Fatalf("info/log should have no UI effect: toasts=%d logs=%d warn=%q",
			len(w.toasts), len(w.output.lines(outputLSP)), w.lspWarningFor("jdtls"))
	}

	// Error produces a toast with View Output action (single-line truncated) and logs full error.
	longErr := strings.Repeat("x", maxLSPNoticeRunes+30) + "\nsecond line"
	w.onLSPMessage(lsp.ServerMessage{Server: "jdtls", Type: lsp.MessageError, Message: longErr})
	if len(w.toasts) != 1 {
		t.Fatalf("expected 1 toast for error, got %d", len(w.toasts))
	}
	if w.toasts[0].Action != locales.LspServerViewOutput() || w.toasts[0].OnAction == nil {
		t.Fatalf("expected View Output action on error toast, got %+v", w.toasts[0])
	}
	if strings.Contains(w.toasts[0].Title, "\n") || !strings.HasSuffix(w.toasts[0].Title, "…") {
		t.Fatalf("expected single-line truncated toast title, got %q", w.toasts[0].Title)
	}
	logs := w.output.lines(outputLSP)
	if len(logs) != 1 || !logs[0].err || !strings.Contains(logs[0].text, longErr) {
		t.Fatalf("expected full error logged to LSP channel, got %+v", logs)
	}

	// Warning logs without toast, sets status warning, and localizes terse WARNING.
	w.onLSPMessage(lsp.ServerMessage{Server: "jdtls", Type: lsp.MessageWarning, Message: "WARNING"})
	if len(w.toasts) != 1 {
		t.Fatalf("warning should not add toast, got %d", len(w.toasts))
	}
	if got := w.lspWarningFor("jdtls"); got != locales.LspProjectConfigWarning() {
		t.Fatalf("warning = %q, want %q", got, locales.LspProjectConfigWarning())
	}
	logs = w.output.lines(outputLSP)
	if len(logs) != 2 || logs[1].err {
		t.Fatalf("expected non-error log for warning, got %+v", logs)
	}

	// Server restart (Starting transition) clears that server's warning.
	w.onLSPStatus([]lsp.ServerStatus{{Name: "jdtls", State: lsp.Starting, Restarts: 1}})
	if got := w.lspWarningFor("jdtls"); got != "" {
		t.Fatalf("expected warning cleared on restart, got %q", got)
	}

	// Opening LSP output also clears warnings.
	w.onLSPMessage(lsp.ServerMessage{Server: "gopls", Type: lsp.MessageWarning, Message: "go.mod out of date"})
	if w.lspWarningFor("gopls") == "" {
		t.Fatal("expected gopls warning to be set")
	}
	w.openLSPOutput()
	if got := w.lspWarningFor("gopls"); got != "" {
		t.Fatalf("expected warning cleared after openLSPOutput, got %q", got)
	}
}

func TestIdentRange(t *testing.T) {
	cases := []struct {
		line       string
		col        int
		start, end int
	}{
		{"foo.barBaz(x)", 5, 4, 10},
		{"foo.barBaz(x)", 4, 4, 10},
		{"foo.barBaz(x)", 10, 4, 10},
		{"a + b", 2, 2, 2},
		{"变量名 = 1", 3, 0, 9},
		{"$el_1", 99, 0, 5},
		{"", 0, 0, 0},
	}
	for _, tc := range cases {
		start, end := identRange(tc.line, tc.col)
		if start != tc.start || end != tc.end {
			t.Errorf("identRange(%q, %d) = %d,%d, want %d,%d", tc.line, tc.col, start, end, tc.start, tc.end)
		}
	}
}
