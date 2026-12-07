package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/idemcp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func newTrustedAIContextWorkbench(t *testing.T, root string) *Workbench {
	t.Helper()
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.ws = ws
	w.set.AIEnabled = true
	w.set.AIIncludeEditorContext = true
	w.trust.ctx = context.Background()
	w.aiAgents.started = true
	w.aiAgents.loaded = true
	w.aiAgents.agents = []agents.Agent{{ID: "agy", Name: "Antigravity", Status: agents.Ready}}
	return w
}

func TestAIEditorContextSelectionCursorTabsAndToggles(t *testing.T) {
	root := t.TempDir()
	w := newTrustedAIContextWorkbench(t, root)
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.info = agents.ChatInfo{ID: "chat-1", AgentID: "agy", SessionID: "s1"}
	chat.status = aiChatReady
	w.ai.chat = chat

	fileA := filepath.Join(root, "pkg", "foo.go")
	fileB := filepath.Join(root, "bar.go")
	tabA := makeEditorTab(1, fileA, "line1\nline2\nline3\nline4\n")
	tabB := makeEditorTab(2, fileB, "alpha\nbeta\ngamma\n")
	tabB.group = 1
	w.tabs = []*docTab{tabA, tabB}
	w.splitOpen = true
	w.activeGroup = 0
	w.groupActive = [2]int{tabA.id, tabB.id}
	w.active = tabA.id

	// 1. No selection -> composer shows active file; local send skips implicit prompt injection (delivered via IDE MCP tools).
	tabA.st.GoTo(editor.Pos{Line: 2, Col: 1})
	ref, excluded, ok := w.aiComposerImplicitContext()
	if !ok || excluded || ref.Kind != agents.RefFile || !ref.Implicit || ref.Path != filepath.Clean(fileA) || ref.StartLine != 3 || ref.Text != "" {
		t.Fatalf("composer no-selection ref = (%+v, excluded=%v, ok=%v), want implicit RefFile line 3", ref, excluded, ok)
	}
	if sendRef, ok := w.aiSendImplicitRef(chat, nil); ok {
		t.Fatalf("local workspace should deliver editor context via MCP tools instead of implicit send ref, got %+v", sendRef)
	}

	// 2. Non-empty selection -> composer lightweight ref shows selection lines without slicing buffer text.
	start := len("line1\n")
	end := len("line1\nline2\nline3\n")
	tabA.st.Select(start, end)
	compRef, excluded, ok := w.aiComposerImplicitContext()
	if !ok || excluded || compRef.Kind != agents.RefSelection || !compRef.Implicit || compRef.StartLine != 2 || compRef.EndLine != 3 || compRef.Text != "" {
		t.Fatalf("composer selection ref = (%+v, excluded=%v, ok=%v), want lightweight lines 2-3", compRef, excluded, ok)
	}
	if sendSel, ok := w.aiSendImplicitRef(chat, nil); ok {
		t.Fatalf("local workspace should not inject implicit selection ref on send, got %+v", sendSel)
	}

	// 3. Follows active group tab (group 1).
	w.setActiveGroup(1)
	tabB.st.GoTo(editor.Pos{Line: 1, Col: 0})
	refB, _, ok := w.aiComposerImplicitContext()
	if !ok || refB.Kind != agents.RefFile || refB.Path != filepath.Clean(fileB) || refB.StartLine != 2 {
		t.Fatalf("group 1 ref = (%+v, ok=%v), want bar.go line 2", refB, ok)
	}

	// 4. Non-text tabs and untitled tabs produce no implicit context.
	nonTextTabs := []*docTab{
		{id: 10, group: 0, path: filepath.Join(root, "a.png"), kind: kindImage},
		{id: 11, group: 0, path: filepath.Join(root, "a.mp4"), kind: kindVideo},
		{id: 12, group: 0, path: filepath.Join(root, "a.mp3"), kind: kindAudio},
		{id: 13, group: 0, path: fileA, kind: kindDiff},
		{id: 14, group: 0, path: settingsPagePath, kind: kindSettings},
		{id: 15, group: 0, path: "", untitled: 1, kind: kindText, st: &editor.State{Buffer: editor.NewBuffer("draft")}},
		{id: 16, group: 0, path: fileA, kind: kindText, st: &editor.State{}},
	}
	w.splitOpen = false
	w.activeGroup = 0
	for _, nt := range nonTextTabs {
		w.tabs = []*docTab{nt}
		w.groupActive = [2]int{nt.id, 0}
		w.active = nt.id
		if r, _, ok := w.aiComposerImplicitContext(); ok {
			t.Fatalf("expected no implicit context for tab kind=%v path=%q untitled=%d, got %+v", nt.kind, nt.path, nt.untitled, r)
		}
		if r, ok := w.aiSendImplicitRef(chat, nil); ok {
			t.Fatalf("expected no send implicit context for tab kind=%v, got %+v", nt.kind, r)
		}
	}

	// Restore valid text tab for toggle & setting checks.
	w.tabs = []*docTab{tabA}
	w.groupActive = [2]int{tabA.id, 0}
	w.active = tabA.id

	// 5. Session toggle keeps chip visible (excluded=true) while skipping send, without writing settings.
	w.aiToggleSessionEditorContext()
	if !chat.excludeEditorContext || !w.set.AIIncludeEditorContext {
		t.Fatalf("session toggle state=(%v) setting=(%v), want excluded=true and setting untouched", chat.excludeEditorContext, w.set.AIIncludeEditorContext)
	}
	compRef, excluded, ok = w.aiComposerImplicitContext()
	if !ok || !excluded || compRef.Path != filepath.Clean(fileA) {
		t.Fatalf("when session excluded, composer chip should stay visible as dimmed: ref=%+v excluded=%v ok=%v", compRef, excluded, ok)
	}
	if _, ok := w.aiSendImplicitRef(chat, nil); ok {
		t.Fatal("when session excluded, aiSendImplicitRef must return ok=false")
	}

	// Starting a new chat resets the session toggle back to included.
	w.aiNewChat()
	if w.ai.chat == nil || w.ai.chat.excludeEditorContext {
		t.Fatalf("new chat should reset session excludeEditorContext: chat=%+v", w.ai.chat)
	}

	// 6. Setting ai.includeEditorContext=false suppresses both composer chip and send ref.
	w.set.AIIncludeEditorContext = false
	if _, _, ok := w.aiComposerImplicitContext(); ok {
		t.Fatal("expected no composer implicit context when setting is false")
	}
	if _, ok := w.aiSendImplicitRef(w.ai.chat, nil); ok {
		t.Fatal("expected no send implicit context when setting is false")
	}

	// 7. Unconnected / untrusted / AI-disabled suppresses implicit context.
	w.set.AIIncludeEditorContext = true
	w.trust.ctx = nil
	if _, _, ok := w.aiComposerImplicitContext(); ok {
		t.Fatal("expected no composer implicit context when workspace is untrusted")
	}
	w.trust.ctx = context.Background()
	w.set.AIEnabled = false
	if _, _, ok := w.aiComposerImplicitContext(); ok {
		t.Fatal("expected no composer implicit context when AIEnabled is false")
	}
}

