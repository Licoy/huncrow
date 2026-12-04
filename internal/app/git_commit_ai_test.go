package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/commitmsg"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func newCommitAITestWorkbench(t *testing.T) *Workbench {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.Open(dir, workspace.Options{})
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	w := New(Options{StateDir: t.TempDir(), HomeDir: dir, SkipOnboarding: true, Environ: func() []string { return nil }})
	t.Cleanup(w.shutdown)
	w.ws = ws
	w.trust.ctx, w.trust.cancel = context.WithCancel(context.Background())
	w.set.AIEnabled = true
	w.set.AICommitMessage = settings.AICommitMessage{
		Backend:  settings.AICommitBackendProvider,
		Provider: "openai",
		Model:    "gpt-4.1-mini",
	}
	w.set.AIProviders = map[string]settings.AIProvider{
		"openai": {
			Name:    "OpenAI",
			Format:  settings.AIProviderFormatChat,
			BaseURL: "https://api.openai.com/v1",
			Model:   "gpt-4.1-mini",
		},
	}
	w.aiAgents.loaded = true

	rs := &repoState{
		repo:    &gitx.Repo{},
		gen:     1,
		ctx:     w.trust.ctx,
		real:    dir,
		loaded:  true,
		hasLast: true,
		staged:  1,
		tracked: 1,
		status: gitx.Status{
			Head: "abc1234",
			Files: []gitx.FileStatus{
				{Path: "main.go", Index: 'M', Worktree: '.'},
			},
		},
	}
	w.git.init()
	w.git.repoState = rs
	w.git.repos[rs.key()] = rs
	return w
}

