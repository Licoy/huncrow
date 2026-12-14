package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestGitSubmoduleStateTags(t *testing.T) {
	commit := locales.GitSubmoduleTagCommitChanged()
	modified := locales.GitSubmoduleTagModified()
	untracked := locales.GitSubmoduleTagUntracked()

	for _, tc := range []struct {
		name  string
		state gitx.SubmoduleState
		want  []string
	}{
		{"empty", gitx.SubmoduleState{}, nil},
		{"commit changed only", gitx.SubmoduleState{CommitChanged: true}, []string{commit}},
		{"modified only", gitx.SubmoduleState{Modified: true}, []string{modified}},
		{"untracked only", gitx.SubmoduleState{Untracked: true}, []string{untracked}},
		{"commit and modified", gitx.SubmoduleState{CommitChanged: true, Modified: true}, []string{commit, modified}},
		{"modified and untracked", gitx.SubmoduleState{Modified: true, Untracked: true}, []string{modified, untracked}},
		{"all three", gitx.SubmoduleState{CommitChanged: true, Modified: true, Untracked: true}, []string{commit, modified, untracked}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := submoduleStateTags(tc.state); !slices.Equal(got, tc.want) {
				t.Fatalf("submoduleStateTags(%+v) = %v; want %v", tc.state, got, tc.want)
			}
		})
	}
}

