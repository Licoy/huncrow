package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

type fakeAIGitDiffRepo struct {
	versions map[string]gitx.FileVersions
	blobs    map[string][]byte
	err      error
}

func (f *fakeAIGitDiffRepo) FileVersions(_ context.Context, rel string) (gitx.FileVersions, error) {
	if f.err != nil {
		return gitx.FileVersions{}, f.err
	}
	v, ok := f.versions[rel]
	if !ok {
		return gitx.FileVersions{}, errors.New("not found")
	}
	return v, nil
}

func (f *fakeAIGitDiffRepo) Show(_ context.Context, rev, name string) ([]byte, error) {
	b, ok := f.blobs[rev+":"+name]
	if !ok {
		return nil, errors.New("missing blob")
	}
	return b, nil
}

func TestAIRefsFromAllSources(t *testing.T) {
	root := t.TempDir()
	fileA := filepath.Join(root, "main.go")
	fileB := filepath.Join(root, "pkg", "util.go")
	dirPkg := filepath.Join(root, "pkg")

	dirs := map[string]bool{
		filepath.Clean(root):   true,
		filepath.Clean(dirPkg): true,
	}
	isDir := func(p string) bool { return dirs[filepath.Clean(p)] }

	// 1. File tree: single file, single dir, multi-select (file + dir + duplicate), and root.
	treeRefs := aiRefsForTreePaths([]string{fileA, dirPkg, fileB, filepath.Join(root, ".", "main.go")}, root, isDir)
	if len(treeRefs) != 3 {
		t.Fatalf("aiRefsForTreePaths len = %d, want 3 (%+v)", len(treeRefs), treeRefs)
	}
	if treeRefs[0].Kind != agents.RefFile || treeRefs[0].Path != filepath.Clean(fileA) {
		t.Errorf("treeRefs[0] = %+v, want RefFile %s", treeRefs[0], fileA)
	}
	if treeRefs[1].Kind != agents.RefDir || treeRefs[1].Path != filepath.Clean(dirPkg) {
		t.Errorf("treeRefs[1] = %+v, want RefDir %s", treeRefs[1], dirPkg)
	}
	if treeRefs[2].Kind != agents.RefFile || treeRefs[2].Path != filepath.Clean(fileB) {
		t.Errorf("treeRefs[2] = %+v, want RefFile %s", treeRefs[2], fileB)
	}

	rootFromTree := aiRefsForTreePaths([]string{root}, root, isDir)
	if len(rootFromTree) != 1 || rootFromTree[0].Kind != agents.RefProject || rootFromTree[0].Path != filepath.Clean(root) {
		t.Fatalf("rootFromTree = %+v, want RefProject", rootFromTree)
	}

	projRefs := aiRefForProject(root)
	if len(projRefs) != 1 || projRefs[0].Kind != agents.RefProject || projRefs[0].Path != filepath.Clean(root) {
		t.Fatalf("aiRefForProject = %+v, want RefProject", projRefs)
	}
	if got := aiRefForProject(""); got != nil {
		t.Fatalf("aiRefForProject(\"\") = %+v, want nil", got)
	}

	// 2. Editor tab: without selection -> RefFile; with selection -> RefSelection.
	tab := makeEditorTab(1, fileA, "line1\nline2\nline3\n")
	ref, ok := aiEditorRef(tab)
	if !ok || ref.Kind != agents.RefFile || ref.Path != filepath.Clean(fileA) {
		t.Fatalf("aiEditorRef(no selection) = (%+v, %v), want RefFile", ref, ok)
	}

	// Select "line2\n" (lines 2..2 because trailing newline lands at col 0 of line 3).
	tab.st.Select(len("line1\n"), len("line1\nline2\n"))
	ref, ok = aiEditorRef(tab)
	if !ok || ref.Kind != agents.RefSelection || ref.StartLine != 2 || ref.EndLine != 2 || ref.Text != "line2\n" {
		t.Fatalf("aiEditorRef(selection) = (%+v, %v), want RefSelection 2..2 'line2\\n'", ref, ok)
	}

	// Non-text tab returns ok=false for both editor and tab ref helpers.
	imgTab := &docTab{id: 2, path: filepath.Join(root, "logo.png"), kind: kindImage}
	if _, ok := aiEditorRef(imgTab); ok {
		t.Fatal("aiEditorRef(kindImage) should return false")
	}
	if _, ok := aiTabRef(imgTab); ok {
		t.Fatal("aiTabRef(kindImage) should return false")
	}
	if _, ok := aiTabRef(nil); ok {
		t.Fatal("aiTabRef(nil) should return false")
	}

	// 3. Text tab ref -> RefFile even if it has an active selection.
	tabRef, ok := aiTabRef(tab)
	if !ok || tabRef.Kind != agents.RefFile || tabRef.Path != filepath.Clean(fileA) {
		t.Fatalf("aiTabRef(text) = (%+v, %v), want RefFile", tabRef, ok)
	}

	// 4. Git change ref: modified text -> RefDiff; renamed -> uses HEAD origRel; binary or error -> RefFile fallback.
	fakeRepo := &fakeAIGitDiffRepo{
		versions: map[string]gitx.FileVersions{
			"main.go": {
				Head:       []byte("package main\n\nfunc old() {}\n"),
				Worktree:   []byte("package main\n\nfunc updated() {}\n"),
				InHead:     true,
				InWorktree: true,
			},
			"new_name.go": {
				Worktree:   []byte("package main\n// renamed\n"),
				InHead:     false,
				InWorktree: true,
			},
			"bin.dat": {
				Head:       []byte{0, 1, 2, 0},
				Worktree:   []byte{0, 1, 3, 0},
				InHead:     true,
				InWorktree: true,
			},
			"same.go": {
				Head:       []byte("unchanged\n"),
				Worktree:   []byte("unchanged\n"),
				InHead:     true,
				InWorktree: true,
			},
		},
		blobs: map[string][]byte{
			"HEAD:old_name.go": []byte("package main\n// original\n"),
		},
	}

	diffRef := buildAIGitChangeRef(context.Background(), fakeRepo, fileA, "main.go", "", "")
	if diffRef.Kind != agents.RefDiff || diffRef.Path != filepath.Clean(fileA) {
		t.Fatalf("modified git ref = %+v, want RefDiff", diffRef)
	}
	if !strings.Contains(diffRef.Text, "--- a/main.go") || !strings.Contains(diffRef.Text, "+++ b/main.go") ||
		!strings.Contains(diffRef.Text, "-func old() {}") || !strings.Contains(diffRef.Text, "+func updated() {}") {
		t.Fatalf("unexpected unified diff text:\n%s", diffRef.Text)
	}

	renameAbs := filepath.Join(root, "new_name.go")
	renameRef := buildAIGitChangeRef(context.Background(), fakeRepo, renameAbs, "new_name.go", "old_name.go", "")
	if renameRef.Kind != agents.RefDiff || !strings.Contains(renameRef.Text, "--- a/old_name.go") ||
		!strings.Contains(renameRef.Text, "-// original") || !strings.Contains(renameRef.Text, "+// renamed") {
		t.Fatalf("renamed git ref = %+v", renameRef)
	}

	binAbs := filepath.Join(root, "bin.dat")
	binRef := buildAIGitChangeRef(context.Background(), fakeRepo, binAbs, "bin.dat", "", "")
	if binRef.Kind != agents.RefFile || binRef.Path != filepath.Clean(binAbs) {
		t.Fatalf("binary git ref should fall back to RefFile, got %+v", binRef)
	}

	sameAbs := filepath.Join(root, "same.go")
	sameRef := buildAIGitChangeRef(context.Background(), fakeRepo, sameAbs, "same.go", "", "")
	if sameRef.Kind != agents.RefFile {
		t.Fatalf("empty diff should fall back to RefFile, got %+v", sameRef)
	}

	missingAbs := filepath.Join(root, "missing.go")
	missingRef := buildAIGitChangeRef(context.Background(), fakeRepo, missingAbs, "missing.go", "", "")
	if missingRef.Kind != agents.RefFile || missingRef.Path != filepath.Clean(missingAbs) {
		t.Fatalf("error git ref should fall back to RefFile, got %+v", missingRef)
	}
}