func TestCommitAIStateLifecycle(t *testing.T) {
	t.Run("availability checks", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)

		// 1. Restricted mode (untrusted workspace)
		savedCtx := w.trust.ctx
		w.trust.ctx = nil
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAIRestricted() {
			t.Fatalf("restricted availability = %+v, want %q", avail, locales.GitCommitAIRestricted())
		}
		w.trust.ctx = savedCtx

		// 2. AI disabled
		w.set.AIEnabled = false
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAIDisabled() {
			t.Fatalf("AI disabled availability = %+v, want %q", avail, locales.GitCommitAIDisabled())
		}
		w.set.AIEnabled = true

		// 3. Conflicts / integration operation
		w.git.repoState.conflicts = 1
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitConflicted() {
			t.Fatalf("conflict availability = %+v, want %q", avail, locales.GitCommitConflicted())
		}
		w.git.repoState.conflicts = 0
		w.git.repoState.status.Operation = gitx.Operation{Kind: gitx.OpMerge}
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitOperationInProgress() {
			t.Fatalf("merge op availability = %+v, want %q", avail, locales.GitOperationInProgress())
		}
		w.git.repoState.status.Operation = gitx.Operation{}

		// 4. No changes & amend without HEAD
		w.git.repoState.staged, w.git.repoState.tracked = 0, 0
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAINoChanges() {
			t.Fatalf("no changes availability = %+v, want %q", avail, locales.GitCommitAINoChanges())
		}
		w.git.repoState.hasLast = false
		w.git.commitOptions.Amend = true
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAINoChanges() {
			t.Fatalf("amend without last commit = %+v, want %q", avail, locales.GitCommitAINoChanges())
		}
		w.git.commitOptions.Amend = false
		w.git.repoState.hasLast = true
		w.git.repoState.staged, w.git.repoState.tracked = 1, 1

		// 5. ACP detecting state
		w.set.AICommitMessage = settings.AICommitMessage{Backend: settings.AICommitBackendACP}
		w.aiAgents.started = true
		w.aiAgents.loaded = false
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAIDetectingAgents() {
			t.Fatalf("ACP detecting availability = %+v, want %q", avail, locales.GitCommitAIDetectingAgents())
		}
		w.aiAgents.loaded = true

		// 6. ACP unavailable agent reasons
		cases := []struct {
			status agents.Status
			want   string
		}{
			{agents.MissingCLI, locales.GitCommitAIErrAgentMissingCLI()},
			{agents.MissingAdapter, locales.GitCommitAIErrAgentMissingAdapter()},
			{agents.NeedsNode, locales.GitCommitAIErrAgentNeedsNode()},
			{agents.Disabled, locales.GitCommitAIErrAgentDisabled()},
			{agents.Invalid, locales.GitCommitAIErrAgentInvalid()},
		}
		for _, tc := range cases {
			w.set.AICommitMessage = settings.AICommitMessage{Backend: settings.AICommitBackendACP, Agent: "codex"}
			w.aiAgents.agents = []agents.Agent{{ID: "codex", Name: "Codex", Status: tc.status}}
			if avail := w.commitAIAvailability(); avail.ok || avail.reason != tc.want {
				t.Fatalf("agent status %v availability = %+v, want %q", tc.status, avail, tc.want)
			}
		}

		// Provider configuration errors
		w.set.AICommitMessage = settings.AICommitMessage{Backend: settings.AICommitBackendProvider, Provider: "deleted"}
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAIErrProviderMissing() {
			t.Fatalf("missing provider = %+v, want %q", avail, locales.GitCommitAIErrProviderMissing())
		}
		w.set.AIProviders["nomodel"] = settings.AIProvider{Name: "NoModel", BaseURL: "https://example.com/v1"}
		w.set.AICommitMessage = settings.AICommitMessage{Backend: settings.AICommitBackendProvider, Provider: "nomodel"}
		if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAIErrModelMissing() {
			t.Fatalf("missing model = %+v, want %q", avail, locales.GitCommitAIErrModelMissing())
		}

		// 7. Ready with empty draft
		w.set.AICommitMessage = settings.AICommitMessage{Backend: settings.AICommitBackendProvider, Provider: "openai"}
		w.git.msg = ""
		avail := w.commitAIAvailability()
		if !avail.ok || avail.reason != "" || avail.target.DisplayName != "OpenAI" {
			t.Fatalf("ready availability = %+v", avail)
		}
	})

	t.Run("start, cancel, restart, success with restore and coverage", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		updates := make(chan func(), 4)
		w.updateFn = func(fn func()) { updates <- fn }

		canceledCh := make(chan context.Context, 4)
		releaseCh := make(chan struct{})
		w.git.commitEditor.ai.generateFn = func(ctx context.Context, _ commitmsg.Request, _ commitmsg.TargetSpec) (commitmsg.Draft, error) {
			canceledCh <- ctx
			select {
			case <-ctx.Done():
				return commitmsg.Draft{}, ctx.Err()
			case <-releaseCh:
				return commitmsg.Draft{
					Message: "feat: add AI commit generation\n\nWire state machine and banner.",
					Coverage: []commitmsg.Coverage{
						{RepoName: "huncrow", Files: 4, SummaryOnly: 1, Partial: 1, Unlisted: 0},
					},
				}, nil
			}
		}

		// Start #1 with prior manual draft, then restart #2 -> #1 must be canceled.
		w.git.msg = "manual wip draft"
		w.startCommitAIGenerate()
		st := &w.git.commitEditor.ai
		if !st.running || st.targetName != "OpenAI" {
			t.Fatalf("after start #1: running=%v target=%q", st.running, st.targetName)
		}
		ctx1 := <-canceledCh
		req1 := st.activeReqID

		// Trigger #2 while #1 is running: cancels #1 and advances request ID.
		w.startCommitAIGenerate()
		if ctx1.Err() == nil {
			t.Fatal("restarting generation did not cancel previous context")
		}
		if st.activeReqID <= req1 || !st.running {
			t.Fatalf("after start #2: reqID=%d (prev %d), running=%v", st.activeReqID, req1, st.running)
		}
		ctx2 := <-canceledCh

		// Explicit cancel silently returns to idle and preserves draft.
		w.cancelCommitAIGeneration()
		if ctx2.Err() == nil || st.running || st.hasErrorBanner() || w.git.msg != "manual wip draft" {
			t.Fatalf("after cancel: ctxErr=%v running=%v hasErr=%v msg=%q", ctx2.Err(), st.running, st.hasErrorBanner(), w.git.msg)
		}

		// Drain canceled callbacks to verify they are ignored.
		for range 2 {
			(<-updates)()
		}
		if st.hasErrorBanner() || w.git.msg != "manual wip draft" {
			t.Fatalf("stale canceled callbacks mutated state: hasErr=%v msg=%q", st.hasErrorBanner(), w.git.msg)
		}

		// Start #3 and let it complete.
		w.startCommitAIGenerate()
		<-canceledCh
		close(releaseCh)
		(<-updates)()
		if st.running {
			t.Fatal("expected running=false immediately when result arrives")
		}
		if st.pending == nil || w.git.msg != "manual wip draft" {
			t.Fatalf("expected deferred pending result before commitBox sync: pending=%v msg=%q", st.pending != nil, w.git.msg)
		}
		if !w.flushPendingCommitAI() {
			t.Fatal("expected flushPendingCommitAI to apply generated message")
		}

		if st.running || st.pending != nil {
			t.Fatal("expected idle state after flush")
		}
		if w.git.msg != "feat: add AI commit generation\n\nWire state machine and banner." {
			t.Fatalf("generated msg = %q", w.git.msg)
		}
		if !w.git.commitEditor.edited || !w.git.focusMsg {
			t.Fatalf("expected edited=true and focusMsg=true, got edited=%v focusMsg=%v", w.git.commitEditor.edited, w.git.focusMsg)
		}
		if st.prevDraft != "manual wip draft" || !st.hasSuccessBanner() {
			t.Fatalf("expected prevDraft and success banner, got prevDraft=%q hasBanner=%v", st.prevDraft, st.hasSuccessBanner())
		}
		if !slices.Contains(w.git.commitEditor.local, "manual wip draft") {
			t.Fatalf("previous draft not remembered in commit history: %v", w.git.commitEditor.local)
		}
		if !commitAIHasOmissions(st.coverage) {
			t.Fatal("expected coverage omission flag")
		}
		if tip := commitAICoverageTooltip(st.coverage); !strings.Contains(tip, "huncrow") {
			t.Fatalf("coverage tooltip missing repo name: %q", tip)
		}

		// Restore original draft.
		w.restoreCommitAIDraft()
		if w.git.msg != "manual wip draft" || st.prevDraft != "" || st.hasSuccessBanner() {
			t.Fatalf("after restore: msg=%q prevDraft=%q hasBanner=%v", w.git.msg, st.prevDraft, st.hasSuccessBanner())
		}
	})

	t.Run("invalidation triggers cancel in-flight generation", func(t *testing.T) {
		triggers := []struct {
			name string
			fire func(w *Workbench)
		}{
			{"commit start", func(w *Workbench) { w.git.commitAttemptStarted() }},
			{"commit early return (empty draft)", func(w *Workbench) {
				w.git.msg = ""
				w.commit(commitPlain)
			}},
			{"commit early return (invalid author)", func(w *Workbench) {
				w.git.msg = "valid msg"
				w.git.commitOptions.Author = "not-an-email"
				w.commit(commitPlain)
			}},
			{"restoreFor before async completes", func(w *Workbench) {
				w.restoreFor(w.git.repoState, gitx.Undo{})
			}},
			{"applyGitLinesFor when accepted", func(w *Workbench) {
				w.git.repoState.wsRoot = w.git.repoState.real
				w.applyGitLinesFor(w.git.repoState, gitLineRequest{
					file: filepath.Join(w.git.repoState.real, "main.go"),
				}, func() bool { return false }, func() {})
			}},
			{"amend toggle", func(w *Workbench) { w.setCommitAmend(true) }},
			{"repo switch/close", func(w *Workbench) { w.git.commitEditor.closeRepo() }},
			{"scope bump", func(w *Workbench) { w.bumpCommitAIScope() }},
			{"status scope change", func(w *Workbench) {
				w.git.repoState.status.Files = append(w.git.repoState.status.Files, gitx.FileStatus{Path: "other.go", Index: 'A', Worktree: '.'})
				w.reconcileCommitAIScope()
			}},
			{"AI disabled via settings", func(w *Workbench) {
				next := w.set.Clone()
				next.AIEnabled = false
				w.applySettings(next)
			}},
			{"revoke trust", func(w *Workbench) { w.revokeWorkspaceTrust() }},
			{"window shutdown", func(w *Workbench) { w.shutdown() }},
		}
		for _, tc := range triggers {
			t.Run(tc.name, func(t *testing.T) {
				w := newCommitAITestWorkbench(t)
				started := make(chan context.Context, 1)
				w.git.commitEditor.ai.generateFn = func(ctx context.Context, _ commitmsg.Request, _ commitmsg.TargetSpec) (commitmsg.Draft, error) {
					started <- ctx
					<-ctx.Done()
					return commitmsg.Draft{}, ctx.Err()
				}
				w.startCommitAIGenerate()
				ctx := <-started
				reqBefore := w.git.commitEditor.ai.activeReqID
				if reqBefore == 0 {
					t.Fatal("expected non-zero activeReqID")
				}

				tc.fire(w)

				if ctx.Err() == nil {
					t.Fatalf("%s did not cancel in-flight context", tc.name)
				}
				if w.git.commitEditor.ai.running {
					t.Fatalf("%s left running=true", tc.name)
				}
				if w.git.commitEditor.ai.activeReqID != 0 {
					t.Fatalf("%s left activeReqID=%d, want 0", tc.name, w.git.commitEditor.ai.activeReqID)
				}
			})
		}
	})
}

