package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestAIOptionsModelSplitFlattenAndLookup(t *testing.T) {
	opts := []acp.ConfigOption{
		{
			ID:           "model",
			Name:         "Model",
			Category:     "model",
			Type:         "select",
			CurrentValue: "claude-sonnet",
			Options: []acp.ConfigSelectOption{
				{Value: "auto", Name: "Auto", Description: "Pick automatically"},
			},
			Groups: []acp.ConfigSelectGroup{
				{
					Group: "anthropic",
					Name:  "Anthropic",
					Options: []acp.ConfigSelectOption{
						{Value: "claude-sonnet", Name: "Claude Sonnet", Description: "Balanced"},
						{Value: "claude-opus", Name: "Claude Opus"},
					},
				},
				{
					Group: "empty",
					Name:  "Empty Group",
				},
			},
		},
		{
			ID:           "reasoning",
			Name:         "Reasoning",
			Category:     "thought_level",
			Type:         "select",
			CurrentValue: "high",
			Options: []acp.ConfigSelectOption{
				{Value: "low", Name: "Low"},
				{Value: "high", Name: "High"},
			},
		},
		{
			ID:           "perm",
			Name:         "Mode",
			Category:     "mode",
			Type:         "select",
			CurrentValue: "ask",
			Options: []acp.ConfigSelectOption{
				{Value: "ask", Name: "Ask"},
				{Value: "auto", Name: "Auto"},
			},
		},
		{
			ID:           "speed",
			Name:         "Speed",
			Category:     "speed",
			Type:         "select",
			CurrentValue: "fast",
			Options: []acp.ConfigSelectOption{
				{Value: "standard", Name: "Standard"},
				{Value: "fast", Name: "Fast"},
			},
		},
		{
			ID:           "model_extra",
			Name:         "Secondary Model",
			Category:     "model",
			Type:         "select",
			CurrentValue: "mini",
			Options: []acp.ConfigSelectOption{
				{Value: "mini", Name: "Mini"},
			},
		},
		{
			ID:           "flag",
			Name:         "Bool Flag",
			Category:     "other",
			Type:         "boolean",
			CurrentValue: true,
		},
		{
			ID:       "empty_select",
			Name:     "Empty",
			Category: "other",
			Type:     "select",
		},
	}

	model := buildAIOptionsModel(opts)
	if model.Model == nil || model.Model.ID != "model" {
		t.Fatalf("Model = %+v, want id=model", model.Model)
	}
	if model.ThoughtLevel == nil || model.ThoughtLevel.ID != "reasoning" {
		t.Fatalf("ThoughtLevel = %+v, want id=reasoning", model.ThoughtLevel)
	}
	if model.Mode == nil || model.Mode.ID != "perm" {
		t.Fatalf("Mode = %+v, want id=perm", model.Mode)
	}
	if len(model.More) != 2 || model.More[0].ID != "speed" || model.More[1].ID != "model_extra" {
		t.Fatalf("More = %+v, want [speed model_extra]", model.More)
	}

	if got := aiOptionCurrentLabel(*model.Model); got != "Claude Sonnet" {
		t.Fatalf("aiOptionCurrentLabel(model) = %q, want %q", got, "Claude Sonnet")
	}
	if got := aiOptionCurrentLabel(acp.ConfigOption{Name: "Mode", CurrentValue: "unknown"}); got != "unknown" {
		t.Fatalf("aiOptionCurrentLabel(unknown) = %q, want %q", got, "unknown")
	}
	if got := aiOptionCurrentLabel(acp.ConfigOption{Name: "Mode"}); got != "Mode" {
		t.Fatalf("aiOptionCurrentLabel(empty) = %q, want %q", got, "Mode")
	}

	rows := flattenAIOptionRows(*model.Model)
	if len(rows) != 4 {
		t.Fatalf("flattenAIOptionRows len = %d, want 4 (%+v)", len(rows), rows)
	}
	if rows[0].IsHeader || rows[0].Choice.Value != "auto" || rows[0].Choice.Selected {
		t.Fatalf("row[0] = %+v, want unselected flat choice auto", rows[0])
	}
	if !rows[1].IsHeader || rows[1].Header != "Anthropic" {
		t.Fatalf("row[1] = %+v, want header Anthropic", rows[1])
	}
	if rows[2].IsHeader || rows[2].Choice.Value != "claude-sonnet" || !rows[2].Choice.Selected || rows[2].Choice.Description != "Balanced" {
		t.Fatalf("row[2] = %+v, want selected claude-sonnet with description Balanced", rows[2])
	}
	if rows[3].IsHeader || rows[3].Choice.Value != "claude-opus" || rows[3].Choice.Selected {
		t.Fatalf("row[3] = %+v, want unselected claude-opus", rows[3])
	}
}