func TestGitSubmoduleBannerSpec(t *testing.T) {
	t.Run("neither uninitialized nor out of date", func(t *testing.T) {
		spec := submoduleBannerSpec([]gitx.Submodule{
			{Path: "libs/a", Status: gitx.SubmoduleCurrent},
			{Path: "libs/b", Status: gitx.SubmoduleConflict},
		})
		if spec.show {
			t.Fatalf("submoduleBannerSpec = %+v; want show=false", spec)
		}
		if spec := submoduleBannerSpec(nil); spec.show {
			t.Fatalf("submoduleBannerSpec(nil) = %+v; want show=false", spec)
		}
	})

	t.Run("uninitialized only", func(t *testing.T) {
		spec := submoduleBannerSpec([]gitx.Submodule{
			{Path: "libs/cur", Status: gitx.SubmoduleCurrent},
			{Path: "libs/u1", Status: gitx.SubmoduleUninitialized},
			{Path: "libs/u2", Status: gitx.SubmoduleUninitialized},
		})
		if !spec.show || spec.warning {
			t.Fatalf("show/warning = (%v, %v); want (true, false)", spec.show, spec.warning)
		}
		if spec.message != locales.GitSubmoduleUninitializedHint(2) {
			t.Fatalf("message = %q; want %q", spec.message, locales.GitSubmoduleUninitializedHint(2))
		}
		if spec.action != locales.GitSubmoduleInitAndUpdate() {
			t.Fatalf("action = %q; want %q", spec.action, locales.GitSubmoduleInitAndUpdate())
		}
		wantOpts := gitx.SubmoduleUpdateOptions{Paths: []string{"libs/u1", "libs/u2"}, Init: true, Recursive: true}
		if spec.options.Init != wantOpts.Init || spec.options.Recursive != wantOpts.Recursive || !slices.Equal(spec.options.Paths, wantOpts.Paths) {
			t.Fatalf("options = %+v; want %+v", spec.options, wantOpts)
		}
	})

	t.Run("out of date only", func(t *testing.T) {
		spec := submoduleBannerSpec([]gitx.Submodule{
			{Path: "libs/cur", Status: gitx.SubmoduleCurrent},
			{Path: "libs/old", Status: gitx.SubmoduleOutOfDate},
		})
		if !spec.show || !spec.warning {
			t.Fatalf("show/warning = (%v, %v); want (true, true)", spec.show, spec.warning)
		}
		if spec.message != locales.GitSubmoduleOutOfDateHint(1) {
			t.Fatalf("message = %q; want %q", spec.message, locales.GitSubmoduleOutOfDateHint(1))
		}
		if spec.action != locales.GitSubmoduleUpdateAction() {
			t.Fatalf("action = %q; want %q", spec.action, locales.GitSubmoduleUpdateAction())
		}
		wantOpts := gitx.SubmoduleUpdateOptions{Paths: []string{"libs/old"}, Init: false, Recursive: true}
		if spec.options.Init != wantOpts.Init || spec.options.Recursive != wantOpts.Recursive || !slices.Equal(spec.options.Paths, wantOpts.Paths) {
			t.Fatalf("options = %+v; want %+v", spec.options, wantOpts)
		}
	})

	t.Run("both uninitialized and out of date", func(t *testing.T) {
		spec := submoduleBannerSpec([]gitx.Submodule{
			{Path: "libs/u1", Status: gitx.SubmoduleUninitialized},
			{Path: "libs/old1", Status: gitx.SubmoduleOutOfDate},
			{Path: "libs/old2", Status: gitx.SubmoduleOutOfDate},
		})
		if !spec.show || !spec.warning {
			t.Fatalf("show/warning = (%v, %v); want (true, true)", spec.show, spec.warning)
		}
		if spec.message != locales.GitSubmoduleBothHint(1, 2) {
			t.Fatalf("message = %q; want %q", spec.message, locales.GitSubmoduleBothHint(1, 2))
		}
		if spec.action != locales.GitSubmoduleInitAndUpdate() {
			t.Fatalf("action = %q; want %q", spec.action, locales.GitSubmoduleInitAndUpdate())
		}
		if !spec.options.Init || !spec.options.Recursive || len(spec.options.Paths) != 0 {
			t.Fatalf("options = %+v; want all submodules with Init+Recursive", spec.options)
		}
	})

	t.Run("disabled reason while updating or writing", func(t *testing.T) {
		g := newTestGitState()
		if disabled, reason := g.submoduleActionDisabled(); disabled || reason != "" {
			t.Fatalf("idle = (%v, %q); want (false, \"\")", disabled, reason)
		}
		g.remote = &remoteOp{kind: remoteSubmoduleUpdate}
		if disabled, reason := g.submoduleActionDisabled(); !disabled || reason != locales.GitSubmoduleUpdating() {
			t.Fatalf("updating = (%v, %q); want (true, %q)", disabled, reason, locales.GitSubmoduleUpdating())
		}
		g.remote = &remoteOp{kind: remoteFetch}
		if disabled, reason := g.submoduleActionDisabled(); !disabled || reason != locales.GitSubmoduleWriteInProgress() {
			t.Fatalf("fetching = (%v, %q); want (true, %q)", disabled, reason, locales.GitSubmoduleWriteInProgress())
		}
		g.remote = nil
		g.busy = true
		if disabled, reason := g.submoduleActionDisabled(); !disabled || reason != locales.GitSubmoduleWriteInProgress() {
			t.Fatalf("busy = (%v, %q); want (true, %q)", disabled, reason, locales.GitSubmoduleWriteInProgress())
		}
	})
}