func TestCommitAIScopeFingerprint(t *testing.T) {
	makeRepo := func(root, head string, gen uint64, staged, tracked int, files []gitx.FileStatus) *repoState {
		return &repoState{
			repo:    &gitx.Repo{},
			real:    root,
			gen:     gen,
			staged:  staged,
			tracked: tracked,
			status:  gitx.Status{Head: head, Files: files},
		}
	}
	baseRepo := makeRepo("/repo-a", "1111", 1, 1, 1, []gitx.FileStatus{
		{Path: "a.go", Index: 'M', Worktree: 'M'},
	})
	basePlan := computeCommitPlan([]*repoState{baseRepo}, baseRepo, false)
	baseFP := commitAIScopeFingerprint(basePlan, false, 0)

	// Identical inputs yield identical fingerprint.
	if same := commitAIScopeFingerprint(basePlan, false, 0); same != baseFP {
		t.Fatalf("identical inputs produced different fingerprints: %q vs %q", same, baseFP)
	}

	// Changing commitAll
	allPlan := basePlan
	allPlan.commitAll = true
	if fp := commitAIScopeFingerprint(allPlan, false, 0); fp == baseFP {
		t.Fatal("commitAll change did not change fingerprint")
	}

	// Changing amend
	if fp := commitAIScopeFingerprint(basePlan, true, 0); fp == baseFP {
		t.Fatal("amend change did not change fingerprint")
	}

	// Incrementing scopeSeq (e.g. hunk stage on MM file where status codes stay MM)
	if fp := commitAIScopeFingerprint(basePlan, false, 1); fp == baseFP {
		t.Fatal("scopeSeq change did not change fingerprint")
	}

	// Changing head
	rHead := makeRepo("/repo-a", "2222", 1, 1, 1, baseRepo.status.Files)
	if fp := commitAIScopeFingerprint(computeCommitPlan([]*repoState{rHead}, rHead, false), false, 0); fp == baseFP {
		t.Fatal("HEAD change did not change fingerprint")
	}

	// Changing rs.gen
	rGen := makeRepo("/repo-a", "1111", 2, 1, 1, baseRepo.status.Files)
	if fp := commitAIScopeFingerprint(computeCommitPlan([]*repoState{rGen}, rGen, false), false, 0); fp == baseFP {
		t.Fatal("repo gen change did not change fingerprint")
	}

	// Changing staged/tracked counts
	rCounts := makeRepo("/repo-a", "1111", 1, 2, 1, baseRepo.status.Files)
	if fp := commitAIScopeFingerprint(computeCommitPlan([]*repoState{rCounts}, rCounts, false), false, 0); fp == baseFP {
		t.Fatal("staged count change did not change fingerprint")
	}

	// Changing file status fields (OrigPath / Index / Worktree / Conflict)
	fileMutations := [][]gitx.FileStatus{
		{{Path: "b.go", Index: 'M', Worktree: 'M'}},
		{{Path: "a.go", OrigPath: "old.go", Index: 'R', Worktree: '.'}},
		{{Path: "a.go", Index: 'M', Worktree: '.'}},
		{{Path: "a.go", Index: 'M', Worktree: 'M', Conflict: true}},
	}
	for i, files := range fileMutations {
		r := makeRepo("/repo-a", "1111", 1, 1, 1, files)
		if fp := commitAIScopeFingerprint(computeCommitPlan([]*repoState{r}, r, false), false, 0); fp == baseFP {
			t.Errorf("file mutation #%d did not change fingerprint", i)
		}
	}

	// Changing Operation.Kind without changing HEAD, gen, or files
	rOp := makeRepo("/repo-a", "1111", 1, 1, 1, baseRepo.status.Files)
	rOp.status.Operation = gitx.Operation{Kind: gitx.OpMerge}
	if fp := commitAIScopeFingerprint(computeCommitPlan([]*repoState{rOp}, rOp, false), false, 0); fp == baseFP {
		t.Fatal("Operation.Kind change did not change fingerprint")
	}

	// Adding a second repository
	r2 := makeRepo("/repo-b", "9999", 2, 1, 1, []gitx.FileStatus{{Path: "sub.go", Index: 'A', Worktree: '.'}})
	if fp := commitAIScopeFingerprint(computeCommitPlan([]*repoState{baseRepo, r2}, baseRepo, false), false, 0); fp == baseFP {
		t.Fatal("multi-repo addition did not change fingerprint")
	}
}

func TestCommitAIDraftProtection(t *testing.T) {
	runCase := func(t *testing.T, name string, mutate func(w *Workbench), wantMsg string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			w := newCommitAITestWorkbench(t)
			w.git.msg = "initial"
			w.git.commitEditor.local = []string{"history-1"}

			st := &w.git.commitEditor.ai
			fp := w.currentCommitAIScopeFingerprint()
			reqID := w.nextCommitAIReqID()
			startRev := st.draftRev
			st.activeReqID = reqID
			st.running = true
			st.scopeFP = fp
			st.startDraftRev = startRev

			mutate(w)

			w.deliverCommitAIResult(reqID, fp, startRev, commitmsg.Draft{Message: "late AI draft"}, nil)
			applied := w.flushPendingCommitAI()
			if applied {
				t.Fatalf("%s: late AI result was unexpectedly applied", name)
			}
			if w.git.msg != wantMsg {
				t.Fatalf("%s: msg = %q, want %q", name, w.git.msg, wantMsg)
			}
			if st.running || st.pending != nil {
				t.Fatalf("%s: running=%v pending=%v remained active", name, st.running, st.pending != nil)
			}
		})
	}

	runCase(t, "manual edit via noteUserDraftEdited", func(w *Workbench) {
		w.git.msg = "user typing now"
		w.git.commitEditor.noteUserDraftEdited()
	}, "user typing now")

	runCase(t, "chooseCommitMessage", func(w *Workbench) {
		w.git.chooseCommitMessage("picked from history")
	}, "picked from history")

	runCase(t, "cycleCommitMessage", func(w *Workbench) {
		w.git.cycleCommitMessage(-1)
	}, "history-1")

	runCase(t, "setCommitAmend", func(w *Workbench) {
		w.setCommitAmend(true)
	}, "initial")

	runCase(t, "scope changed before late result", func(w *Workbench) {
		w.git.commitEditor.ai.bumpScopeSeq()
	}, "initial")

	// Editing after a successful generation dismisses the restore banner.
	w := newCommitAITestWorkbench(t)
	w.git.msg = "old draft"
	st := &w.git.commitEditor.ai
	fp := w.currentCommitAIScopeFingerprint()
	reqID := w.nextCommitAIReqID()
	st.activeReqID = reqID
	st.running = true
	st.scopeFP = fp
	st.startDraftRev = st.draftRev
	w.deliverCommitAIResult(reqID, fp, st.startDraftRev, commitmsg.Draft{Message: "ai message"}, nil)
	if !w.flushPendingCommitAI() {
		t.Fatal("expected initial generation to apply on flush")
	}
	if !st.hasSuccessBanner() {
		t.Fatal("expected success banner after overwriting non-empty draft")
	}
	w.git.commitEditor.ai.noteDraftEdited()
	if st.hasSuccessBanner() || st.prevDraft != "" {
		t.Fatal("manual edit did not clear success/restore banner")
	}
}