func TestAIUsageFormatting(t *testing.T) {
	tokenCases := []struct {
		in   int64
		want string
	}{
		{-5, "0"},
		{0, "0"},
		{512, "512"},
		{999, "999"},
		{1000, "1k"},
		{1234, "1.2k"},
		{12345, "12.3k"},
		{99940, "99.9k"},
		{99960, "100k"},
		{250000, "250k"},
		{999950, "1M"},
		{1000000, "1M"},
		{1250000, "1.3M"},
		{12500000, "12.5M"},
	}
	for _, tc := range tokenCases {
		if got := formatAITokenCount(tc.in); got != tc.want {
			t.Errorf("formatAITokenCount(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if got := formatAIUsageShort(nil); got != "" {
		t.Fatalf("formatAIUsageShort(nil) = %q, want empty", got)
	}
	if got := formatAIUsageShort(&acp.UpdateUsage{Used: 12345, Size: 1000000}); got != "12.3k / 1M" {
		t.Fatalf("formatAIUsageShort = %q, want %q", got, "12.3k / 1M")
	}
	if got := formatAIUsageShort(&acp.UpdateUsage{Used: 4200, Size: 0}); got != "4.2k" {
		t.Fatalf("formatAIUsageShort(size=0) = %q, want %q", got, "4.2k")
	}
	if got := formatIntWithCommas(1234567); got != "1,234,567" {
		t.Fatalf("formatIntWithCommas = %q, want 1,234,567", got)
	}
	if got := formatAICost(&acp.UsageCost{Amount: 0.042, Currency: "USD"}); got != "$0.0420" {
		t.Fatalf("formatAICost(USD) = %q, want $0.0420", got)
	}
	if got := formatAICost(&acp.UsageCost{Amount: 1.5, Currency: "EUR"}); got != "1.5000 EUR" {
		t.Fatalf("formatAICost(EUR) = %q, want 1.5000 EUR", got)
	}
}

func TestAIPendingBufferAdoptAndStaleOpen(t *testing.T) {
	var st aiChatState
	st.chat = newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})

	// Early updates arrive before Open returns ChatInfo, including an unrelated
	// orphaned chat ID that must be discarded on adoption.
	st.applyEventUpdate("chat-1", acp.UpdateAvailableCommands{
		Commands: []acp.Command{{Name: "plan", Description: "Make a plan"}},
	})
	st.applyEventUpdate("chat-1", acp.UpdateMessageChunk{
		Role:    "agent",
		Content: acp.TextBlock("replayed hello"),
	})
	st.applyEventPermission(agents.EventPermission{
		Chat: "chat-1",
		ID:   "perm-early",
		Request: acp.PermissionRequest{
			ToolCall: acp.UpdateToolCallUpdate{ToolCallID: "tool-1"},
			Options:  []acp.PermissionOption{{OptionID: "deny", Name: "Deny", Kind: "reject_once"}},
		},
	})
	st.applyEventUpdate("chat-orphan", acp.UpdateMessageChunk{
		Role:    "agent",
		Content: acp.TextBlock("should be dropped"),
	})

	// The open result of a conversation closed meanwhile changes nothing.
	closed := newAIChatSession(st.chat.agent)
	if stale := st.applyOpenResult(closed, agents.ChatInfo{ID: "chat-stale"}, nil); !stale {
		t.Fatal("expected a closed conversation's result to be rejected as stale")
	}
	if st.chat.status != aiChatConnecting {
		t.Fatalf("stale open result mutated chat status to %v", st.chat.status)
	}

	// The live conversation adopts chat-1's buffered events and populates Options from ChatInfo.
	info := agents.ChatInfo{
		ID:        "chat-1",
		AgentID:   "agy",
		SessionID: "sess-1",
		Options: []acp.ConfigOption{
			{ID: "model", Category: "model", Type: "select", CurrentValue: "m1"},
		},
	}
	if stale := st.applyOpenResult(st.chat, info, nil); stale {
		t.Fatal("expected the live conversation's open result to succeed")
	}
	if st.chat.status != aiChatReady || st.chat.info.ID != "chat-1" {
		t.Fatalf("after adopt: status=%v id=%q", st.chat.status, st.chat.info.ID)
	}
	if len(st.chat.pending) != 0 {
		t.Fatalf("expected pending map cleared after adopt, got %d entries", len(st.chat.pending))
	}
	if len(st.chat.transcript.Commands) != 1 || st.chat.transcript.Commands[0].Name != "plan" {
		t.Fatalf("adopted commands = %+v", st.chat.transcript.Commands)
	}
	if len(st.chat.transcript.Entries) != 2 || st.chat.transcript.Entries[0].Text != "replayed hello" {
		t.Fatalf("adopted entries = %+v", st.chat.transcript.Entries)
	}
	if st.pendingPermissionCount() != 1 {
		t.Fatalf("pendingPermissionCount = %d, want 1", st.pendingPermissionCount())
	}
	if len(st.chat.transcript.Options) != 1 || st.chat.transcript.Options[0].ID != "model" {
		t.Fatalf("adopted options = %+v", st.chat.transcript.Options)
	}

	// Clearing permission removes it from active chat.
	st.clearEventPermission("perm-early")
	if st.pendingPermissionCount() != 0 {
		t.Fatalf("pendingPermissionCount after clear = %d, want 0", st.pendingPermissionCount())
	}

	// In the next conversation, a newer UpdateConfigOptions in pending takes
	// precedence over ChatInfo.Options.
	st.chat = newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	st.applyEventUpdate("chat-2", acp.UpdateConfigOptions{
		Options: []acp.ConfigOption{{ID: "model", Category: "model", Type: "select", CurrentValue: "newer"}},
	})
	if stale := st.applyOpenResult(st.chat, agents.ChatInfo{
		ID:      "chat-2",
		Options: []acp.ConfigOption{{ID: "model", Category: "model", Type: "select", CurrentValue: "older"}},
	}, nil); stale {
		t.Fatal("expected the next open result to succeed")
	}
	if got := aiOptionCurrentValue(st.chat.transcript.Options[0]); got != "newer" {
		t.Fatalf("config_option_update should win over initial ChatInfo.Options: got %q, want newer", got)
	}
}