func TestAIEditorContextDedupAndPin(t *testing.T) {
	root := t.TempDir()
	w := newTrustedAIContextWorkbench(t, root)
	w.ai.chat = newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	w.ai.chat.status = aiChatReady

	fileA := filepath.Join(root, "main.go")
	fileB := filepath.Join(root, "other.go")
	tabA := makeEditorTab(1, fileA, "one\ntwo\nthree\nfour\n")
	tabB := makeEditorTab(2, fileB, "b1\nb2\n")
	w.tabs = []*docTab{tabA, tabB}
	w.groupActive[0] = tabA.id
	w.active = tabA.id

	// Explicit RefFile suppresses implicit RefFile for the same file.
	tabA.st.GoTo(editor.Pos{Line: 1, Col: 0})
	w.ai.refs = []agents.Ref{{Kind: agents.RefFile, Path: fileA}}
	if _, _, ok := w.aiComposerImplicitContext(); ok {
		t.Fatal("explicit RefFile should suppress implicit RefFile for same file")
	}
	if _, ok := w.aiSendImplicitRef(w.ai.chat, w.ai.refs); ok {
		t.Fatal("explicit RefFile should suppress send implicit RefFile for same file")
	}

	// Explicit RefFile does NOT suppress an active RefSelection on the same file.
	tabA.st.Select(len("one\n"), len("one\ntwo\nthree\n"))
	refSel, _, ok := w.aiComposerImplicitContext()
	if !ok || refSel.Kind != agents.RefSelection || refSel.StartLine != 2 || refSel.EndLine != 3 {
		t.Fatalf("explicit RefFile should not suppress implicit RefSelection: ref=%+v ok=%v", refSel, ok)
	}

	// Explicit RefSelection with different range does not suppress; same file+range suppresses.
	w.ai.refs = []agents.Ref{{Kind: agents.RefSelection, Path: fileA, StartLine: 1, EndLine: 1, Text: "one"}}
	if _, _, ok := w.aiComposerImplicitContext(); !ok {
		t.Fatal("different line range selection should not suppress implicit selection")
	}
	w.ai.refs = []agents.Ref{{Kind: agents.RefSelection, Path: fileA, StartLine: 2, EndLine: 3, Text: "two\nthree\n"}}
	if _, _, ok := w.aiComposerImplicitContext(); ok {
		t.Fatal("matching file and line range RefSelection should suppress implicit selection")
	}

	// Explicit RefDiff does not suppress implicit RefFile/RefSelection.
	w.ai.refs = []agents.Ref{{Kind: agents.RefDiff, Path: fileA, Text: "@@ ..."}}
	if _, _, ok := w.aiComposerImplicitContext(); !ok {
		t.Fatal("explicit RefDiff should not suppress implicit selection")
	}

	// Pinning promotes implicit selection into explicit ref (Implicit=false with full Text),
	// immediately hides duplicate implicit chip, and persists across tab switches.
	w.ai.refs = nil
	w.aiPinImplicitEditorContext()
	if len(w.ai.refs) != 1 {
		t.Fatalf("after pin len(refs) = %d, want 1", len(w.ai.refs))
	}
	pinned := w.ai.refs[0]
	if pinned.Kind != agents.RefSelection || pinned.Implicit || pinned.StartLine != 2 || pinned.EndLine != 3 || pinned.Text != "two\nthree\n" {
		t.Fatalf("pinned ref = %+v, want explicit RefSelection lines 2-3 with full text", pinned)
	}
	if _, _, ok := w.aiComposerImplicitContext(); ok {
		t.Fatal("implicit chip should hide immediately after pinning")
	}

	// Switching to tabB keeps pinned tabA ref in w.ai.refs and updates implicit chip to tabB.
	w.groupActive[0] = tabB.id
	w.active = tabB.id
	if len(w.ai.refs) != 1 || w.ai.refs[0].Path != filepath.Clean(fileA) {
		t.Fatalf("pinned ref changed on tab switch: %+v", w.ai.refs)
	}
	impB, _, ok := w.aiComposerImplicitContext()
	if !ok || impB.Kind != agents.RefFile || impB.Path != filepath.Clean(fileB) || !impB.Implicit {
		t.Fatalf("implicit chip after tab switch = (%+v, ok=%v), want implicit fileB", impB, ok)
	}
}