func TestCommitAIErrorMapping(t *testing.T) {
	tests := []struct {
		name             string
		err              error
		wantKind         commitmsg.ErrorKind
		wantBanner       bool
		wantAISettings   bool
		wantRetry        bool
		wantProxySetting bool
		wantDetailSub    string
		forbidDetailSub  string
	}{
		{
			name:           "not configured",
			err:            commitmsg.ErrNotConfigured,
			wantKind:       commitmsg.ErrKindNotConfigured,
			wantBanner:     true,
			wantAISettings: true,
		},
		{
			name:           "missing API key",
			err:            llm.ErrSecretNotFound,
			wantKind:       commitmsg.ErrKindNotConfigured,
			wantBanner:     true,
			wantAISettings: true,
			wantDetailSub:  locales.GitCommitAIErrSecretMissing(),
		},
		{
			name:           "HTTP 401 auth required",
			err:            &llm.APIError{Status: http.StatusUnauthorized, Message: "unauthorized"},
			wantKind:       commitmsg.ErrKindAuthRequired,
			wantBanner:     true,
			wantAISettings: true,
			wantDetailSub:  "401",
		},
		{
			name:           "ACP auth required",
			err:            &agents.AuthRequiredError{AgentID: "codex"},
			wantKind:       commitmsg.ErrKindAuthRequired,
			wantBanner:     true,
			wantAISettings: true,
			wantDetailSub:  locales.GitCommitAIErrACPAuthRequired(),
		},
		{
			name:             "HTTP 500 server error shows only retry",
			err:              &llm.APIError{Status: http.StatusInternalServerError, Message: "internal server error"},
			wantKind:         commitmsg.ErrKindNetwork,
			wantBanner:       true,
			wantRetry:        true,
			wantProxySetting: false,
			wantDetailSub:    "HTTP 500",
		},
		{
			name:             "HTTP 429 rate limit shows only retry",
			err:              &llm.APIError{Status: http.StatusTooManyRequests, Message: "too many requests"},
			wantKind:         commitmsg.ErrKindNetwork,
			wantBanner:       true,
			wantRetry:        true,
			wantProxySetting: false,
			wantDetailSub:    "HTTP 429",
		},
		{
			name:             "proxy network error shows retry and proxy settings",
			err:              &netproxy.Error{Kind: netproxy.KindConfig, StatusCode: http.StatusProxyAuthRequired},
			wantKind:         commitmsg.ErrKindNetwork,
			wantBanner:       true,
			wantRetry:        true,
			wantProxySetting: true,
			wantDetailSub:    "407",
		},
		{
			name:             "connection error shows retry and proxy settings",
			err:              &net.DNSError{Err: "no such host", Name: "api.example.com"},
			wantKind:         commitmsg.ErrKindNetwork,
			wantBanner:       true,
			wantRetry:        true,
			wantProxySetting: true,
		},
		{
			name:       "timeout",
			err:        context.DeadlineExceeded,
			wantKind:   commitmsg.ErrKindTimeout,
			wantBanner: true,
			wantRetry:  true,
		},
		{
			name:       "no changes",
			err:        gitx.ErrNoCommitChanges,
			wantKind:   commitmsg.ErrKindNoChanges,
			wantBanner: true,
		},
		{
			name:          "git input too large",
			err:           commitmsg.ErrInputTooLarge,
			wantKind:      commitmsg.ErrKindGit,
			wantBanner:    true,
			wantDetailSub: locales.GitCommitAIErrInputTooLarge(),
		},
		{
			name:       "bad output",
			err:        commitmsg.ErrEmptyOutput,
			wantKind:   commitmsg.ErrKindBadOutput,
			wantBanner: true,
			wantRetry:  true,
		},
		{
			name:            "unknown error scrubs raw text",
			err:             errors.New("sk-secret-key-12345 diff --git a/secret.txt"),
			wantKind:        commitmsg.ErrKindUnknown,
			wantBanner:      true,
			wantRetry:       true,
			forbidDetailSub: "sk-secret-key",
		},
		{
			name:       "canceled stays silent",
			err:        context.Canceled,
			wantKind:   commitmsg.ErrKindCanceled,
			wantBanner: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newCommitAITestWorkbench(t)
			w.git.msg = "keep my draft"
			st := &w.git.commitEditor.ai
			fp := w.currentCommitAIScopeFingerprint()
			reqID := w.nextCommitAIReqID()
			st.activeReqID = reqID
			st.running = true
			st.scopeFP = fp
			st.startDraftRev = st.draftRev

			w.deliverCommitAIResult(reqID, fp, st.startDraftRev, commitmsg.Draft{}, tc.err)
			applied := w.flushPendingCommitAI()
			if applied {
				t.Fatal("error should never apply a draft")
			}
			if w.git.msg != "keep my draft" {
				t.Fatalf("error overwrote draft: %q", w.git.msg)
			}
			if st.hasErrorBanner() != tc.wantBanner {
				t.Fatalf("hasErrorBanner = %v, want %v", st.hasErrorBanner(), tc.wantBanner)
			}
			if !tc.wantBanner {
				return
			}
			if st.errKind != tc.wantKind {
				t.Fatalf("errKind = %v, want %v", st.errKind, tc.wantKind)
			}
			view := commitAIErrorViewFor(st.errKind, st.errDetail, st.errShowProxy)
			if view.headline == "" {
				t.Fatal("error banner headline is empty")
			}
			if view.showAISettings != tc.wantAISettings || view.showRetry != tc.wantRetry || view.showProxySetting != tc.wantProxySetting {
				t.Fatalf("actions = (ai=%v, retry=%v, proxy=%v), want (ai=%v, retry=%v, proxy=%v)",
					view.showAISettings, view.showRetry, view.showProxySetting,
					tc.wantAISettings, tc.wantRetry, tc.wantProxySetting)
			}
			if tc.wantDetailSub != "" && !strings.Contains(view.detail, tc.wantDetailSub) {
				t.Fatalf("detail = %q, want substring %q", view.detail, tc.wantDetailSub)
			}
			if tc.forbidDetailSub != "" && strings.Contains(view.detail, tc.forbidDetailSub) {
				t.Fatalf("detail leaked sensitive text: %q", view.detail)
			}
		})
	}

	// Verify banner settings jump helpers navigate to the right settings targets.
	w := newCommitAITestWorkbench(t)
	w.openAICommitSettings()
	if w.page.cat != catAI || w.page.revealKey != "ai.commitMessage" || w.page.filter != "" {
		t.Fatalf("openAICommitSettings target = (cat=%v, reveal=%q, filter=%q)", w.page.cat, w.page.revealKey, w.page.filter)
	}
	w.openProxySettings()
	if w.page.cat != catProxy || w.page.filter != "" {
		t.Fatalf("openProxySettings target = (cat=%v, filter=%q)", w.page.cat, w.page.filter)
	}
}