func TestAIToolVisualsAndPermissionDefaults(t *testing.T) {
	kindCases := []struct {
		kind string
		want any
	}{
		{"read", icons.OpenFile},
		{"edit", icons.Edit},
		{"delete", icons.Delete},
		{"move", icons.Move},
		{"search", icons.Search},
		{"execute", icons.Terminal},
		{"think", icons.Brain},
		{"fetch", icons.Globe},
		{"other", icons.Wrench},
		{"", icons.Wrench},
	}
	for _, tc := range kindCases {
		if got := aiToolKindIcon(tc.kind); got != tc.want {
			t.Errorf("aiToolKindIcon(%q) mismatch", tc.kind)
		}
	}

	statusCases := []struct {
		status   string
		wantIcon any
		wantTone aiToolTone
		wantSpin bool
	}{
		{"pending", icons.Circle, aiToneMuted, false},
		{"in_progress", (*any)(nil), aiToneRunning, true},
		{"completed", icons.Check, aiToneSuccess, false},
		{"failed", icons.Close, aiToneDanger, false},
	}
	for _, tc := range statusCases {
		icon, tone, spin := aiToolStatusVisual(tc.status)
		if tone != tc.wantTone || spin != tc.wantSpin {
			t.Errorf("aiToolStatusVisual(%q) = (tone=%v, spin=%v), want (%v, %v)", tc.status, tone, spin, tc.wantTone, tc.wantSpin)
		}
		if tc.wantSpin && icon != nil {
			t.Errorf("aiToolStatusVisual(%q) icon = non-nil when spinning", tc.status)
		}
		if !tc.wantSpin && icon != tc.wantIcon {
			t.Errorf("aiToolStatusVisual(%q) icon mismatch", tc.status)
		}
	}

	// Permission default focus selection.
	if got := aiPermissionDefaultFocusIndex(nil); got != -1 {
		t.Fatalf("empty options focus = %d, want -1", got)
	}
	optsWithRejectOnce := []acp.PermissionOption{
		{OptionID: "a1", Kind: "allow_once"},
		{OptionID: "a2", Kind: "allow_always"},
		{OptionID: "r2", Kind: "reject_always"},
		{OptionID: "r1", Kind: "reject_once"},
	}
	if got := aiPermissionDefaultFocusIndex(optsWithRejectOnce); got != 3 {
		t.Fatalf("focus with reject_once = %d, want 3", got)
	}
	optsWithRejectAlwaysOnly := []acp.PermissionOption{
		{OptionID: "a1", Kind: "allow_once"},
		{OptionID: "r2", Kind: "reject_always"},
	}
	if got := aiPermissionDefaultFocusIndex(optsWithRejectAlwaysOnly); got != 1 {
		t.Fatalf("focus with reject_always only = %d, want 1", got)
	}
	optsAllowOnly := []acp.PermissionOption{
		{OptionID: "a1", Kind: "allow_once"},
		{OptionID: "a2", Kind: "allow_always"},
	}
	if got := aiPermissionDefaultFocusIndex(optsAllowOnly); got != 0 {
		t.Fatalf("focus with allow only = %d, want 0", got)
	}
	if aiPermissionOptionIsSecondary("allow_once") || aiPermissionOptionIsSecondary("allow_always") {
		t.Fatal("allow options should not be secondary")
	}
	if !aiPermissionOptionIsSecondary("reject_once") || !aiPermissionOptionIsSecondary("reject_always") {
		t.Fatal("reject options should be secondary")
	}
}

func TestAIAddRefsDedup(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)

	root := t.TempDir()
	fileA := filepath.Join(root, "a.go")
	fileAUnClean := filepath.Join(root, ".", "a.go")
	fileB := filepath.Join(root, "b.go")

	w.aiAddRefs(
		agents.Ref{Kind: agents.RefFile, Path: fileA},
		agents.Ref{Kind: agents.RefFile, Path: fileAUnClean},
		agents.Ref{Kind: agents.RefSelection, Path: fileA, StartLine: 10, EndLine: 20, Text: "old"},
	)
	if !w.aiOpen || !w.ai.focusInput {
		t.Fatalf("aiAddRefs should open panel and request input focus: open=%v focus=%v", w.aiOpen, w.ai.focusInput)
	}
	if len(w.ai.refs) != 2 {
		t.Fatalf("len(refs) = %d, want 2 (%+v)", len(w.ai.refs), w.ai.refs)
	}

	// Same selection range updates text without duplicating; different range adds new entry.
	w.aiAddRefs(
		agents.Ref{Kind: agents.RefSelection, Path: fileA, StartLine: 10, EndLine: 20, Text: "updated"},
		agents.Ref{Kind: agents.RefSelection, Path: fileA, StartLine: 30, EndLine: 35, Text: "other"},
		agents.Ref{Kind: agents.RefDiff, Path: fileB, Text: "diff1"},
		agents.Ref{Kind: agents.RefDiff, Path: fileB, Text: "diff2"},
	)
	if len(w.ai.refs) != 4 {
		t.Fatalf("len(refs) = %d, want 4 (%+v)", len(w.ai.refs), w.ai.refs)
	}
	if w.ai.refs[1].Text != "updated" {
		t.Fatalf("duplicate RefSelection did not update text: got %q", w.ai.refs[1].Text)
	}
	if w.ai.refs[3].Text != "diff2" {
		t.Fatalf("duplicate RefDiff did not update text: got %q", w.ai.refs[3].Text)
	}
}

func TestAIChatHostOpenApplyAndShutdownNoDeadlock(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)

	// Synchronous updateFn simulates main-thread dispatch.
	w.updateFn = func(fn func()) { fn() }

	filePath := filepath.Join(t.TempDir(), "main.go")
	buf := editor.NewBuffer("line1\nline2\n")
	tab := &docTab{
		id:      1,
		path:    filePath,
		kind:    kindText,
		preview: true,
		st:      &editor.State{Buffer: buf},
	}
	w.tabs = []*docTab{tab}

	host := &aiChatHost{w: w, timeout: 2 * time.Second}

	// OpenDocument returns buffer text.
	got, ok := host.OpenDocument(filePath)
	if !ok || got != "line1\nline2\n" {
		t.Fatalf("OpenDocument = (%q, %v), want (%q, true)", got, ok, "line1\nline2\n")
	}
	if _, ok := host.OpenDocument(filepath.Join(t.TempDir(), "missing.go")); ok {
		t.Fatal("OpenDocument unexpectedly succeeded for unopened path")
	}

	// ApplyToOpenDocument replaces text as a single undoable edit without saving.
	handled, err := host.ApplyToOpenDocument(filePath, "line1\r\nchanged\r\n")
	if !handled || err != nil {
		t.Fatalf("ApplyToOpenDocument = (%v, %v), want (true, nil)", handled, err)
	}
	if buf.String() != "line1\nchanged\n" {
		t.Fatalf("buffer after apply = %q, want %q", buf.String(), "line1\nchanged\n")
	}
	if !buf.CanUndo() || tab.preview {
		t.Fatalf("expected undoable edit and pinned tab: canUndo=%v preview=%v", buf.CanUndo(), tab.preview)
	}
	buf.Undo()
	if buf.String() != "line1\nline2\n" {
		t.Fatalf("buffer after undo = %q, want original", buf.String())
	}

	// Read-only tab rejects edits.
	tab.st.ReadOnly = true
	if handled, err := host.ApplyToOpenDocument(filePath, "nope"); !handled || err == nil {
		t.Fatalf("read-only ApplyToOpenDocument = (%v, %v), want (true, error)", handled, err)
	}

	// Unblock in-flight Host call immediately when window closes (no deadlock).
	w2 := New(Options{SkipOnboarding: true})
	entered := make(chan struct{})
	w2.updateFn = func(fn func()) {
		// Simulate main thread having stopped pumping callbacks after close.
		close(entered)
	}
	host2 := &aiChatHost{w: w2, timeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, ok := host2.OpenDocument(filePath); ok {
			t.Errorf("OpenDocument after shutdown should return ok=false")
		}
	}()
	<-entered
	w2.shutdown()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Host.OpenDocument deadlocked after window shutdown")
	}

	// Calls made after shutdown return immediately without invoking updateFn.
	called := false
	w2.updateFn = func(fn func()) { called = true }
	if handled, err := host2.ApplyToOpenDocument(filePath, "x"); handled || err != nil || called {
		t.Fatalf("post-shutdown ApplyToOpenDocument = (%v, %v, called=%v), want (false, nil, false)", handled, err, called)
	}
}