func TestAISendImplicitContextAndPresetExclusion(t *testing.T) {
	root := t.TempDir()
	w := newTrustedAIContextWorkbench(t, root)

	updates := make(chan func(), 16)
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

	var sentBatches [][]acp.ContentBlock
	promptDone := make(chan struct{}, 8)
	w.ai.promptFn = func(_ context.Context, _ agents.ChatID, blocks []acp.ContentBlock) (acp.StopReason, error) {
		sentBatches = append(sentBatches, blocks)
		promptDone <- struct{}{}
		return acp.StopEndTurn, nil
	}

	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.info = agents.ChatInfo{ID: "chat-1", AgentID: "agy", SessionID: "s1"}
	chat.status = aiChatReady
	w.ai.chat = chat

	fileA := filepath.Join(root, "main.go")
	fileB := filepath.Join(root, "explicit.go")
	tabA := makeEditorTab(1, fileA, "line1\nline2\nline3\n")
	w.tabs = []*docTab{tabA}
	w.groupActive[0] = tabA.id
	w.active = tabA.id

	// 1. Empty draft + no explicit refs cannot send even when implicit editor context is active.
	tabA.st.Select(len("line1\n"), len("line1\nline2\n"))
	if w.aiSend("") || w.aiSend("   \n") {
		t.Fatal("aiSend with empty draft and no explicit refs must return false")
	}

	// 2. Local composer sends plain text without injecting implicit <ide_context>;
	// active file, selection, and open tabs are fetched on demand via IDE MCP tools.
	w.ai.draft = "What did I select?"
	if !w.aiSend(w.ai.draft) {
		t.Fatal("expected aiSend to start")
	}
	<-promptDone
	pumpUpdate() // End

	if len(sentBatches) != 1 || len(sentBatches[0]) != 1 || sentBatches[0][0].Text != "What did I select?" {
		t.Fatalf("first sent blocks = %+v, want single text block without implicit ide_context", sentBatches)
	}
	if len(chat.transcript.Entries) != 1 || chat.transcript.Entries[0].Text != "What did I select?" || len(chat.transcript.Entries[0].Context) != 0 {
		t.Fatalf("transcript entry = %+v", chat.transcript.Entries)
	}
	if chat.firstPrompt != "What did I select?" {
		t.Fatalf("firstPrompt = %q", chat.firstPrompt)
	}

	// 3. Explicit refs still attach cleanly without trailing implicit context.
	chat2 := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat2.info = agents.ChatInfo{ID: "chat-2", AgentID: "agy", SessionID: "s2"}
	chat2.status = aiChatReady
	w.ai.chat = chat2
	w.ai.refs = []agents.Ref{{Kind: agents.RefFile, Path: fileB}}
	if !w.aiSend("") {
		t.Fatal("expected aiSend with explicit ref to start")
	}
	pumpUpdate()
	<-promptDone
	pumpUpdate()

	if chat2.firstPrompt != "explicit.go" {
		t.Fatalf("firstPrompt with explicit ref = %q, want %q", chat2.firstPrompt, "explicit.go")
	}
	lastBatch := sentBatches[len(sentBatches)-1]
	if len(lastBatch) != 1 || lastBatch[0].Type != "resource_link" {
		t.Fatalf("explicit-only blocks = %+v, want [resource_link]", lastBatch)
	}

	// 4. Preset action (aiEnqueueOrSend) must NOT attach implicit editor context.
	w.aiEnqueueOrSend("Explain this file.", []agents.Ref{{Kind: agents.RefFile, Path: fileB}})
	pumpUpdate()
	<-promptDone
	pumpUpdate()

	presetBatch := sentBatches[len(sentBatches)-1]
	if len(presetBatch) != 2 {
		t.Fatalf("preset blocks len = %d, want 2 (no implicit context): %+v", len(presetBatch), presetBatch)
	}
	if _, parsedPreset := agents.ParseIDEContext(presetBatch[1].Text); len(parsedPreset) != 0 {
		t.Fatalf("preset action unexpectedly included ide_context: %+v", parsedPreset)
	}

	// 5. Session toggle pauses MCP tool snapshots without affecting plain message sending.
	chat2.excludeEditorContext = true
	if snap := w.aiEditorContextSnapshot(chat2.info.ID); snap.Available || snap.Reason != idemcp.ReasonDisabledForSession {
		t.Fatalf("snapshot when session excluded = %+v, want disabled_for_session", snap)
	}
	if !w.aiSend("No context please") {
		t.Fatal("expected aiSend when excluded to start")
	}
	<-promptDone
	pumpUpdate()
	excludedBatch := sentBatches[len(sentBatches)-1]
	if len(excludedBatch) != 1 || excludedBatch[0].Text != "No context please" {
		t.Fatalf("excluded session send = %+v, want single text block", excludedBatch)
	}
}