func TestCommitAIReworkDeferredSyncRace(t *testing.T) {
	t.Run("unsynced native edit before next frame drops AI result", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		w.git.msg = "wip"
		st := &w.git.commitEditor.ai
		fp := w.currentCommitAIScopeFingerprint()
		reqID := w.nextCommitAIReqID()
		startRev := st.draftRev
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = startRev

		// Result lands between frames while native input has not yet synced into g.msg.
		if queued := w.deliverCommitAIResult(reqID, fp, startRev, commitmsg.Draft{Message: "feat: late ai"}, nil); !queued {
			t.Fatal("expected delivery to queue pending result")
		}
		if st.pending == nil || st.running || w.git.msg != "wip" {
			t.Fatalf("unexpected state while deferred: pending=%v running=%v msg=%q", st.pending != nil, st.running, w.git.msg)
		}

		// Next frame: TextAreaBase syncs the user's unsynced native typing into g.msg first.
		w.git.msg = "wip + user typing"
		w.git.commitEditor.noteUserDraftEdited()

		// Then commitBox flushes the pending result -> must discard AI draft and keep user typing.
		if applied := w.flushPendingCommitAI(); applied {
			t.Fatal("pending AI result overwrote unsynced user typing")
		}
		if w.git.msg != "wip + user typing" {
			t.Fatalf("g.msg = %q, want %q", w.git.msg, "wip + user typing")
		}
		if st.running || st.pending != nil || st.hasSuccessBanner() || st.hasErrorBanner() {
			t.Fatalf("unexpected post-flush state: running=%v pending=%v ok=%v err=%v",
				st.running, st.pending != nil, st.hasSuccessBanner(), st.hasErrorBanner())
		}
	})

	t.Run("unsynced native input -> hide Git panel -> result arrives -> re-show panel drops AI result", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		w.leftOpen = true
		w.view = viewGit
		w.git.msg = "wip"
		st := &w.git.commitEditor.ai
		fp := w.currentCommitAIScopeFingerprint()
		reqID := w.nextCommitAIReqID()
		startRev := st.draftRev
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = startRev

		// User types natively (not yet synced to g.msg), then native menu hides the left panel before next build.
		w.leftOpen = false

		// Generation result arrives while panel is hidden: must NOT write g.msg directly, and must end running.
		if queued := w.deliverCommitAIResult(reqID, fp, startRev, commitmsg.Draft{Message: "feat: hidden panel result"}, nil); !queued {
			t.Fatal("expected delivery while hidden to queue pending result")
		}
		if st.running {
			t.Fatal("running remained true while panel was hidden; button would be stuck")
		}
		if st.pending == nil || w.git.msg != "wip" {
			t.Fatalf("expected result deferred in pending without writing g.msg: pending=%v msg=%q", st.pending != nil, w.git.msg)
		}

		// User re-opens Git panel: TextAreaBase syncs the unsynced native input before flushPendingCommitAI runs.
		w.leftOpen = true
		w.git.msg = "wip + typed before hide"
		w.git.commitEditor.noteUserDraftEdited()

		if applied := w.flushPendingCommitAI(); applied {
			t.Fatal("deferred result overwrote unsynced input after panel re-show")
		}
		if w.git.msg != "wip + typed before hide" || st.pending != nil || st.hasSuccessBanner() {
			t.Fatalf("unexpected state after re-show: msg=%q pending=%v banner=%v", w.git.msg, st.pending != nil, st.hasSuccessBanner())
		}
	})

	t.Run("hidden panel result ends running and allows new request to replace pending", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		updates := make(chan func(), 4)
		w.updateFn = func(fn func()) { updates <- fn }
		w.leftOpen = false
		w.view = viewGit
		w.git.msg = "old draft"

		replies := []string{"feat: first hidden", "feat: second fresher"}
		idx := 0
		w.git.commitEditor.ai.generateFn = func(_ context.Context, _ commitmsg.Request, _ commitmsg.TargetSpec) (commitmsg.Draft, error) {
			msg := replies[idx]
			idx++
			return commitmsg.Draft{Message: msg}, nil
		}

		// Request #1 completes while Git panel is hidden.
		w.startCommitAIGenerate()
		(<-updates)()
		st := &w.git.commitEditor.ai
		if st.running || st.pending == nil || w.git.msg != "old draft" {
			t.Fatalf("after hidden #1: running=%v pending=%v msg=%q", st.running, st.pending != nil, w.git.msg)
		}
		if avail := w.commitAIAvailability(); !avail.ok {
			t.Fatalf("should be able to trigger generation again while pending: %+v", avail)
		}

		// User starts request #2 before panel re-opens -> invalidates old pending and runs fresh request.
		w.startCommitAIGenerate()
		if !st.running || st.pending != nil {
			t.Fatalf("starting #2 should clear old pending and enter running: running=%v pending=%v", st.running, st.pending != nil)
		}
		(<-updates)()
		if st.running || st.pending == nil || st.pending.draft.Message != "feat: second fresher" {
			t.Fatalf("after hidden #2: running=%v pending=%+v", st.running, st.pending)
		}

		// Re-show panel -> flush applies request #2 (never #1).
		w.leftOpen = true
		if applied := w.flushPendingCommitAI(); !applied {
			t.Fatal("expected request #2 pending result to apply on re-show")
		}
		if w.git.msg != "feat: second fresher" || st.prevDraft != "old draft" || st.pending != nil {
			t.Fatalf("after flush: msg=%q prev=%q pending=%v", w.git.msg, st.prevDraft, st.pending != nil)
		}
	})

	t.Run("hidden panel pending result is discarded when Git scope changes before re-show", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		w.leftOpen = false
		w.git.msg = "keep"
		st := &w.git.commitEditor.ai
		fp := w.currentCommitAIScopeFingerprint()
		reqID := w.nextCommitAIReqID()
		startRev := st.draftRev
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = startRev

		w.deliverCommitAIResult(reqID, fp, startRev, commitmsg.Draft{Message: "feat: stale hidden"}, nil)
		if st.pending == nil {
			t.Fatal("expected pending result")
		}
		// Status changes while hidden, then reverts before re-show: reconcileCommitAIScope already dropped pending.
		origFiles := slices.Clone(w.git.repoState.status.Files)
		w.git.repoState.status.Files = append(w.git.repoState.status.Files, gitx.FileStatus{Path: "extra.go", Index: 'A', Worktree: '.'})
		w.reconcileCommitAIScope()
		w.git.repoState.status.Files = origFiles

		w.leftOpen = true
		if applied := w.flushPendingCommitAI(); applied || w.git.msg != "keep" {
			t.Fatalf("stale pending survived scope change while hidden: applied=%v msg=%q", applied, w.git.msg)
		}
	})

	t.Run("IME composition before flush drops AI result", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		w.git.msg = "wip"
		st := &w.git.commitEditor.ai
		fp := w.currentCommitAIScopeFingerprint()
		reqID := w.nextCommitAIReqID()
		startRev := st.draftRev
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = startRev

		w.deliverCommitAIResult(reqID, fp, startRev, commitmsg.Draft{Message: "feat: late ai"}, nil)
		// Simulate in.Composing() marking draft edited before committed text changes.
		st.noteDraftEdited()
		if applied := w.flushPendingCommitAI(); applied || w.git.msg != "wip" {
			t.Fatalf("IME composition did not block AI overwrite: applied=%v msg=%q", applied, w.git.msg)
		}
	})

	t.Run("no unsynced edit applies AI result on flush", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		w.git.msg = "old draft"
		st := &w.git.commitEditor.ai
		fp := w.currentCommitAIScopeFingerprint()
		reqID := w.nextCommitAIReqID()
		startRev := st.draftRev
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = startRev

		w.deliverCommitAIResult(reqID, fp, startRev, commitmsg.Draft{Message: "feat: generated"}, nil)
		if applied := w.flushPendingCommitAI(); !applied {
			t.Fatal("expected deferred result to apply when no edit synced")
		}
		if w.git.msg != "feat: generated" || st.prevDraft != "old draft" || st.running || st.pending != nil {
			t.Fatalf("unexpected state after accepted flush: msg=%q prev=%q running=%v pending=%v",
				w.git.msg, st.prevDraft, st.running, st.pending != nil)
		}
	})
}