func TestAICompactUnifiedDiffAndInlineDiff(t *testing.T) {
	oldText := "a\nb\nc\nd\ne\n"
	newText := "a\nb\nC\nd\ne\nf\n"
	lines := buildCompactUnifiedDiff(oldText, newText, 1)
	if len(lines) == 0 {
		t.Fatal("expected non-empty compact diff")
	}
	var hasMinus, hasPlus bool
	for _, l := range lines {
		if l.Kind == '-' && l.Text == "c" {
			hasMinus = true
		}
		if l.Kind == '+' && l.Text == "C" {
			hasPlus = true
		}
	}
	if !hasMinus || !hasPlus {
		t.Fatalf("compact diff missing expected changes: %+v", lines)
	}

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	file := filepath.Join(t.TempDir(), "sample.go")
	w.openInlineDiff(file, oldText, newText)
	tab := w.activeTab()
	if tab == nil || tab.kind != kindDiff || tab.diff == nil || tab.diff.mode != diffInline || tab.diff.st == nil {
		t.Fatalf("openInlineDiff failed to create diffInline tab: %+v", tab)
	}
	if tab.diff.st.Old.String() != oldText || tab.diff.st.New.String() != newText {
		t.Fatalf("inline diff buffers mismatch: old=%q new=%q", tab.diff.st.Old.String(), tab.diff.st.New.String())
	}
	// Re-opening same file updates buffers in place.
	w.openInlineDiff(file, "x\n", "y\n")
	if len(w.tabs) != 1 || tab.diff.st.Old.String() != "x\n" || tab.diff.st.New.String() != "y\n" {
		t.Fatalf("reopening inline diff did not update existing tab: tabs=%d old=%q new=%q",
			len(w.tabs), tab.diff.st.Old.String(), tab.diff.st.New.String())
	}
}

func TestAIEventAgentExitedPreservesTranscript(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.info = agents.ChatInfo{ID: "chat-1", AgentID: "agy", SessionID: "s1"}
	chat.status = aiChatRunning
	chat.transcript.AddUser([]acp.ContentBlock{acp.TextBlock("hello")})
	chat.transcript.Begin()
	w.ai.chat = chat

	w.handleAIEvent(agents.EventAgentExited{AgentID: "agy", Err: errors.New("boom")})
	if chat.status != aiChatDisconnected {
		t.Fatalf("status after exit = %v, want disconnected", chat.status)
	}
	if chat.transcript.Running {
		t.Fatal("expected transcript.Running to be false after exit")
	}
	if len(chat.transcript.Entries) != 1 || chat.transcript.Entries[0].Text != "hello" {
		t.Fatalf("transcript entries should remain readable after exit: %+v", chat.transcript.Entries)
	}
}

func TestAIAutoScrollTracking(t *testing.T) {
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})

	// Content grows while running: autoScroll stays true and pins to bottom.
	chat.scroll.Y = 0
	chat.scroll.MaxY = 200
	if !chat.updateAutoScroll(1, true) || !chat.autoScroll {
		t.Fatalf("expected pin on initial growth: autoScroll=%v", chat.autoScroll)
	}
	// Layout clamps Y to 200; next frame content grows further to 380 before Y moves.
	chat.scroll.Y = 200
	chat.scroll.MaxY = 380
	if !chat.updateAutoScroll(1, true) || !chat.autoScroll {
		t.Fatalf("content growth must not disable autoScroll: autoScroll=%v", chat.autoScroll)
	}
	// Layout catches up to 380.
	chat.scroll.Y = 380
	chat.scroll.MaxY = 380
	if chat.updateAutoScroll(1, true) {
		t.Fatal("steady state without rev or height change should not re-pin")
	}
	// User scrolls up to 220 -> disables autoScroll.
	chat.scroll.Y = 220
	if chat.updateAutoScroll(2, true) || chat.autoScroll {
		t.Fatalf("upward scroll must disable autoScroll: autoScroll=%v", chat.autoScroll)
	}
	// User scrolls back down near bottom -> re-enables autoScroll.
	chat.scroll.Y = 370
	_ = chat.updateAutoScroll(2, false)
	if !chat.autoScroll {
		t.Fatal("scrolling back near bottom should re-enable autoScroll")
	}
}