func TestGitSubmoduleStaleResultDiscarded(t *testing.T) {
	w := newTestWorkbench(t, "")
	w.git.gen = 3
	w.git.submodulesGen = 5
	initial := []gitx.Submodule{{Path: "libs/keep", Status: gitx.SubmoduleCurrent}}
	w.git.submodules = initial
	w.git.submodulesLoaded = true

	// Stale repository generation must be ignored.
	w.applySubmodules(2, 5, []gitx.Submodule{{Path: "libs/stale-repo", Status: gitx.SubmoduleUninitialized}}, nil)
	if !slices.Equal(w.git.submodules, initial) {
		t.Fatalf("stale repo gen updated submodules: %+v", w.git.submodules)
	}

	// Stale submodule read generation must be ignored.
	w.applySubmodules(3, 4, []gitx.Submodule{{Path: "libs/stale-read", Status: gitx.SubmoduleUninitialized}}, nil)
	if !slices.Equal(w.git.submodules, initial) {
		t.Fatalf("stale submodulesGen updated submodules: %+v", w.git.submodules)
	}

	// Context cancellation for current generation does not log an error or overwrite state.
	w.applySubmodules(3, 5, nil, context.Canceled)
	if !slices.Equal(w.git.submodules, initial) || len(w.output.lines(outputGit)) != 0 {
		t.Fatalf("canceled result changed state=%+v or logged=%+v", w.git.submodules, w.output.lines(outputGit))
	}

	// Non-canceled error logs to Git output without overwriting current submodules.
	w.applySubmodules(3, 5, nil, errors.New("boom"))
	if !slices.Equal(w.git.submodules, initial) || len(w.output.lines(outputGit)) != 1 || !w.output.lines(outputGit)[0].err {
		t.Fatalf("error handling state=%+v logs=%+v", w.git.submodules, w.output.lines(outputGit))
	}

	// Matching generation replaces submodules.
	fresh := []gitx.Submodule{{Path: "libs/new", Status: gitx.SubmoduleOutOfDate}}
	w.applySubmodules(3, 5, fresh, nil)
	if !slices.Equal(w.git.submodules, fresh) || !w.git.submodulesLoaded {
		t.Fatalf("current gen not applied: modules=%+v loaded=%v", w.git.submodules, w.git.submodulesLoaded)
	}

	// closeRepo clears submodule state and advances both generations.
	w.closeRepo()
	if w.git.gen != 4 || w.git.submodulesGen != 6 || len(w.git.submodules) != 0 || w.git.submodulesLoaded {
		t.Fatalf("closeRepo did not reset submodule state: gen=%d subGen=%d modules=%+v loaded=%v",
			w.git.gen, w.git.submodulesGen, w.git.submodules, w.git.submodulesLoaded)
	}
}

func TestGitSubmoduleRefreshTriggers(t *testing.T) {
	ws := filepath.FromSlash("/w/repo")
	g := &gitState{
		repoState: &repoState{
			wsRoot: ws,
			real:   ws,
			sub:    ".",
			repo:   &gitx.Repo{},
		},
	}
	if !changesAffectGitmodules(g, []workspace.Change{{Path: filepath.Join(ws, ".gitmodules"), Op: workspace.Modified}}) {
		t.Fatal("modifying .gitmodules should mark submodules dirty")
	}
	if changesAffectGitmodules(g, []workspace.Change{{Path: filepath.Join(ws, "main.go"), Op: workspace.Modified}}) {
		t.Fatal("modifying regular file should not mark submodules dirty")
	}
	if gitmodulesStatusSig([]gitx.FileStatus{{Path: "main.go", Index: 'M', Worktree: '.'}}) != "" {
		t.Fatal("non-.gitmodules entry produced non-empty gitmodules sig")
	}
	if got := gitmodulesStatusSig([]gitx.FileStatus{{Path: ".gitmodules", Index: 'M', Worktree: '.'}}); got != "M." {
		t.Fatalf("gitmodulesStatusSig = %q; want M.", got)
	}
	a := submoduleStatusSig([]gitx.FileStatus{
		{Path: "libs/b", Submodule: true, SubmoduleState: gitx.SubmoduleState{Modified: true}},
		{Path: "libs/a", Submodule: true, SubmoduleState: gitx.SubmoduleState{CommitChanged: true}},
	})
	b := submoduleStatusSig([]gitx.FileStatus{
		{Path: "libs/a", Submodule: true, SubmoduleState: gitx.SubmoduleState{CommitChanged: true}},
		{Path: "libs/b", Submodule: true, SubmoduleState: gitx.SubmoduleState{Modified: true, Untracked: true}},
	})
	if a != b {
		t.Fatalf("submoduleStatusSig changed on worktree/untracked-only edit: %q != %q", a, b)
	}
	c := submoduleStatusSig([]gitx.FileStatus{
		{Path: "libs/a", Submodule: true, SubmoduleState: gitx.SubmoduleState{CommitChanged: false}},
		{Path: "libs/b", Submodule: true, SubmoduleState: gitx.SubmoduleState{Modified: true}},
	})
	if a == c {
		t.Fatal("submoduleStatusSig did not detect CommitChanged change")
	}
}