func TestAIEditorContextSnapshotAndHostBridge(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	w := newTrustedAIContextWorkbench(t, root)
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.info = agents.ChatInfo{ID: "chat-snap", AgentID: "agy", SessionID: "s-snap"}
	chat.status = aiChatReady
	w.ai.chat = chat

	fileA := filepath.Join(root, "pkg", "foo.go")
	fileB := filepath.Join(root, "pkg", "foo_test.go")
	fileImg := filepath.Join(root, "docs", "arch.png")
	fileOutside := filepath.Join(outsideDir, "secret.env")

	tabA := makeEditorTab(1, fileA, "line1\nline2\nline3\n")
	tabA.st.GoTo(editor.Pos{Line: 1, Col: 2})
	tabA.st.Select(len("line1\n"), len("line1\nline2\n"))

	tabB := makeEditorTab(2, fileB, "package pkg\nfunc TestFoo() {}\n")
	tabB.group = 1
	tabB.st.GoTo(editor.Pos{Line: 1, Col: 0})

	tabImg := &docTab{id: 3, group: 0, path: fileImg, kind: kindImage, access: workspaceDocument}
	tabDiff := &docTab{id: 4, group: 0, path: fileA, kind: kindDiff, access: workspaceDocument}
	tabOutside := makeEditorTab(5, fileOutside, "SECRET=1\n")
	tabOutside.access = externalDocument
	tabUntitled := &docTab{id: 6, group: 0, untitled: 1, kind: kindText, st: &editor.State{Buffer: editor.NewBuffer("draft")}}
	tabSettings := &docTab{id: 7, group: 0, path: settingsPagePath, kind: kindSettings}
	tabUnloaded := &docTab{id: 8, group: 0, path: filepath.Join(root, "loading.go"), kind: kindText, st: &editor.State{}}

	w.tabs = []*docTab{tabA, tabB, tabImg, tabDiff, tabOutside, tabUntitled, tabSettings, tabUnloaded}
	w.splitOpen = true
	w.activeGroup = 0
	w.groupActive = [2]int{tabA.id, tabB.id}
	w.active = tabA.id

	// Verify main-thread snapshot filters out external, untitled, virtual, and unloaded tabs.
	snap := w.aiEditorContextSnapshot("chat-snap")
	if !snap.Available || snap.WorkspaceRoot != w.ws.Root() || snap.ActiveGroup != 0 {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}
	if snap.ActiveEditor == nil || snap.ActiveEditor.RelativePath != "pkg/foo.go" || snap.ActiveEditor.Kind != "text" ||
		snap.ActiveEditor.Cursor == nil || snap.ActiveEditor.LineCount != 4 || len(snap.ActiveEditor.Selections) != 1 ||
		snap.ActiveEditor.Selections[0].Text != "line2\n" || snap.ActiveEditor.Selections[0].StartLine != 2 {
		t.Fatalf("unexpected active editor: %+v", snap.ActiveEditor)
	}
	if len(snap.OpenTabs) != 4 {
		t.Fatalf("expected 4 workspace open tabs (foo.go, foo_test.go, arch.png, diff), got %d: %+v", len(snap.OpenTabs), snap.OpenTabs)
	}
	if !snap.OpenTabs[0].IsActive || !snap.OpenTabs[0].IsActiveInGroup || !snap.OpenTabs[0].HasSelection {
		t.Fatalf("first tab metadata mismatch: %+v", snap.OpenTabs[0])
	}
	if snap.OpenTabs[1].RelativePath != "pkg/foo_test.go" || snap.OpenTabs[1].Group != 1 || snap.OpenTabs[1].IsActive || !snap.OpenTabs[1].IsActiveInGroup || snap.OpenTabs[1].CursorLine != 2 {
		t.Fatalf("second tab metadata mismatch: %+v", snap.OpenTabs[1])
	}
	if snap.OpenTabs[2].Kind != "image" || snap.OpenTabs[3].Kind != "diff" {
		t.Fatalf("non-text workspace tabs mismatch: %+v", snap.OpenTabs[2:])
	}

	// Composer context summarizes active file + extra open tabs, and falls back to open-tabs chip when pinned.
	ctxSt, ok := w.aiComposerContext()
	if !ok || !ctxSt.HasRef || ctxSt.OpenTabs != 4 || ctxSt.Excluded {
		t.Fatalf("aiComposerContext = (%+v, %v), want HasRef=true OpenTabs=4", ctxSt, ok)
	}
	item := w.aiComposerContextItem(ctxSt, root)
	if !strings.Contains(item.Subtitle, locales.AiContextMoreTabs(3)) {
		t.Fatalf("composer item subtitle %q should mention %q", item.Subtitle, locales.AiContextMoreTabs(3))
	}
	w.aiPinImplicitEditorContext()
	ctxSt2, ok := w.aiComposerContext()
	if !ok || ctxSt2.HasRef || ctxSt2.OpenTabs != 4 {
		t.Fatalf("after pin aiComposerContext = (%+v, %v), want HasRef=false OpenTabs=4", ctxSt2, ok)
	}
	tabsOnlyItem := w.aiComposerContextItem(ctxSt2, root)
	if tabsOnlyItem.Name != locales.AiContextOpenTabsLabel(4) || tabsOnlyItem.Action == nil || tabsOnlyItem.Action.Icon != icons.Eye {
		t.Fatalf("tabs-only composer item = %+v", tabsOnlyItem)
	}

	// Inactive chat ID and global setting disable snapshots cleanly.
	if s := w.aiEditorContextSnapshot("other-chat"); s.Available || s.Reason != idemcp.ReasonInactiveChat {
		t.Fatalf("inactive chat snapshot = %+v, want inactive_chat", s)
	}
	w.set.AIIncludeEditorContext = false
	if s := w.aiEditorContextSnapshot("chat-snap"); s.Available || s.Reason != idemcp.ReasonDisabledInSettings {
		t.Fatalf("disabled setting snapshot = %+v, want disabled_in_settings", s)
	}
	w.set.AIIncludeEditorContext = true

	// Verify aiChatHost.EditorContext & EditorContextEnabled bridge safely across goroutines.
	w.updateFn = func(fn func()) { fn() }
	host := &aiChatHost{w: w}
	if !host.EditorContextEnabled() {
		t.Fatal("host.EditorContextEnabled() = false, want true")
	}
	bridged := host.EditorContext(t.Context(), "chat-snap")
	if !bridged.Available || len(bridged.OpenTabs) != 4 || bridged.ActiveEditor == nil || bridged.ActiveEditor.RelativePath != "pkg/foo.go" {
		t.Fatalf("bridged host snapshot = %+v", bridged)
	}
}