func TestAIThoughtLevelBarsMapping(t *testing.T) {
	cases := []struct {
		in       string
		wantBars int
		wantOK   bool
	}{
		{"off", 0, true},
		{"OFF", 0, true},
		{"none", 0, true},
		{" None ", 0, true},
		{"minimal", 1, true},
		{"MINIMAL", 1, true},
		{"low", 1, true},
		{"Low", 1, true},
		{"medium", 2, true},
		{"MEDIUM", 2, true},
		{"high", 3, true},
		{"High", 3, true},
		{"xhigh", 4, true},
		{"XHigh", 4, true},
		{"max", 4, true},
		{"MAX", 4, true},
		{"", 0, false},
		{"auto", 0, false},
		{"default", 0, false},
		{"custom-level", 0, false},
	}
	for _, tc := range cases {
		bars, ok := aiThoughtLevelBars(tc.in)
		if bars != tc.wantBars || ok != tc.wantOK {
			t.Errorf("aiThoughtLevelBars(%q) = (%d, %v), want (%d, %v)", tc.in, bars, ok, tc.wantBars, tc.wantOK)
		}
	}
}

func TestAIFullAccessModeDetection(t *testing.T) {
	cases := []struct {
		value string
		name  string
		want  bool
	}{
		{"bypassPermissions", "Bypass Permissions", true},
		{"bypass_permissions", "Bypass", true},
		{"full-access", "Full Access", true},
		{"danger-full-access", "Danger Full Access", true},
		{"yolo", "YOLO", true},
		{"custom-id", "YOLO Mode", true},
		{"dangerously-skip-permissions", "Skip", true},
		{"dangerouslySkipPermissions", "", true},
		{"full", "Full", true},
		{"ask", "Ask", false},
		{"default", "Default", false},
		{"acceptEdits", "Accept Edits", false},
		{"plan", "Plan", false},
		{"workspace-write", "Workspace Write", false},
		{"read-only", "Read Only", false},
		{"helpful", "Helpful Mode", false},
		{"", "", false},
	}
	for _, tc := range cases {
		if got := isFullAccessAIMode(tc.value, tc.name); got != tc.want {
			t.Errorf("isFullAccessAIMode(%q, %q) = %v, want %v", tc.value, tc.name, got, tc.want)
		}
	}
}

func TestAIPermissionOptionLabelsPartitionAndFocus(t *testing.T) {
	opts := []acp.PermissionOption{
		{OptionID: "r2", Name: "Deny Forever", Kind: "reject_always"},
		{OptionID: "a1", Name: "Permit", Kind: "allow_once"},
		{OptionID: "r1", Name: "Deny", Kind: "reject_once"},
		{OptionID: "a2", Name: "Always Permit", Kind: "allow_always"},
		{OptionID: "u1", Name: "Custom Action", Kind: "custom_kind"},
		{OptionID: "u2", Name: "", Kind: "other_kind"},
	}

	// Localized labels by ACP kind, falling back to agent name or OptionID.
	wantLabels := map[string]string{
		"a1": locales.AiPermAllowOnce(),
		"a2": locales.AiPermAllowAlways(),
		"r1": locales.AiPermRejectOnce(),
		"r2": locales.AiPermRejectAlways(),
		"u1": "Custom Action",
		"u2": "u2",
	}
	for _, opt := range opts {
		if got := aiPermissionOptionLabel(opt); got != wantLabels[opt.OptionID] {
			t.Errorf("aiPermissionOptionLabel(%+v) = %q, want %q", opt, got, wantLabels[opt.OptionID])
		}
	}

	// Allow options grouped on the left, reject options on the right, preserving relative order.
	allow, reject := aiPartitionPermissionOptions(opts)
	if len(allow) != 4 || allow[0].OptionID != "a1" || allow[1].OptionID != "a2" || allow[2].OptionID != "u1" || allow[3].OptionID != "u2" {
		t.Fatalf("allow partition = %+v, want [a1 a2 u1 u2]", allow)
	}
	if len(reject) != 2 || reject[0].OptionID != "r2" || reject[1].OptionID != "r1" {
		t.Fatalf("reject partition = %+v, want [r2 r1]", reject)
	}

	// Default focus picks reject_once over reject_always, else first reject, else first allow.
	if got := aiApprovalDefaultFocusOptionID(allow, reject); got != "r1" {
		t.Fatalf("default focus with reject_once = %q, want r1", got)
	}
	if got := aiApprovalDefaultFocusOptionID(allow, reject[:1]); got != "r2" {
		t.Fatalf("default focus with reject_always only = %q, want r2", got)
	}
	if got := aiApprovalDefaultFocusOptionID(allow, nil); got != "a1" {
		t.Fatalf("default focus with allow only = %q, want a1", got)
	}
	if got := aiApprovalDefaultFocusOptionID(nil, nil); got != "" {
		t.Fatalf("default focus empty = %q, want empty", got)
	}
}