func TestCommitAIReworkWindowLifetimeRequestID(t *testing.T) {
	w := newCommitAITestWorkbench(t)
	updates := make(chan func(), 4)
	w.updateFn = func(fn func()) { updates <- fn }

	started := make(chan context.Context, 4)
	release2 := make(chan struct{})
	callNum := 0
	w.git.commitEditor.ai.generateFn = func(ctx context.Context, _ commitmsg.Request, _ commitmsg.TargetSpec) (commitmsg.Draft, error) {
		callNum++
		n := callNum
		started <- ctx
		if n == 1 {
			<-ctx.Done()
			return commitmsg.Draft{Message: "stale workspace 1"}, nil
		}
		<-release2
		return commitmsg.Draft{Message: "fresh workspace 2"}, nil
	}

	// Workspace 1 starts request #1.
	w.startCommitAIGenerate()
	ctx1 := <-started
	req1 := w.git.commitEditor.ai.activeReqID

	// Simulate workspace switch zeroing commitEditor (as activateFolder / finishCloseFolder do).
	w.git.commitEditor.ai.invalidate()
	w.git.commitEditor = commitEditorState{}
	w.git.commitEditor.ai.generateFn = func(ctx context.Context, _ commitmsg.Request, _ commitmsg.TargetSpec) (commitmsg.Draft, error) {
		started <- ctx
		<-release2
		return commitmsg.Draft{Message: "fresh workspace 2"}, nil
	}
	if ctx1.Err() == nil {
		t.Fatal("workspace switch did not cancel workspace 1 request")
	}

	// Workspace 2 starts request #2 -> must receive a strictly larger request ID.
	w.startCommitAIGenerate()
	ctx2 := <-started
	req2 := w.git.commitEditor.ai.activeReqID
	if req2 <= req1 {
		t.Fatalf("request ID did not stay monotonic across commitEditor reset: req1=%d req2=%d", req1, req2)
	}

	// Stale callback from workspace 1 arrives while request #2 is in flight.
	(<-updates)()
	st := &w.git.commitEditor.ai
	if !st.running || st.activeReqID != req2 || st.cancel == nil || ctx2.Err() != nil {
		t.Fatalf("stale workspace 1 callback clobbered request #2: running=%v activeReqID=%d (want %d) cancelNil=%v ctx2Err=%v",
			st.running, st.activeReqID, req2, st.cancel == nil, ctx2.Err())
	}

	// Request #2 finishes cleanly and flushes after input sync.
	close(release2)
	(<-updates)()
	if st.running || st.pending == nil {
		t.Fatalf("request #2 did not transition to pending: running=%v pending=%v", st.running, st.pending != nil)
	}
	if !w.flushPendingCommitAI() || w.git.msg != "fresh workspace 2" || st.running {
		t.Fatalf("request #2 did not flush cleanly: msg=%q running=%v", w.git.msg, st.running)
	}
}

func TestCommitAIReworkMultiRepoAndConflicts(t *testing.T) {
	t.Run("active repo conflicts block generation even if another repo has staged changes", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		// Active repo A has only a conflict (e.g. stash pop without integration op).
		repoA := w.git.repoState
		repoA.staged, repoA.tracked, repoA.conflicts = 0, 0, 1
		repoA.status = gitx.Status{
			Head:  "aaa111",
			Files: []gitx.FileStatus{{Path: "conflict.go", Index: 'U', Worktree: 'U', Conflict: true}},
		}
		// Background repo B has staged changes.
		repoB := &repoState{
			repo:    &gitx.Repo{},
			gen:     2,
			ctx:     w.trust.ctx,
			real:    filepath.Join(repoA.real, "sub"),
			loaded:  true,
			hasLast: true,
			staged:  1,
			tracked: 1,
			status: gitx.Status{
				Head:  "bbb222",
				Files: []gitx.FileStatus{{Path: "sub.go", Index: 'M', Worktree: '.'}},
			},
		}
		w.git.repos[repoB.key()] = repoB

		avail := w.commitAIAvailability()
		if avail.ok || avail.reason != locales.GitCommitConflicted() {
			t.Fatalf("availability with active repo conflict = %+v, want %q", avail, locales.GitCommitConflicted())
		}
	})

	t.Run("background target repo entering operation invalidates reconcile and blocks late apply", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		repoA := w.git.repoState
		repoB := &repoState{
			repo:    &gitx.Repo{},
			gen:     2,
			ctx:     w.trust.ctx,
			real:    filepath.Join(repoA.real, "sub"),
			loaded:  true,
			hasLast: true,
			staged:  1,
			tracked: 1,
			status: gitx.Status{
				Head:  "bbb222",
				Files: []gitx.FileStatus{{Path: "sub.go", Index: 'M', Worktree: '.'}},
			},
		}
		w.git.repos[repoB.key()] = repoB

		// First check reconcileCommitAIScope invalidates when repoB enters OpRebase.
		st := &w.git.commitEditor.ai
		fp := w.currentCommitAIScopeFingerprint()
		reqID := w.nextCommitAIReqID()
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = st.draftRev

		repoB.status.Operation = gitx.Operation{Kind: gitx.OpRebase}
		w.reconcileCommitAIScope()
		if st.running {
			t.Fatal("reconcileCommitAIScope did not invalidate when background target entered OpRebase")
		}

		// Also verify flushPendingCommitAI rejects when background target is in OpMerge even without prior reconcile.
		repoB.status.Operation = gitx.Operation{}
		fp = w.currentCommitAIScopeFingerprint()
		reqID = w.nextCommitAIReqID()
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = st.draftRev

		repoB.status.Operation = gitx.Operation{Kind: gitx.OpMerge}
		w.deliverCommitAIResult(reqID, fp, st.startDraftRev, commitmsg.Draft{Message: "should reject"}, nil)
		if applied := w.flushPendingCommitAI(); applied {
			t.Fatal("flushPendingCommitAI applied draft while background target was in OpMerge")
		}
	})

	t.Run("applyDiscovery removing participating background repo invalidates in-flight generation", func(t *testing.T) {
		w := newCommitAITestWorkbench(t)
		repoA := w.git.repoState
		repoA.target = gitx.DiscoveredRepo{Root: repoA.real, Rel: "."}
		repoBDir := filepath.Join(repoA.real, "sub")
		repoB := &repoState{
			repo:    &gitx.Repo{},
			gen:     2,
			ctx:     w.trust.ctx,
			real:    repoBDir,
			target:  gitx.DiscoveredRepo{Root: repoBDir, Rel: "sub"},
			loaded:  true,
			hasLast: true,
			staged:  1,
			tracked: 1,
			status: gitx.Status{
				Head:  "bbb222",
				Files: []gitx.FileStatus{{Path: "sub.go", Index: 'M', Worktree: '.'}},
			},
		}
		w.git.repos[repoB.key()] = repoB
		w.git.activeRepo = repoA.target
		w.git.hasActiveRepo = true
		w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{repoA.target, repoB.target}}

		st := &w.git.commitEditor.ai
		fp := w.currentCommitAIScopeFingerprint()
		reqID := w.nextCommitAIReqID()
		st.activeReqID = reqID
		st.running = true
		st.scopeFP = fp
		st.startDraftRev = st.draftRev

		// Discovery now reports only repoA (background repoB disappeared while keeping repoA active).
		w.applyDiscovery(gitx.Discovery{Repos: []gitx.DiscoveredRepo{repoA.target}})
		if st.running {
			t.Fatal("applyDiscovery removing participating background repo did not invalidate in-flight generation")
		}
	})
}