func TestGitSubmoduleChangesOpenMenuAndCommands(t *testing.T) {
	w := newTestWorkbench(t, "")
	ws := filepath.FromSlash("/ws")
	parent := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: ws, Rel: ".", Initialized: true}
	initSub := gitx.DiscoveredRepo{
		Kind: gitx.RepoSubmodule, Root: filepath.Join(ws, "libs", "ui"), Rel: "libs/ui",
		Parent: ws, Name: "ui", Initialized: true,
	}
	uninitSub := gitx.DiscoveredRepo{
		Kind: gitx.RepoSubmodule, Root: filepath.Join(ws, "libs", "raw"), Rel: "libs/raw",
		Parent: ws, Name: "raw", Initialized: false,
	}
	w.git.wsRoot, w.git.real, w.git.sub = ws, ws, "."
	w.git.repo = &gitx.Repo{}
	w.git.loaded = true
	w.git.activeRepo = parent
	w.git.hasActiveRepo = true
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{parent, initSub, uninitSub}}

	subFile := gitx.FileStatus{
		Path: "libs/ui", Index: '.', Worktree: 'M', Submodule: true,
		SubmoduleState: gitx.SubmoduleState{CommitChanged: true},
	}
	uninitFile := gitx.FileStatus{
		Path: "libs/raw", Index: '.', Worktree: 'M', Submodule: true,
		SubmoduleState: gitx.SubmoduleState{Modified: true},
	}

	// Single click selects without opening a diff tab.
	w.git.status.Files = []gitx.FileStatus{subFile, uninitFile}
	w.indexStatus()
	w.clickGitChange(gitChangeRow{path: subFile.Path, name: "ui", file: subFile}, 0)
	if len(w.tabs) != 0 || !w.git.changesSelection.paths[subFile.Path] {
		t.Fatalf("single click opened tabs=%d or lost selection=%v", len(w.tabs), w.git.changesSelection.paths)
	}

	// Enter (showGitChangeDiffs) switches to the initialized submodule repo without opening a diff tab.
	w.showGitChangeDiffs([]gitx.FileStatus{subFile})
	if len(w.tabs) != 0 || w.git.savedRepo != "libs/ui" {
		t.Fatalf("showGitChangeDiffs tabs=%d savedRepo=%q; want 0, libs/ui", len(w.tabs), w.git.savedRepo)
	}

	// Open file command (openGitChangeFiles) also switches to the submodule repo.
	w.git.wsRoot, w.git.real, w.git.sub = ws, ws, "."
	w.git.savedRepo = "."
	w.git.activeRepo = parent
	w.openGitChangeFiles([]gitx.FileStatus{subFile})
	if len(w.tabs) != 0 || w.git.savedRepo != "libs/ui" {
		t.Fatalf("openGitChangeFiles tabs=%d savedRepo=%q; want 0, libs/ui", len(w.tabs), w.git.savedRepo)
	}

	// Uninitialized submodule prompts to initialize first and stays on parent.
	w.git.wsRoot, w.git.real, w.git.sub = ws, ws, "."
	w.git.savedRepo = "."
	w.git.activeRepo = parent
	w.toasts = nil
	w.openSubmoduleRepo(uninitFile)
	if len(w.toasts) != 1 || w.toasts[0].Title != locales.GitRepoSubmoduleInitFirst() {
		t.Fatalf("uninitialized open toasts = %+v; want %q", w.toasts, locales.GitRepoSubmoduleInitFirst())
	}

	// Re-attach mock active repo for menu & command availability checks.
	w.git.repo = &gitx.Repo{}
	w.git.loaded = true

	// Context menu includes submodule actions and keeps Rollback enabled.
	entries := w.gitChangeMenu([]gitx.FileStatus{subFile})
	hasLabel := func(label string) (menuEntry, bool) {
		for _, e := range entries {
			if e.Label == label {
				return e, true
			}
		}
		return menuEntry{}, false
	}
	for _, label := range []string{locales.GitSubmoduleOpenRepo(), locales.GitSubmoduleUpdateOne(), locales.GitSubmoduleSyncURL()} {
		e, ok := hasLabel(label)
		if !ok || e.Disabled {
			t.Fatalf("submodule menu entry %q missing or disabled: ok=%v entry=%+v", label, ok, e)
		}
	}
	if e, ok := hasLabel(locales.GitShowDiff()); !ok || !e.Disabled {
		t.Fatalf("Show Diff on submodule should be disabled: ok=%v entry=%+v", ok, e)
	}
	if e, ok := hasLabel(locales.GitRollbackMenu()); !ok || e.Disabled {
		t.Fatalf("Rollback on submodule should stay enabled: ok=%v entry=%+v", ok, e)
	}

	// Regular file menu must not include submodule entries.
	regularEntries := w.gitChangeMenu([]gitx.FileStatus{{Path: "main.go", Index: '.', Worktree: 'M'}})
	for _, e := range regularEntries {
		if e.Label == locales.GitSubmoduleOpenRepo() || e.Label == locales.GitSubmoduleUpdateOne() || e.Label == locales.GitSubmoduleSyncURL() {
			t.Fatalf("regular file menu unexpectedly included submodule entry %q", e.Label)
		}
	}

	// Commands registered in action table without default shortcuts.
	for _, tc := range []struct {
		id    string
		label string
	}{
		{actionGitUpdateSubmodules, gitActionLabel(locales.GitUpdateSubmodules())},
		{actionGitSyncSubmodules, gitActionLabel(locales.GitSyncSubmodules())},
	} {
		if !w.shortcut(tc.id).IsZero() {
			t.Fatalf("%s must not have a default shortcut: %+v", tc.id, w.shortcut(tc.id))
		}
		if got := actionName(tc.id); got != tc.label {
			t.Fatalf("actionName(%s) = %q; want %q", tc.id, got, tc.label)
		}
		if w.cmds[tc.id] == nil {
			t.Fatalf("w.cmds[%s] is nil", tc.id)
		}
	}
	w.git.submodules = []gitx.Submodule{{Path: "libs/ui", Status: gitx.SubmoduleCurrent}}
	cmds := w.omniCommands()
	for _, id := range []string{actionGitUpdateSubmodules, actionGitSyncSubmodules} {
		idx := slices.IndexFunc(cmds, func(c omniCommand) bool { return c.action == id })
		if idx < 0 || cmds[idx].disabled {
			t.Fatalf("omni command %s missing or disabled: idx=%d", id, idx)
		}
	}
}