func TestAIOptimisticOptionUpdateAndRollback(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)

	updates := make(chan func(), 4)
	w.updateFn = func(fn func()) { updates <- fn }
	pumpUpdate := func() {
		t.Helper()
		select {
		case fn := <-updates:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for main-thread update")
		}
	}

	initialOpts := []acp.ConfigOption{
		{
			ID: "model", Category: "model", Type: "select", CurrentValue: "m1",
			Options: []acp.ConfigSelectOption{{Value: "m1", Name: "M1"}, {Value: "m2", Name: "M2"}},
		},
		{
			ID: "thought", Category: "thought_level", Type: "select", CurrentValue: "low",
			Options: []acp.ConfigSelectOption{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}},
		},
	}

	w.set.AIAgents["agy"] = settings.AIAgent{Command: []string{"agy"}}
	w.applied = cloneSettings(w.set)
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.info = agents.ChatInfo{ID: "chat-1", AgentID: "agy", SessionID: "s1"}
	chat.status = aiChatReady
	chat.transcript.SetOptions(initialOpts)
	w.ai.chat = chat

	// 1. Success path: optimistic update applies immediately, then is confirmed and saved as the agent default.
	w.ai.setOptionFn = func(_ context.Context, _ agents.ChatID, optID, val string) ([]acp.ConfigOption, error) {
		updated, _, _ := setAIOptionCurrent(initialOpts, optID, val)
		return updated, nil
	}

	w.aiSetOption("model", "m2")
	if got := aiOptionCurrentValue(chat.transcript.Options[0]); got != "m2" {
		t.Fatalf("optimistic model value = %q, want m2 immediately", got)
	}
	if defs := w.set.AIAgents["agy"].Options; defs["model"] != "" {
		t.Fatalf("default saved before confirmation: %+v", defs)
	}
	pumpUpdate()
	if got := aiOptionCurrentValue(chat.transcript.Options[0]); got != "m2" {
		t.Fatalf("confirmed model value = %q, want m2", got)
	}
	if defs := w.set.AIAgents["agy"].Options; defs["model"] != "m2" {
		t.Fatalf("saved defaults = %+v, want model=m2", defs)
	}
	if len(w.toasts) != 0 {
		t.Fatalf("unexpected toasts on success: %+v", w.toasts)
	}

	// 2. Failure path: optimistic update rolls back to previous value, saves nothing, and shows toast.
	w.ai.setOptionFn = func(_ context.Context, _ agents.ChatID, _, _ string) ([]acp.ConfigOption, error) {
		return nil, errors.New("rejected by agent")
	}
	w.aiSetOption("thought", "high")
	if got := aiOptionCurrentValue(chat.transcript.Options[1]); got != "high" {
		t.Fatalf("optimistic thought value = %q, want high", got)
	}
	pumpUpdate()
	if got := aiOptionCurrentValue(chat.transcript.Options[1]); got != "low" {
		t.Fatalf("rolled back thought value = %q, want low", got)
	}
	if defs := w.set.AIAgents["agy"].Options; defs["thought"] != "" {
		t.Fatalf("failed option should not be saved as default, got %+v", defs)
	}
	if len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.AiSetOptionFailed("rejected by agent") {
		t.Fatalf("expected failure toast, got %+v", w.toasts)
	}

	// 3. Superseded request: older failure must NOT roll back a newer choice on the same optionID.
	chat.transcript.SetOptions(initialOpts)
	seq1, prev1, ok := chat.beginOptionChange("model", "m2")
	if !ok || prev1 != "m1" {
		t.Fatalf("beginOptionChange #1 = (%d, %q, %v)", seq1, prev1, ok)
	}
	seq2, _, ok := chat.beginOptionChange("model", "m1")
	if !ok || seq2 <= seq1 {
		t.Fatalf("beginOptionChange #2 = (%d, %v)", seq2, ok)
	}
	if applied := chat.finishOptionError("model", seq1, "m2", prev1); applied {
		t.Fatal("stale seq1 failure must be ignored after seq2")
	}
	if got := aiOptionCurrentValue(chat.transcript.Options[0]); got != "m1" {
		t.Fatalf("model after ignored stale error = %q, want m1", got)
	}
}

func TestAIAgentOptionDefaultsInSettings(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	detectGen := w.aiAgents.gen

	// A preset without an entry gets one holding only its option defaults,
	// which is not a launch override and starts no detection.
	w.saveAIAgentOption(settings.AIAgentCodex, "model", "m2")
	if got := w.set.AIAgents[settings.AIAgentCodex]; got.Options["model"] != "m2" || !aiEmptyAgentEntry(got) {
		t.Fatalf("codex entry = %+v", got)
	}
	if !reflect.DeepEqual(w.set, w.applied) || w.aiAgents.gen != detectGen {
		t.Fatalf("option default changed applied settings or started detection (gen %d -> %d)", detectGen, w.aiAgents.gen)
	}
	// Unknown custom agents have no entry to save into.
	w.saveAIAgentOption("not-configured", "model", "m2")
	if _, ok := w.set.AIAgents["not-configured"]; ok {
		t.Fatal("saved options for an unconfigured custom agent")
	}

	// Editing launch settings keeps option defaults; reset keeps them too.
	w.saveAIAgent(settings.AIAgentCodex, settings.AIAgent{Disabled: true, Options: w.set.AIAgents[settings.AIAgentCodex].Clone().Options})
	w.resetAIAgent(settings.AIAgentCodex)
	if got := w.set.AIAgents[settings.AIAgentCodex]; got.Disabled || got.Options["model"] != "m2" {
		t.Fatalf("reset codex entry = %+v, want options kept", got)
	}

	a := map[string]settings.AIAgent{"codex": {Options: map[string]string{"model": "m1"}}, "my": {Command: []string{"x"}}}
	b := map[string]settings.AIAgent{"my": {Command: []string{"x"}, Options: map[string]string{"mode": "auto"}}}
	if !aiAgentLaunchesEqual(a, b) {
		t.Fatal("option-only differences should not count as launch changes")
	}
	b["codex"] = settings.AIAgent{Disabled: true}
	if aiAgentLaunchesEqual(a, b) {
		t.Fatal("disabling a preset is a launch change")
	}
}