func TestAIContextChipFormattingAndSettingsSwitch(t *testing.T) {
	root := t.TempDir()
	w := newTrustedAIContextWorkbench(t, root)

	selRef := agents.Ref{
		Kind:      agents.RefSelection,
		Path:      filepath.Join(root, "pkg", "foo.go"),
		StartLine: 12,
		EndLine:   30,
		Implicit:  true,
	}
	fileRef := agents.Ref{
		Kind:      agents.RefFile,
		Path:      filepath.Join(root, "pkg", "foo.go"),
		StartLine: 18,
		Implicit:  true,
	}
	diffRef := agents.Ref{
		Kind: agents.RefDiff,
		Path: filepath.Join(root, "pkg", "foo.go"),
	}

	// Composer implicit chip active vs dimmed.
	activeSelItem := w.aiImplicitComposerItem(selRef, false, root)
	if activeSelItem.Name != "foo.go:12-30" || activeSelItem.Badge != locales.AiContextAutoBadge() || activeSelItem.Muted ||
		activeSelItem.Action == nil || activeSelItem.Action.Icon != icons.Eye || activeSelItem.Action.Label != locales.AiContextExcludeSession() ||
		!strings.Contains(activeSelItem.Tooltip, "pkg/foo.go:12-30") || !strings.Contains(activeSelItem.Tooltip, locales.AiContextPinTip()) {
		t.Fatalf("active composer selection item = %+v", activeSelItem)
	}

	dimmedFileItem := w.aiImplicitComposerItem(fileRef, true, root)
	if dimmedFileItem.Name != "foo.go" || dimmedFileItem.Subtitle != "L18 · pkg" || dimmedFileItem.Badge != locales.AiContextAutoBadge() || !dimmedFileItem.Muted ||
		dimmedFileItem.Action == nil || dimmedFileItem.Action.Icon != icons.EyeOff || dimmedFileItem.Action.Label != locales.AiContextIncludeSession() {
		t.Fatalf("dimmed composer file item = %+v", dimmedFileItem)
	}

	// User bubble context chips.
	selBubble, ok := aiAttachItemForContextRef(selRef, root)
	if !ok || selBubble.Name != "foo.go:12-30" || selBubble.Badge != locales.AiContextAutoBadge() || !strings.HasSuffix(selBubble.URI, "#L12:30") {
		t.Fatalf("selection bubble item = (%+v, ok=%v)", selBubble, ok)
	}
	fileBubble, ok := aiAttachItemForContextRef(fileRef, root)
	if !ok || fileBubble.Name != "foo.go" || fileBubble.Subtitle != "L18 · pkg" || fileBubble.Badge != locales.AiContextAutoBadge() || !strings.HasSuffix(fileBubble.URI, "#L18") {
		t.Fatalf("file bubble item = (%+v, ok=%v)", fileBubble, ok)
	}
	diffBubble, ok := aiAttachItemForContextRef(diffRef, root)
	if !ok || diffBubble.Name != "foo.go" || diffBubble.Subtitle != locales.AiContextDiff()+" · pkg" || diffBubble.Badge != "" || diffBubble.URI == "" {
		t.Fatalf("diff bubble item = (%+v, ok=%v)", diffBubble, ok)
	}

	// Verify URI opens file and jumps to line via aiHandleMarkdownLink.
	gotPath, gotLine := parseAIFileURI(fileBubble.URI)
	if gotPath != fileRef.Path || gotLine != 18 {
		t.Fatalf("parseAIFileURI(%q) = (%q, %d), want (%q, 18)", fileBubble.URI, gotPath, gotLine, fileRef.Path)
	}

	// Verify ai.includeEditorContext setting metadata, sorting, and switch control.
	if got := categoryOf("ai.includeEditorContext"); got != catAI {
		t.Fatalf("categoryOf(ai.includeEditorContext) = %v, want %v", got, catAI)
	}
	if boolSetting(&w.set, "ai.includeEditorContext") != &w.set.AIIncludeEditorContext {
		t.Fatal("boolSetting did not bind to AIIncludeEditorContext")
	}
	if settingName("ai.includeEditorContext") != locales.SettingAIIncludeEditorContext() ||
		settingHint("ai.includeEditorContext") != locales.SettingAIIncludeEditorContextHint() {
		t.Fatal("settingName/settingHint mismatch for ai.includeEditorContext")
	}

	w.openSettingsPage()
	w.page.cat = catAI
	tt := ui.NewTester(w.View, 1100, 720)
	tt.Frame()
	sw, ok := tt.AccessByRole(ui.RoleSwitch, locales.SettingAIIncludeEditorContext())
	if !ok || !sw.Checked {
		t.Fatalf("ai.includeEditorContext switch missing or unchecked: ok=%v checked=%v", ok, sw.Checked)
	}
	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	if w.set.AIIncludeEditorContext || w.applied.AIIncludeEditorContext {
		t.Fatalf("expected AIIncludeEditorContext toggled off, got set=%v applied=%v", w.set.AIIncludeEditorContext, w.applied.AIIncludeEditorContext)
	}
	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	if !w.set.AIIncludeEditorContext {
		t.Fatal("expected AIIncludeEditorContext toggled back on")
	}

	// Render AI composer implicit chip (active & excluded) and user bubble context chips
	// in both Light and Dark themes to ensure interactive controls work cleanly.
	tab := makeEditorTab(w.nextID, fileRef.Path, "line1\nline2\n")
	w.nextID++
	tab.st.GoTo(editor.Pos{Line: 1, Col: 0})
	w.tabs = append(w.tabs, tab)
	w.active = tab.id
	w.groupActive[0] = tab.id
	w.aiOpen = true
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.info = agents.ChatInfo{ID: "chat-ui", AgentID: "agy", SessionID: "s-ui"}
	chat.status = aiChatReady
	diffUI := agents.Ref{Kind: agents.RefDiff, Path: filepath.Join(root, "pkg", "changed.go")}
	chat.transcript.AddUser([]acp.ContentBlock{
		acp.TextBlock("Check this"),
		acp.TextBlock(agents.FormatIDEContext(selRef, root)),
		acp.TextBlock(agents.FormatIDEContext(diffUI, root)),
	})
	w.ai.chat = chat
	w.mode = theme.ModeLight
	tt.Frame()

	// Toggle session editor context via eye button, then back on, then pin the chip.
	eyeBtn, ok := tt.AccessByRole(ui.RoleButton, locales.AiContextExcludeSession())
	if !ok {
		t.Fatalf("missing eye toggle button %q (texts=%v)", locales.AiContextExcludeSession(), tt.Texts())
	}
	tt.ClickAt(eyeBtn.Bounds.X+eyeBtn.Bounds.W/2, eyeBtn.Bounds.Y+eyeBtn.Bounds.H/2)
	if !chat.excludeEditorContext {
		t.Fatal("clicking eye button should exclude session editor context")
	}
	w.mode = theme.ModeDark
	tt.Frame()
	eyeOffBtn, ok := tt.AccessByRole(ui.RoleButton, locales.AiContextIncludeSession())
	if !ok {
		t.Fatalf("missing eye-off toggle button %q", locales.AiContextIncludeSession())
	}
	tt.ClickAt(eyeOffBtn.Bounds.X+eyeOffBtn.Bounds.W/2, eyeOffBtn.Bounds.Y+eyeOffBtn.Bounds.H/2)
	if chat.excludeEditorContext {
		t.Fatal("clicking eye-off button should re-include session editor context")
	}
	aiInfo, ok := tt.AccessByRole(ui.RoleComplementary, locales.ViewAI())
	if !ok {
		t.Fatal("missing AI complementary region")
	}
	var pinBtn ui.AccessInfo
	var foundPin bool
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleButton && a.Name == "foo.go" && strings.Contains(a.Description, locales.AiContextAutoBadge()) &&
			a.Bounds.X >= aiInfo.Bounds.X && a.Bounds.X+a.Bounds.W <= aiInfo.Bounds.X+aiInfo.Bounds.W {
			pinBtn = a
			foundPin = true
			break
		}
	}
	if !foundPin {
		t.Fatalf("missing clickable implicit chip body for foo.go inside AI panel")
	}
	tt.ClickAt(pinBtn.Bounds.X+pinBtn.Bounds.W/2, pinBtn.Bounds.Y+pinBtn.Bounds.H/2)
	if len(w.ai.refs) != 1 || w.ai.refs[0].Kind != agents.RefFile || w.ai.refs[0].Implicit {
		t.Fatalf("clicking implicit chip should pin explicit ref, got %+v", w.ai.refs)
	}
}