func TestGitSubmoduleUpdateCompletionAndAuth(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	repo := &gitx.Repo{}
	argv := repo.SubmoduleUpdateCommandLine(gitx.SubmoduleUpdateOptions{Paths: []string{"libs/ui"}, Init: true, Recursive: true})
	command := submoduleCommandName(argv, "darwin")
	authLine := shellLine(argv, "darwin")
	if !strings.Contains(authLine, "git submodule update --init --recursive -- libs/ui") {
		t.Fatalf("authLine = %q", authLine)
	}

	// Auth failure offers terminal action and logs command + error.
	w.finishSubmoduleUpdate("/ws", command, authLine, fmt.Errorf("submodule: %w", gitx.ErrAuthRequired))
	if len(w.toasts) != 1 || w.toasts[0].Title != locales.GitAuthRequired() || w.toasts[0].Action != locales.GitRunInTerminal() {
		t.Fatalf("auth toasts = %+v; want GitAuthRequired + GitRunInTerminal", w.toasts)
	}
	logs := w.output.lines(outputGit)
	if len(logs) != 1 || !logs[0].err || !strings.Contains(logs[0].text, command) {
		t.Fatalf("auth logs = %+v; want error containing %q", logs, command)
	}

	// Generic error shows error toast and logs command + error.
	w.toasts = nil
	w.output.clear(outputGit)
	w.finishSubmoduleUpdate("/ws", command, authLine, errors.New("fatal: network failure"))
	if len(w.toasts) != 1 || !strings.Contains(w.toasts[0].Title, "network failure") {
		t.Fatalf("failure toasts = %+v", w.toasts)
	}
	logs = w.output.lines(outputGit)
	if len(logs) != 1 || !logs[0].err || !strings.Contains(logs[0].text, "network failure") {
		t.Fatalf("failure logs = %+v", logs)
	}

	// Cancellation emits neither error toast nor error log.
	w.toasts = nil
	w.output.clear(outputGit)
	w.finishSubmoduleUpdate("/ws", command, authLine, context.Canceled)
	if len(w.toasts) != 0 || len(w.output.lines(outputGit)) != 0 {
		t.Fatalf("cancel produced toast=%+v logs=%+v", w.toasts, w.output.lines(outputGit))
	}

	// Success shows updated toast.
	w.finishSubmoduleUpdate("/ws", command, authLine, nil)
	if len(w.toasts) != 1 || w.toasts[0].Title != locales.GitSubmoduleUpdated() {
		t.Fatalf("success toasts = %+v; want %q", w.toasts, locales.GitSubmoduleUpdated())
	}
}