func TestAIAgentOptionDefaultsDecisionOnNewSession(t *testing.T) {
	sessionOpts := []acp.ConfigOption{
		{
			ID: "model", Category: "model", Type: "select", CurrentValue: "m1",
			Options: []acp.ConfigSelectOption{{Value: "m1", Name: "M1"}, {Value: "m2", Name: "M2"}},
		},
		{
			ID: "thought", Category: "thought_level", Type: "select", CurrentValue: "high",
			Options: []acp.ConfigSelectOption{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}},
		},
		{
			ID: "mode", Category: "mode", Type: "select", CurrentValue: "ask",
			Options: []acp.ConfigSelectOption{{Value: "ask", Name: "Ask"}, {Value: "code", Name: "Code"}},
		},
		{
			ID: "bool_opt", Category: "other", Type: "boolean", CurrentValue: true,
		},
	}

	defaults := map[string]string{
		"model":    "m2",          // differs and offered -> apply
		"thought":  "high",        // already current -> skip
		"mode":     "not-offered", // no longer offered -> skip
		"unknown":  "x",           // option not present -> skip
		"bool_opt": "false",       // non-select -> skip
	}
	updates := aiOptionsToApplyOnOpen(sessionOpts, defaults)
	if len(updates) != 1 || updates[0].OptionID != "model" || updates[0].Value != "m2" {
		t.Fatalf("aiOptionsToApplyOnOpen = %+v, want [{model m2}]", updates)
	}

	// Verify aiFinishOpen applies remembered defaults on new sessions (applyDefaults=true)
	// and skips them on resumed sessions (applyDefaults=false).
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	called := make(chan aiOptionUpdate, 4)
	uiQueue := make(chan func(), 4)
	w.updateFn = func(fn func()) { uiQueue <- fn }
	w.ai.setOptionFn = func(_ context.Context, _ agents.ChatID, optID, val string) ([]acp.ConfigOption, error) {
		called <- aiOptionUpdate{OptionID: optID, Value: val}
		updated, _, _ := setAIOptionCurrent(sessionOpts, optID, val)
		return updated, nil
	}
	w.set.AIAgents["agy"] = settings.AIAgent{Command: []string{"agy"}, Options: map[string]string{"model": "m2"}}

	// Resumed session: applyDefaults=false -> SetOption is NOT called.
	resumed := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	resumed.applyDefaults = false
	w.ai.chat = resumed
	w.aiFinishOpen(resumed, agents.ChatInfo{ID: "c-resume", AgentID: "agy", Options: sessionOpts}, nil)
	if got := aiOptionCurrentValue(resumed.transcript.Options[0]); got != "m1" {
		t.Fatalf("resumed session model = %q, want m1 unchanged", got)
	}
	select {
	case u := <-called:
		t.Fatalf("resumed session unexpectedly called SetOption: %+v", u)
	default:
	}

	// New session: applyDefaults=true -> SetOption IS called and applied optimistically.
	fresh := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	fresh.applyDefaults = true
	w.ai.chat = fresh
	w.aiFinishOpen(fresh, agents.ChatInfo{ID: "c-new", AgentID: "agy", Options: sessionOpts}, nil)
	if got := aiOptionCurrentValue(fresh.transcript.Options[0]); got != "m2" {
		t.Fatalf("new session optimistic model = %q, want m2", got)
	}
	select {
	case u := <-called:
		if u.OptionID != "model" || u.Value != "m2" {
			t.Fatalf("new session SetOption = %+v, want {model m2}", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for new session default SetOption")
	}
	select {
	case fn := <-uiQueue:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for new session default SetOption reconciliation")
	}
	if got := aiOptionCurrentValue(fresh.transcript.Options[0]); got != "m2" {
		t.Fatalf("new session confirmed model = %q, want m2", got)
	}
}

func TestAIWorkingIndicatorAndQuietWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.status = aiChatReady

	// Idle turn -> not working.
	if working, wait := chat.workingIndicator(t0); working || wait != 0 {
		t.Fatalf("idle = (%v, %v), want (false, 0)", working, wait)
	}

	// Running with no entries or only user entry -> immediately working.
	chat.status = aiChatRunning
	chat.transcript.Begin()
	chat.transcript.AddUser([]acp.ContentBlock{acp.TextBlock("hi")})
	if working, wait := chat.workingIndicator(t0); !working || wait != 0 {
		t.Fatalf("after user entry = (%v, %v), want (true, 0)", working, wait)
	}

	// Tool call or thought at end -> working.
	chat.transcript.Apply(acp.UpdateToolCall{ToolCallID: "t1", Title: "Read", Kind: "read", Status: "in_progress"})
	if working, wait := chat.workingIndicator(t0); !working || wait != 0 {
		t.Fatalf("during tool call = (%v, %v), want (true, 0)", working, wait)
	}

	// Whitespace-only agent chunk -> still working.
	chat.transcript.Apply(acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock("  \n")})
	if working, wait := chat.workingIndicator(t0); !working || wait != 0 {
		t.Fatalf("blank agent chunk = (%v, %v), want (true, 0)", working, wait)
	}

	// Non-empty streaming agent text -> not working yet, requests recheck at 800ms.
	chat.transcript.Apply(acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock("Hello")})
	if working, wait := chat.workingIndicator(t0); working || wait != aiWorkingQuietDelay {
		t.Fatalf("fresh text at t0 = (%v, %v), want (false, %v)", working, wait, aiWorkingQuietDelay)
	}

	// 500ms later without new text -> still waiting for remaining 300ms.
	if working, wait := chat.workingIndicator(t0.Add(500 * time.Millisecond)); working || wait != 300*time.Millisecond {
		t.Fatalf("at t0+500ms = (%v, %v), want (false, 300ms)", working, wait)
	}

	// New text arrives at t0+600ms -> resets 800ms quiet timer.
	chat.transcript.Apply(acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock(" world")})
	if working, wait := chat.workingIndicator(t0.Add(600 * time.Millisecond)); working || wait != aiWorkingQuietDelay {
		t.Fatalf("after growth at t0+600ms = (%v, %v), want (false, %v)", working, wait, aiWorkingQuietDelay)
	}

	// 800ms quiet after last growth (t0+1400ms) -> working again.
	if working, wait := chat.workingIndicator(t0.Add(1400 * time.Millisecond)); !working || wait != 0 {
		t.Fatalf("after 800ms quiet = (%v, %v), want (true, 0)", working, wait)
	}
}