func TestCommitAIReworkEscBlocker(t *testing.T) {
	w := newCommitAITestWorkbench(t)
	if w.hasCommitAIEscBlocker() {
		t.Fatal("expected no Esc blocker in idle state")
	}
	w.git.commitEditor.optionsOpen = true
	if !w.hasCommitAIEscBlocker() {
		t.Fatal("expected commit options popover to block Esc")
	}
	w.git.commitEditor.optionsOpen = false
	w.git.commitEditor.messagePicker = &commitMessagePicker{open: true}
	if !w.hasCommitAIEscBlocker() {
		t.Fatal("expected commit history popover to block Esc")
	}
	w.git.commitEditor.messagePicker = nil
	if w.hasCommitAIEscBlocker() {
		t.Fatal("expected Esc blocker cleared once popovers closed")
	}
}

func TestCommitAIReworkKeyStoreFastFail(t *testing.T) {
	rawErr := errors.New("keychain locked at /Users/alice/private.keydb")
	target := commitmsg.TargetSpec{
		Kind: commitmsg.BackendProvider,
		Provider: settings.AIProvider{
			CredentialRef: "cred-openai",
		},
	}
	_, err := resolveCommitAIKeyStore(target, func() (*llm.KeyStore, error) {
		return nil, rawErr
	})
	if !errors.Is(err, llm.ErrKeyStoreUnavailable) || !errors.Is(err, rawErr) {
		t.Fatalf("resolveCommitAIKeyStore err = %v, want wrapped ErrKeyStoreUnavailable + rawErr", err)
	}

	// End-to-end: when key store fails, Generate is never invoked and UI shows sanitized localized message.
	w := newCommitAITestWorkbench(t)
	updates := make(chan func(), 2)
	w.updateFn = func(fn func()) { updates <- fn }
	p := w.set.AIProviders["openai"]
	p.CredentialRef = "cred-openai"
	w.set.AIProviders["openai"] = p

	genCalled := false
	w.git.commitEditor.ai.keyStoreFn = func() (*llm.KeyStore, error) { return nil, rawErr }
	w.git.commitEditor.ai.generateFn = func(context.Context, commitmsg.Request, commitmsg.TargetSpec) (commitmsg.Draft, error) {
		genCalled = true
		return commitmsg.Draft{Message: "unexpected"}, nil
	}

	w.startCommitAIGenerate()
	(<-updates)()
	w.flushPendingCommitAI()

	if genCalled {
		t.Fatal("generateFn was called despite key store initialization failure")
	}
	st := &w.git.commitEditor.ai
	if !st.hasErrorBanner() || st.errKind != commitmsg.ErrKindNotConfigured {
		t.Fatalf("unexpected error state: hasBanner=%v kind=%v", st.hasErrorBanner(), st.errKind)
	}
	if st.errDetail != locales.GitCommitAIErrKeyStoreUnavailable() {
		t.Fatalf("errDetail = %q, want %q", st.errDetail, locales.GitCommitAIErrKeyStoreUnavailable())
	}
	if strings.Contains(st.errDetail, "private.keydb") || strings.Contains(st.errDetail, "alice") {
		t.Fatalf("errDetail leaked raw keystore error: %q", st.errDetail)
	}
}