func TestCloneTerminalLineSubmodules(t *testing.T) {
	const src = "https://example.com/org/repo.git"
	const dir = "/tmp/repo"

	for _, tc := range []struct {
		name string
		opts gitx.CloneOptions
		want string
	}{
		{
			name: "without recurse submodules or depth",
			opts: gitx.CloneOptions{},
			want: "git clone -- https://example.com/org/repo.git /tmp/repo",
		},
		{
			name: "with recurse submodules and no depth",
			opts: gitx.CloneOptions{RecurseSubmodules: true},
			want: "git clone --recurse-submodules -- https://example.com/org/repo.git /tmp/repo",
		},
		{
			name: "with depth and without recurse submodules",
			opts: gitx.CloneOptions{Depth: 2},
			want: "git clone --no-local --depth=2 -- https://example.com/org/repo.git /tmp/repo",
		},
		{
			name: "with depth and recurse submodules",
			opts: gitx.CloneOptions{Depth: 1, RecurseSubmodules: true},
			want: "git clone --no-local --depth=1 --recurse-submodules --shallow-submodules -- https://example.com/org/repo.git /tmp/repo",
		},
		{
			name: "with branch depth and recurse submodules",
			opts: gitx.CloneOptions{Branch: "main", Depth: 3, RecurseSubmodules: true},
			want: "git clone --branch=main --no-local --depth=3 --recurse-submodules --shallow-submodules -- https://example.com/org/repo.git /tmp/repo",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cloneTerminalLine(src, dir, tc.opts, "darwin"); got != tc.want {
				t.Fatalf("cloneTerminalLine = %q; want %q", got, tc.want)
			}
		})
	}

	t.Run("clone dialog switch defaults on and remembers last choice", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		w.openCloneForm()
		tt := ui.NewTester(func(c *ui.Context) { w.formView(c, theme.Of(c)) }, 900, 700)
		tt.Frame()
		sw, ok := tt.AccessByRole(ui.RoleSwitch, locales.GitCloneRecurseSubmodules())
		if !ok || !sw.Checked {
			t.Fatalf("clone submodule switch = (%+v, %v); want present and checked by default", sw, ok)
		}
		if w.cloneSkipSubmodules {
			t.Fatal("default cloneSkipSubmodules = true; want false (switch on by default)")
		}
		b := sw.Bounds
		tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
		tt.Frame()
		if !w.cloneSkipSubmodules {
			t.Fatal("toggling submodule switch off did not update workbench memory")
		}
		sw, ok = tt.AccessByRole(ui.RoleSwitch, locales.GitCloneRecurseSubmodules())
		if !ok || sw.Checked {
			t.Fatalf("after toggle switch = (%+v, %v); want unchecked", sw, ok)
		}
		w.form = nil
		w.openCloneForm()
		tt.Frame()
		sw, ok = tt.AccessByRole(ui.RoleSwitch, locales.GitCloneRecurseSubmodules())
		if !ok || sw.Checked {
			t.Fatalf("reopened dialog switch = (%+v, %v); want remembered unchecked state", sw, ok)
		}
	})
}