func TestAIContextSubmenusAndDisabledStates(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.ws = ws
	w.set.AIEnabled = true
	w.trust.ctx = context.Background()

	filePath := filepath.Join(root, "app.go")
	tab := makeEditorTab(1, filePath, "package main\n")
	w.tabs = []*docTab{tab}
	w.active = tab.id

	findAI := func(t *testing.T, entries []menuEntry) (int, menuEntry) {
		t.Helper()
		for i, e := range entries {
			if e.Label == locales.AiMenu() {
				return i, e
			}
		}
		t.Fatalf("AI Assistant submenu not found in %+v", entries)
		return -1, menuEntry{}
	}

	checkSubmenu := func(t *testing.T, name string, entries []menuEntry, wantReviewLabel string, wantDisabled bool, wantTooltip string) {
		t.Helper()
		idx, aiEntry := findAI(t, entries)
		if aiEntry.Icon != icons.AI {
			t.Errorf("%s: AI submenu icon mismatch", name)
		}
		// The file tree's menus group the submenu with those of Git and Open In.
		if group := name == "treeRow" || name == "treeRoot" || name == "aiDisabled"; !group {
			if idx == 0 || !entries[idx-1].Sep {
				t.Errorf("%s: expected separator before AI submenu", name)
			}
			if idx+1 < len(entries) && !entries[idx+1].Sep {
				t.Errorf("%s: expected separator after AI submenu", name)
			}
		}
		if len(aiEntry.Sub) != 4 {
			t.Fatalf("%s: submenu len = %d, want 4", name, len(aiEntry.Sub))
		}
		wantLabels := []string{
			locales.AiMenuAddToChat(),
			locales.AiMenuExplain(),
			wantReviewLabel,
			locales.AiMenuAsk(),
		}
		for i, sub := range aiEntry.Sub {
			if sub.Label != wantLabels[i] {
				t.Errorf("%s: sub[%d].Label = %q, want %q", name, i, sub.Label, wantLabels[i])
			}
			if sub.Disabled != wantDisabled {
				t.Errorf("%s: sub[%d].Disabled = %v, want %v", name, i, sub.Disabled, wantDisabled)
			}
			if wantDisabled && sub.Tooltip != wantTooltip {
				t.Errorf("%s: sub[%d].Tooltip = %q, want %q", name, i, sub.Tooltip, wantTooltip)
			}
		}
	}

	// Enabled & trusted workspace across all 5 menus.
	checkSubmenu(t, "treeRow", w.treeRowMenuEntries(filePath), locales.AiMenuReview(), false, "")
	checkSubmenu(t, "treeRoot", w.treeRootMenuEntries(root), locales.AiMenuReview(), false, "")
	checkSubmenu(t, "gitChanges", w.gitChangeMenu([]gitx.FileStatus{{Path: "app.go", Index: '.', Worktree: 'M'}}), locales.AiMenuReviewChanges(), false, "")
	checkSubmenu(t, "editor", w.editorContextMenuEntries(tab), locales.AiMenuReview(), false, "")
	checkSubmenu(t, "tab", w.tabContextMenuEntries(tab.id), locales.AiMenuReview(), false, "")

	// Disabled when ai.enabled=false.
	w.set.AIEnabled = false
	checkSubmenu(t, "aiDisabled", w.treeRowMenuEntries(filePath), locales.AiMenuReview(), true, locales.AiContextDisabled())

	// Disabled when workspace untrusted.
	w.set.AIEnabled = true
	w.trust.ctx = nil
	checkSubmenu(t, "untrusted", w.editorContextMenuEntries(tab), locales.AiMenuReview(), true, locales.AiContextUntrusted())
}