func TestCommitAIReworkErrorLocalization(t *testing.T) {
	// Produce real errors from commitmsg.ResolveTarget for provider format and thought level.
	_, realFormatErr := commitmsg.ResolveTarget(commitmsg.ResolveInput{
		AIEnabled: true,
		Providers: map[string]settings.AIProvider{
			"local": {BaseURL: "http://127.0.0.1:11434/v1", Model: "m", Format: "completions"},
		},
		Config: settings.AICommitMessage{Backend: settings.AICommitBackendProvider, Provider: "local"},
	})
	if !errors.Is(realFormatErr, commitmsg.ErrProviderFormat) {
		t.Fatalf("ResolveTarget format err = %v, want ErrProviderFormat", realFormatErr)
	}
	_, realThoughtErr := commitmsg.ResolveTarget(commitmsg.ResolveInput{
		AIEnabled: true,
		Providers: map[string]settings.AIProvider{
			"local": {BaseURL: "http://127.0.0.1:11434/v1", Model: "m", Format: settings.AIProviderFormatChat},
		},
		Config: settings.AICommitMessage{Backend: settings.AICommitBackendProvider, Provider: "local", ThoughtLevel: "agent-defined"},
	})
	if !errors.Is(realThoughtErr, commitmsg.ErrProviderThoughtLevel) {
		t.Fatalf("ResolveTarget thought level err = %v, want ErrProviderThoughtLevel", realThoughtErr)
	}

	// Verify explicit locales.Messages across zh-Hans, zh-Hant, and en without
	// mutating process-global i18n locale callbacks.
	for _, lang := range []string{"zh-Hans", "zh-Hant", "en"} {
		t.Run(lang, func(t *testing.T) {
			msgs := locales.In(lang)
			cases := []struct {
				name string
				err  error
				want string
			}{
				{"real ResolveTarget invalid provider format", realFormatErr, msgs.GitCommitAIErrProviderFormat()},
				{"real ResolveTarget invalid thought level", realThoughtErr, msgs.GitCommitAIErrProviderThoughtLevel()},
				{"secret missing", llm.ErrSecretNotFound, msgs.GitCommitAIErrSecretMissing()},
				{"keystore unavailable", llm.ErrKeyStoreUnavailable, msgs.GitCommitAIErrKeyStoreUnavailable()},
				{"option unavailable", agents.ErrOptionUnavailable, msgs.GitCommitAIErrOptionUnavailable()},
				{"unsupported ACP version", acp.ErrUnsupportedVersion, msgs.GitCommitAIErrACPUnsupported()},
				{"input too large", commitmsg.ErrInputTooLarge, msgs.GitCommitAIErrInputTooLarge()},
				{"ACP auth required", &agents.AuthRequiredError{AgentID: "codex"}, msgs.GitCommitAIErrACPAuthRequired()},
				{"proxy HTTP status", &netproxy.Error{Kind: netproxy.KindConfig, StatusCode: 407}, msgs.GitCommitAIErrProxyHTTP(407)},
				{"proxy generic error", &netproxy.Error{Kind: netproxy.KindConfig}, msgs.GitCommitAIErrProxyFailed()},
				{"agent missing CLI", &commitmsg.UnavailableAgentError{Status: agents.MissingCLI}, msgs.GitCommitAIErrAgentMissingCLI()},
				{"remote HTTP 500 stays verbatim", &llm.APIError{Status: http.StatusInternalServerError, Message: "internal server error"}, "HTTP 500 · internal server error"},
				{"remote HTTP 401 stays verbatim", &llm.APIError{Status: http.StatusUnauthorized, Message: "unauthorized"}, "HTTP 401 · unauthorized"},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					if got := commitAIErrorDetailIn(msgs, tc.err); got != tc.want {
						t.Fatalf("commitAIErrorDetailIn(%q, %v) = %q, want %q", lang, tc.err, got, tc.want)
					}
				})
			}
			if got := commitAIResolveErrorReasonIn(msgs, realFormatErr); got != msgs.GitCommitAIErrProviderFormat() {
				t.Fatalf("resolve reason for format err = %q, want %q", got, msgs.GitCommitAIErrProviderFormat())
			}
			if got := commitAIResolveErrorReasonIn(msgs, realThoughtErr); got != msgs.GitCommitAIErrProviderThoughtLevel() {
				t.Fatalf("resolve reason for thought err = %q, want %q", got, msgs.GitCommitAIErrProviderThoughtLevel())
			}
		})
	}

	// Spot-check that controlled strings are genuinely Chinese in zh-Hans, not English.
	zh := locales.In("zh-Hans")
	if !strings.Contains(commitAIErrorDetailIn(zh, realFormatErr), "API 格式") {
		t.Fatalf("expected Chinese detail for ErrProviderFormat, got %q", commitAIErrorDetailIn(zh, realFormatErr))
	}
	if !strings.Contains(commitAIErrorDetailIn(zh, realThoughtErr), "思考深度") {
		t.Fatalf("expected Chinese detail for ErrProviderThoughtLevel, got %q", commitAIErrorDetailIn(zh, realThoughtErr))
	}
	if !strings.Contains(commitAIErrorDetailIn(zh, llm.ErrSecretNotFound), "密钥") {
		t.Fatalf("expected Chinese detail for ErrSecretNotFound, got %q", commitAIErrorDetailIn(zh, llm.ErrSecretNotFound))
	}
	if !strings.Contains(commitAIErrorDetailIn(zh, commitmsg.ErrInputTooLarge), "上限") {
		t.Fatalf("expected Chinese detail for ErrInputTooLarge, got %q", commitAIErrorDetailIn(zh, commitmsg.ErrInputTooLarge))
	}
	if !strings.Contains(commitAIErrorDetailIn(zh, &agents.AuthRequiredError{AgentID: "codex"}), "登录") {
		t.Fatalf("expected Chinese detail for ACP auth required, got %q", commitAIErrorDetailIn(zh, &agents.AuthRequiredError{AgentID: "codex"}))
	}

	// Verify commitAIAvailability surfaces real ResolveTarget format & thought-level errors.
	w := newCommitAITestWorkbench(t)
	badFmt := w.set.AIProviders["openai"]
	badFmt.Format = "completions"
	w.set.AIProviders["openai"] = badFmt
	if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAIErrProviderFormat() {
		t.Fatalf("availability with invalid format = %+v, want %q", avail, locales.GitCommitAIErrProviderFormat())
	}
	badFmt.Format = settings.AIProviderFormatChat
	w.set.AIProviders["openai"] = badFmt
	w.set.AICommitMessage.ThoughtLevel = "agent-defined"
	if avail := w.commitAIAvailability(); avail.ok || avail.reason != locales.GitCommitAIErrProviderThoughtLevel() {
		t.Fatalf("availability with invalid thought level = %+v, want %q", avail, locales.GitCommitAIErrProviderThoughtLevel())
	}
}

func TestActionNames(t *testing.T) {
	w := newCommitAITestWorkbench(t)
	const id = "git.generateCommitMessage"
	if !slices.Contains(keymap.Actions(), id) {
		t.Fatalf("keymap.Actions() missing %q", id)
	}
	if actionNames[id] == nil {
		t.Fatalf("actionNames missing %q", id)
	}
	if got := actionName(id); got == "" || got == id {
		t.Fatalf("actionName(%q) = %q", id, got)
	}
	if w.cmds[id] == nil {
		t.Fatalf("w.cmds missing %q", id)
	}
	for _, action := range keymap.Actions() {
		if actionNames[action] == nil || actionName(action) == action {
			t.Errorf("action %q missing localized display name", action)
		}
	}

	// Verify commit menu entry mirrors availability and shortcut.
	entries := w.commitMenuEntries()
	idx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Action == id })
	if idx < 0 {
		t.Fatalf("commitMenuEntries missing %q", id)
	}
	if entries[idx].Disabled || entries[idx].Label != locales.GitCommitAIGenerate() {
		t.Fatalf("enabled menu entry = %+v", entries[idx])
	}
	w.set.AIEnabled = false
	entries = w.commitMenuEntries()
	idx = slices.IndexFunc(entries, func(e menuEntry) bool { return e.Action == id })
	if idx < 0 || !entries[idx].Disabled || entries[idx].Tooltip != locales.GitCommitAIDisabled() {
		t.Fatalf("disabled menu entry = %+v, want tooltip %q", entries[idx], locales.GitCommitAIDisabled())
	}
}