func TestGitSubmoduleBannerAndRowUI(t *testing.T) {
	w := newTestWorkbench(t, "")
	ws := filepath.FromSlash("/ws")
	parent := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: ws, Rel: ".", Initialized: true}
	initSub := gitx.DiscoveredRepo{
		Kind: gitx.RepoSubmodule, Root: filepath.Join(ws, "libs", "ui"), Rel: "libs/ui",
		Parent: ws, Name: "ui", Initialized: true,
	}
	w.git.wsRoot, w.git.real, w.git.sub = ws, ws, "."
	w.git.repo = &gitx.Repo{}
	w.git.loaded = true
	w.git.activeRepo = parent
	w.git.hasActiveRepo = true
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{parent, initSub}}
	w.git.submodules = []gitx.Submodule{{Path: "libs/ui", Status: gitx.SubmoduleUninitialized}}
	w.git.status.Files = []gitx.FileStatus{{
		Path: "libs/ui", Index: '.', Worktree: 'M', Submodule: true,
		SubmoduleState: gitx.SubmoduleState{CommitChanged: true, Modified: true},
	}}
	w.indexStatus()

	tt := ui.NewTester(func(c *ui.Context) {
		p := &theme.Light
		ui.Column(c).Fill().Children(func() {
			w.gitSubmoduleHintBar(c, p)
			w.gitFileList(c, p, w.git.changesRows, &w.git.changesList, "Changes")
		})
	}, 320, 400)
	tt.Frame()

	// Banner shows message and primary action button with pointer cursor.
	if !tt.HasText(locales.GitSubmoduleUninitializedHint(1)) {
		t.Fatalf("missing banner message in %v", tt.Texts())
	}
	btn, ok := tt.AccessByRole(ui.RoleButton, locales.GitSubmoduleInitAndUpdate())
	if !ok || btn.Disabled {
		t.Fatalf("banner action button = (%+v, %v); want enabled", btn, ok)
	}
	tt.Move(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	if tt.Cursor() != ui.CursorPointer {
		t.Fatalf("enabled banner button cursor = %v; want CursorPointer", tt.Cursor())
	}

	// While updating, banner button is disabled and shows default cursor.
	w.git.busy = true
	w.git.remote = &remoteOp{kind: remoteSubmoduleUpdate}
	tt.Frame()
	btn, ok = tt.AccessByRole(ui.RoleButton, locales.GitSubmoduleInitAndUpdate())
	if !ok || !btn.Disabled {
		t.Fatalf("disabled banner action button = (%+v, %v); want disabled", btn, ok)
	}
	tt.Move(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	if tt.Cursor() != ui.CursorDefault {
		t.Fatalf("disabled banner button cursor = %v; want CursorDefault", tt.Cursor())
	}
	w.git.busy = false
	w.git.remote = nil
	tt.Frame()

	// Submodule row shows status tags and double-clicking switches repo instead of opening diff.
	if !tt.HasText(locales.GitSubmoduleTagCommitChanged()) || !tt.HasText(locales.GitSubmoduleTagModified()) {
		t.Fatalf("missing submodule state tags in %v", tt.Texts())
	}
	row, ok := tt.AccessByRole(ui.RoleButton, "ui")
	if !ok {
		t.Fatalf("missing submodule row button 'ui'")
	}
	cx, cy := row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2
	tt.ClickAt(cx, cy)
	tt.ClickAt(cx, cy)
	tt.Frame()
	if w.git.savedRepo != "libs/ui" || len(w.tabs) != 0 {
		t.Fatalf("double-clicking submodule row: savedRepo=%q tabs=%d; want libs/ui, 0", w.git.savedRepo, len(w.tabs))
	}
}