func TestAIComposerChipWidthDegradation(t *testing.T) {
	if got := composerFit(0); got != aiFitFull {
		t.Fatalf("composerFit(0) = %v, want aiFitFull", got)
	}
	if got := composerFit(theme.AIComposerFullWidth); got != aiFitFull {
		t.Fatalf("composerFit(full) = %v, want aiFitFull", got)
	}
	if got := composerFit(theme.AIPanelWidth); got != aiFitCompact {
		t.Fatalf("composerFit(380) = %v, want aiFitCompact", got)
	}
	if got := composerFit(340); got != aiFitShort {
		t.Fatalf("composerFit(340) = %v, want aiFitShort", got)
	}
	if got := composerFit(theme.AIPanelMin); got != aiFitIcons {
		t.Fatalf("composerFit(300) = %v, want aiFitIcons", got)
	}

	baseMode := aiChip{Label: "Ask", Tip: locales.AiOptionMode()}
	baseModel := aiChip{Label: "Gemini 2.5 Pro", Tip: locales.AiOptionModel()}
	baseThought := aiChip{Label: "High", Tip: locales.AiOptionThoughtLevel()}

	// Full: all three show labels.
	if baseMode.fit(aiFitFull, aiChipMode).Bare || baseModel.fit(aiFitFull, aiChipModel).Bare || baseThought.fit(aiFitFull, aiChipThought).Bare {
		t.Fatal("aiFitFull should keep all chip labels visible")
	}
	// Compact (380px): thought degrades to bare first; mode & model keep labels.
	if baseMode.fit(aiFitCompact, aiChipMode).Bare || baseModel.fit(aiFitCompact, aiChipModel).Bare {
		t.Fatal("aiFitCompact should keep mode and model labels visible")
	}
	tc := baseThought.fit(aiFitCompact, aiChipThought)
	if !tc.Bare || tc.Tip != locales.AiChipValue(locales.AiOptionThoughtLevel(), "High") {
		t.Fatalf("aiFitCompact thought = %+v, want bare with combined tooltip", tc)
	}
	// Short: mode & thought bare; model keeps shortened label.
	if !baseMode.fit(aiFitShort, aiChipMode).Bare || baseModel.fit(aiFitShort, aiChipModel).Bare || !baseThought.fit(aiFitShort, aiChipThought).Bare {
		t.Fatal("aiFitShort should keep only model label visible")
	}
	// Icons (300px): all three bare with combined tooltips.
	for role, ch := range map[aiChipRole]aiChip{aiChipMode: baseMode, aiChipModel: baseModel, aiChipThought: baseThought} {
		got := ch.fit(aiFitIcons, role)
		if !got.Bare || got.Tip != locales.AiChipValue(ch.Tip, ch.Label) {
			t.Errorf("aiFitIcons role=%v -> %+v, want bare with value in tooltip", role, got)
		}
	}
}

func TestAIToolStatusDiffFilterRawInputRefsAndTurnErrors(t *testing.T) {
	// Waiting approval takes warning tone precedence over any underlying status.
	label, tone := aiToolStatusPresentation("in_progress", true)
	if label != locales.AiToolWaitingApproval() || tone != aiToneWarning {
		t.Fatalf("waiting approval = (%q, %v), want (%q, warning)", label, tone, locales.AiToolWaitingApproval())
	}
	if l, tn := aiToolStatusPresentation("cancelled", false); l != locales.AiToolCancelled() || tn != aiToneMuted {
		t.Fatalf("cancelled = (%q, %v), want (%q, muted)", l, tn, locales.AiToolCancelled())
	}

	// Only-changes filter omits context lines while keeping hunk header and +/- lines.
	diffLines := buildCompactUnifiedDiff("a\nb\nc\nd\n", "a\nb\nC\nd\n", 2)
	filtered := filterAIDiffOnlyChanges(diffLines)
	if len(filtered) == 0 {
		t.Fatal("expected non-empty filtered diff")
	}
	for _, l := range filtered {
		if l.Kind == ' ' {
			t.Fatalf("context line leaked into only-changes diff: %+v", filtered)
		}
	}

	// RawInput extraction.
	raw := json.RawMessage(`{"command":"go test ./...","file_path":"main.go","reason":"Verify build"}`)
	cmd, p, reason := aiApprovalRawInputSummary(raw)
	if cmd != "go test ./..." || p != "main.go" || reason != "Verify build" {
		t.Fatalf("aiApprovalRawInputSummary = (%q, %q, %q)", cmd, p, reason)
	}

	// Workspace ref partitioning rejects outside paths.
	root := t.TempDir()
	outside := t.TempDir()
	refs, outsideCount := aiPartitionWorkspaceRefs(
		[]string{root, filepath.Join(root, "pkg"), outside},
		[]string{filepath.Join(root, "main.go"), filepath.Join(outside, "secret.txt")},
		root,
	)
	if outsideCount != 2 {
		t.Fatalf("outsideCount = %d, want 2", outsideCount)
	}
	if len(refs) != 3 || refs[0].Kind != agents.RefProject || refs[1].Kind != agents.RefDir || refs[2].Kind != agents.RefFile {
		t.Fatalf("partitioned refs = %+v", refs)
	}

	// Turn error banners: only the last error at the end of transcript is retryable; dismiss works.
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.transcript.AddUser([]acp.ContentBlock{acp.TextBlock("q1")})
	chat.addTurnError("err1", []acp.ContentBlock{acp.TextBlock("q1")})
	if !chat.isRetryableTurnError(0) {
		t.Fatal("expected single error at end of transcript to be retryable")
	}
	chat.transcript.AddUser([]acp.ContentBlock{acp.TextBlock("q2")})
	if chat.isRetryableTurnError(0) {
		t.Fatal("error before newer transcript entry must not be retryable")
	}
	chat.addTurnError("err2", []acp.ContentBlock{acp.TextBlock("q2")})
	if chat.isRetryableTurnError(0) || !chat.isRetryableTurnError(1) {
		t.Fatalf("retryable flags = (%v, %v), want (false, true)", chat.isRetryableTurnError(0), chat.isRetryableTurnError(1))
	}
	chat.dismissTurnError(chat.turnErrors[0].id)
	if len(chat.turnErrors) != 1 || chat.turnErrors[0].message != "err2" {
		t.Fatalf("turnErrors after dismiss = %+v", chat.turnErrors)
	}

	// Recent chat filtering excludes current session and caps at 3.
	recent := filterAIRecentItems([]aiHistoryItem{
		{SessionID: "cur", Current: true},
		{SessionID: "s1"},
		{SessionID: "s2"},
		{SessionID: "s3"},
		{SessionID: "s4"},
	}, "cur", aiRecentChatLimit)
	if len(recent) != 3 || recent[0].SessionID != "s1" || recent[2].SessionID != "s3" {
		t.Fatalf("filterAIRecentItems = %+v, want [s1 s2 s3]", recent)
	}
}