func TestAIPendingSendQueueLifecycle(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	agentA := agents.Agent{ID: "agent-a", Name: "Agent A", Status: agents.Ready}
	agentB := agents.Agent{ID: "agent-b", Name: "Agent B", Status: agents.Ready}
	refA := agents.Ref{Kind: agents.RefFile, Path: filepath.Join(root, "a.go")}
	refB := agents.Ref{Kind: agents.RefFile, Path: filepath.Join(root, "b.go")}

	newTrustedWB := func(t *testing.T) *Workbench {
		t.Helper()
		w := New(Options{SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.ws = ws
		w.set.AIEnabled = true
		w.trust.ctx = context.Background()
		w.aiAgents.started = true
		w.aiAgents.loaded = true
		w.aiAgents.agents = []agents.Agent{agentA, agentB}
		return w
	}

	// 1. Connecting -> queues pendingSend -> aiFinishOpen success auto-sends.
	t.Run("AutoSendOnConnectSuccess", func(t *testing.T) {
		w := newTrustedWB(t)
		gen := w.ai.nextGen()
		w.ai.chat = newAIChatSession(agentA)
		w.ai.chat.status = aiChatConnecting

		w.aiEnqueueOrSend("Explain this.", []agents.Ref{refA})
		if !w.aiOpen {
			t.Fatal("expected AI panel to open")
		}
		if w.ai.pendingSend == nil || w.ai.pendingSend.text != "Explain this." || len(w.ai.pendingSend.refs) != 1 {
			t.Fatalf("pendingSend = %+v, want queued prompt with 1 ref", w.ai.pendingSend)
		}
		if w.ai.draft != "" || len(w.ai.refs) != 0 {
			t.Fatalf("composer draft/refs should remain untouched while connecting: draft=%q refs=%+v", w.ai.draft, w.ai.refs)
		}

		// Open succeeds -> pendingSend is cleared and sent (chat transitions to Running).
		w.aiFinishOpen(gen, w.aiService(), agentA, agents.ChatInfo{ID: "chat-1", AgentID: agentA.ID, SessionID: "sess-1"}, nil)
		if w.ai.pendingSend != nil {
			t.Fatalf("pendingSend should be nil after successful connect, got %+v", w.ai.pendingSend)
		}
		if w.ai.chat.status != aiChatRunning {
			t.Fatalf("chat.status = %v, want aiChatRunning after auto-send", w.ai.chat.status)
		}
		if w.ai.chat.firstPrompt != "Explain this." {
			t.Fatalf("chat.firstPrompt = %q, want %q", w.ai.chat.firstPrompt, "Explain this.")
		}
	})

	// 2. Connection failure restores pendingSend text and refs into composer draft.
	t.Run("RestoreToDraftOnConnectFailure", func(t *testing.T) {
		w := newTrustedWB(t)
		gen := w.ai.nextGen()
		w.ai.chat = newAIChatSession(agentA)
		w.ai.chat.status = aiChatConnecting

		w.aiEnqueueOrSend("Review this.", []agents.Ref{refA})
		w.aiFinishOpen(gen, w.aiService(), agentA, agents.ChatInfo{}, errors.New("connection refused"))

		if w.ai.pendingSend != nil {
			t.Fatalf("pendingSend should be cleared on failure, got %+v", w.ai.pendingSend)
		}
		if w.ai.chat.status != aiChatError {
			t.Fatalf("chat.status = %v, want aiChatError", w.ai.chat.status)
		}
		if w.ai.draft != "Review this." || len(w.ai.refs) != 1 || w.ai.refs[0].Path != refA.Path {
			t.Fatalf("expected pending prompt restored to draft: draft=%q refs=%+v", w.ai.draft, w.ai.refs)
		}
		if !w.ai.focusInput {
			t.Fatal("expected focusInput after restoring draft")
		}
	})

	// 3. Switching agent or starting a new chat discards pendingSend and restores draft.
	t.Run("DiscardOnNewChatAndSwitchAgent", func(t *testing.T) {
		w := newTrustedWB(t)
		w.ai.chat = newAIChatSession(agentA)
		w.ai.chat.status = aiChatConnecting
		w.aiEnqueueOrSend("Explain A.", []agents.Ref{refA})

		// New chat cancels pendingSend and restores to draft.
		w.aiNewChat()
		if w.ai.pendingSend != nil {
			t.Fatalf("pendingSend should be discarded on aiNewChat, got %+v", w.ai.pendingSend)
		}
		if w.ai.draft != "Explain A." || len(w.ai.refs) != 1 {
			t.Fatalf("draft/refs after aiNewChat: draft=%q refs=%+v", w.ai.draft, w.ai.refs)
		}

		// Queue another prompt and switch agent.
		w.ai.draft = ""
		w.ai.refs = nil
		w.ai.chat.status = aiChatConnecting
		w.aiEnqueueOrSend("Review B.", []agents.Ref{refB})
		w.aiSelectAgent(agentB.ID)
		if w.ai.pendingSend != nil {
			t.Fatalf("pendingSend should be discarded on aiSelectAgent, got %+v", w.ai.pendingSend)
		}
		if w.ai.draft != "Review B." || len(w.ai.refs) != 1 || w.ai.refs[0].Path != refB.Path {
			t.Fatalf("draft/refs after aiSelectAgent: draft=%q refs=%+v", w.ai.draft, w.ai.refs)
		}
	})

	// 4. While Running: does not interrupt, places into draft + refs, and toasts user.
	t.Run("RunningQueuesToDraftWithToast", func(t *testing.T) {
		w := newTrustedWB(t)
		chat := newAIChatSession(agentA)
		chat.status = aiChatRunning
		chat.info = agents.ChatInfo{ID: "chat-run", AgentID: agentA.ID, SessionID: "sess-run"}
		w.ai.chat = chat

		w.aiEnqueueOrSend("Explain while busy.", []agents.Ref{refA})
		if chat.status != aiChatRunning {
			t.Fatalf("running chat must not be interrupted: status=%v", chat.status)
		}
		if w.ai.pendingSend != nil {
			t.Fatalf("Running should put into draft, not pendingSend: %+v", w.ai.pendingSend)
		}
		if w.ai.draft != "Explain while busy." || len(w.ai.refs) != 1 || w.ai.refs[0].Path != refA.Path {
			t.Fatalf("draft/refs while running: draft=%q refs=%+v", w.ai.draft, w.ai.refs)
		}
		if len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.AiBusyQueuedToDraft() {
			t.Fatalf("expected busy toast, got %+v", w.toasts)
		}
	})
}

func TestAICompletionTriggerAndReplacement(t *testing.T) {
	// Trigger detection cases (including Chinese / multi-byte runes and cursor positions).
	triggerCases := []struct {
		name      string
		text      string
		selStart  int
		selEnd    int
		wantOK    bool
		wantKind  aiCompletionKind
		wantQuery string
		wantStart int
		wantEnd   int
	}{
		{"empty", "", 0, 0, false, aiCompNone, "", 0, 0},
		{"non-empty selection suppresses", "@main", 0, 5, false, aiCompNone, "", 0, 0},
		{"at start of input", "@", 1, 1, true, aiCompFile, "", 0, 1},
		{"at with query", "@main.go", 8, 8, true, aiCompFile, "main.go", 0, 8},
		{"at after space with Chinese", "请解释 @配置", utf8.RuneCountInString("请解释 @配置"), utf8.RuneCountInString("请解释 @配置"), true, aiCompFile, "配置", 4, 7},
		{"at after newline", "第一行\n@文件", utf8.RuneCountInString("第一行\n@文件"), utf8.RuneCountInString("第一行\n@文件"), true, aiCompFile, "文件", 4, 7},
		{"at mid-word rejected (email)", "user@example.com", 16, 16, false, aiCompNone, "", 0, 0},
		{"at immediately after Chinese char rejected", "解释@main", utf8.RuneCountInString("解释@main"), utf8.RuneCountInString("解释@main"), false, aiCompNone, "", 0, 0},
		{"at followed by space then caret", "@main ", 6, 6, false, aiCompNone, "", 0, 0},
		{"at caret in middle of token", "看 @app.go 吧", 5, 5, true, aiCompFile, "ap", 2, 9},
		{"slash at start", "/", 1, 1, true, aiCompCommand, "", 0, 1},
		{"slash with query", "/pl", 3, 3, true, aiCompCommand, "pl", 0, 3},
		{"slash caret at 0 rejected", "/plan", 0, 0, false, aiCompNone, "", 0, 0},
		{"slash caret after space not command", "/plan arg", 6, 6, false, aiCompNone, "", 0, 0},
		{"slash not at start rejected", "hello /plan", 11, 11, false, aiCompNone, "", 0, 0},
		{"slash on second line rejected", "hello\n/plan", 11, 11, false, aiCompNone, "", 0, 0},
		{"at inside slash command args", "/plan @核心.go", utf8.RuneCountInString("/plan @核心.go"), utf8.RuneCountInString("/plan @核心.go"), true, aiCompFile, "核心.go", 6, 12},
		{"slash caret in middle of first word", "/pl测试 arg", 3, 3, true, aiCompCommand, "pl", 0, 5},
	}
	for _, tc := range triggerCases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := detectAICompletionTrigger(tc.text, tc.selStart, tc.selEnd)
			if ok != tc.wantOK {
				t.Fatalf("detectAICompletionTrigger(%q, %d, %d) ok=%v, want %v (got=%+v)", tc.text, tc.selStart, tc.selEnd, ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Kind != tc.wantKind || got.Query != tc.wantQuery || got.StartRune != tc.wantStart || got.EndRune != tc.wantEnd {
				t.Fatalf("got %+v, want kind=%v query=%q [%d..%d]", got, tc.wantKind, tc.wantQuery, tc.wantStart, tc.wantEnd)
			}
		})
	}

	// Text replacement after confirming @ file or / command (including Chinese & multi-byte).
	replaceCases := []struct {
		name      string
		text      string
		caret     int
		item      aiCompItem
		wantText  string
		wantCaret int
	}{
		{
			name:      "file at start only",
			text:      "@main",
			caret:     5,
			item:      aiCompItem{absPath: "/p/main.go"},
			wantText:  "",
			wantCaret: 0,
		},
		{
			name:      "file at start before Chinese text absorbs trailing space",
			text:      "@main 请解释这个函数",
			caret:     5,
			item:      aiCompItem{absPath: "/p/main.go"},
			wantText:  "请解释这个函数",
			wantCaret: 0,
		},
		{
			name:      "file in middle of Chinese sentence avoids double space",
			text:      "请帮我看 @中文文件.go 的逻辑",
			caret:     utf8.RuneCountInString("请帮我看 @中文文件.go"),
			item:      aiCompItem{absPath: "/p/中文文件.go"},
			wantText:  "请帮我看 的逻辑",
			wantCaret: 5,
		},
		{
			name:      "file at end after space keeps space",
			text:      "解释 @foo",
			caret:     utf8.RuneCountInString("解释 @foo"),
			item:      aiCompItem{absPath: "/p/foo.go"},
			wantText:  "解释 ",
			wantCaret: 3,
		},
		{
			name:      "file on second line preserves newline",
			text:      "第一行\n@foo\n第三行",
			caret:     utf8.RuneCountInString("第一行\n@foo"),
			item:      aiCompItem{absPath: "/p/foo.go"},
			wantText:  "第一行\n\n第三行",
			wantCaret: 4,
		},
		{
			name:      "slash command replaces token with trailing space",
			text:      "/pl",
			caret:     3,
			item:      aiCompItem{cmdName: "plan"},
			wantText:  "/plan ",
			wantCaret: 6,
		},
		{
			name:      "slash command before existing Chinese args avoids double space",
			text:      "/pl 修复认证流程",
			caret:     3,
			item:      aiCompItem{cmdName: "/plan"},
			wantText:  "/plan 修复认证流程",
			wantCaret: 6,
		},
	}
	for _, tc := range replaceCases {
		t.Run(tc.name, func(t *testing.T) {
			trig, ok := detectAICompletionTrigger(tc.text, tc.caret, tc.caret)
			if !ok {
				t.Fatalf("expected trigger for %q at %d", tc.text, tc.caret)
			}
			newText, newCaret, _, _, _ := applyAICompletionEdit(tc.text, trig, tc.item)
			if newText != tc.wantText || newCaret != tc.wantCaret {
				t.Fatalf("applyAICompletionEdit = (%q, caret=%d), want (%q, caret=%d)", newText, newCaret, tc.wantText, tc.wantCaret)
			}
		})
	}

	// Command matching (prefix prioritized over fuzzy) & InputHint lookup.
	cmds := []acp.Command{
		{Name: "explain", Description: "Explain code"},
		{Name: "review", Description: "Review changes"},
		{Name: "plan", Description: "Draft an implementation plan", InputHint: "<goal>"},
		{Name: "apply", Description: "Apply patch"},
	}
	matched := matchAICommands(cmds, "pl")
	if len(matched) != 3 || matched[0].cmdName != "plan" || matched[1].cmdName != "explain" || matched[2].cmdName != "apply" {
		t.Fatalf("matchAICommands('pl') = %+v, want [plan, explain, apply]", matched)
	}
	if cmd, ok := activeAISlashCommand("/plan build feature", cmds); !ok || cmd.Name != "plan" || cmd.InputHint != "<goal>" {
		t.Fatalf("activeAISlashCommand = (%+v, %v), want plan with hint <goal>", cmd, ok)
	}
	if _, ok := activeAISlashCommand("/plan", cmds); ok {
		t.Fatal("activeAISlashCommand should require trailing space after command name")
	}
}

func TestAIHistoryMergeGenerationAndSelection(t *testing.T) {
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)

	strPtr := func(s string) *string { return &s }

	local := []agents.ChatRecord{
		{AgentID: "agy", SessionID: "s1", Title: "Local title for s1", Root: "/repo", UpdatedAt: t1},
		{AgentID: "agy", SessionID: "s2", Title: "Local older title", Root: "/repo", UpdatedAt: t2},
		{AgentID: "other", SessionID: "s-other", Title: "Other agent chat", Root: "/repo", UpdatedAt: t3},
	}

	// 1. Agent sessions mode: uses agent sessions, backfills missing title/time from local index,
	// sorts descending by updatedAt, marks current session, and marks Removable=false.
	agentSessions := []acp.SessionSummary{
		{SessionID: "s1", CWD: "/repo", Title: nil, UpdatedAt: nil},
		{SessionID: "s2", CWD: "/repo", Title: strPtr("Agent title s2"), UpdatedAt: strPtr(t3.Format(time.RFC3339))},
		{SessionID: "s3", CWD: "/repo", Title: strPtr("Fresh remote"), UpdatedAt: strPtr(t2.Format(time.RFC3339))},
	}

	items := buildAIHistoryItems("agy", "s2", agentSessions, true, local)
	if len(items) != 3 {
		t.Fatalf("agent history len = %d, want 3 (%+v)", len(items), items)
	}
	if items[0].SessionID != "s2" || items[0].Title != "Agent title s2" || !items[0].Current || items[0].Removable {
		t.Errorf("items[0] = %+v, want s2 Current=true Removable=false", items[0])
	}
	if items[1].SessionID != "s3" || items[1].Title != "Fresh remote" || items[1].Current {
		t.Errorf("items[1] = %+v, want s3 Current=false", items[1])
	}
	if items[2].SessionID != "s1" || items[2].Title != "Local title for s1" || !items[2].UpdatedAt.Equal(t1) {
		t.Errorf("items[2] = %+v, want s1 backfilled from local index", items[2])
	}

	// 2. Local fallback mode: filters to agentID only, marks current session and Removable=true.
	localItems := buildAIHistoryItems("agy", "s1", nil, false, local)
	if len(localItems) != 2 {
		t.Fatalf("local history len = %d, want 2 (%+v)", len(localItems), localItems)
	}
	if localItems[0].SessionID != "s2" || localItems[0].Current || !localItems[0].Removable {
		t.Errorf("localItems[0] = %+v, want s2 Current=false Removable=true", localItems[0])
	}
	if localItems[1].SessionID != "s1" || !localItems[1].Current || !localItems[1].Removable {
		t.Errorf("localItems[1] = %+v, want s1 Current=true Removable=true", localItems[1])
	}

	// 3. Generation discarding & closed popover discarding in aiHistoryState.
	var st aiHistoryState
	st.open = true
	st.loading = true
	g1 := st.nextGen()
	g2 := st.nextGen()

	if applied := st.applyResult(g1, items, true, nil); applied {
		t.Fatal("stale generation g1 must be discarded")
	}
	if !st.loading || len(st.items) != 0 {
		t.Fatalf("stale result mutated state: loading=%v items=%+v", st.loading, st.items)
	}
	if applied := st.applyResult(g2, localItems, false, nil); !applied {
		t.Fatal("current generation g2 should be applied")
	}
	if st.loading || st.canResume || len(st.items) != 2 {
		t.Fatalf("state after g2: loading=%v canResume=%v items=%d", st.loading, st.canResume, len(st.items))
	}

	// Error updates errMsg and clears items.
	g3 := st.nextGen()
	if applied := st.applyResult(g3, nil, true, errors.New("rpc failed")); !applied || st.errMsg != "rpc failed" || len(st.items) != 0 {
		t.Fatalf("error result not applied properly: applied=%v errMsg=%q items=%d", applied, st.errMsg, len(st.items))
	}

	// Closed popover rejects even matching generation.
	st.open = false
	g4 := st.nextGen()
	if applied := st.applyResult(g4, items, true, nil); applied {
		t.Fatal("closed history popover must discard results")
	}
}
