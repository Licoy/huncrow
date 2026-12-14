package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestGitBranchPickerGroupsSearchAndMovement(t *testing.T) {
	b := branchPicker{
		branches: []gitx.Branch{
			{Name: "main", Current: true},
			{Name: "feature"},
			{Name: "team/backup/topic/a", Remote: true},
			{Name: "origin/main", Remote: true},
		},
		recent:    []string{"main", "feature", "removed"},
		remotes:   []gitx.Remote{{Name: "team"}, {Name: "team/backup"}, {Name: "origin"}},
		tags:      []gitx.Tag{{Name: "release"}},
		collapsed: map[string]bool{"tags": true},
	}
	itemIDs := func(items []branchItem) []string {
		var ids []string
		for _, it := range items {
			ids = append(ids, it.id)
		}
		return ids
	}
	ids := itemIDs(b.branchItems())
	want := []string{"recent", "recent:feature", "local", "local:main", "local:feature", "remotes", "remote:origin",
		"remote:origin:origin/main", "remote:team/backup", "remote:team/backup:team/backup/topic/a", "tags"}
	if !slices.Equal(ids, want) {
		t.Fatalf("branch picker items = %v, want %v", ids, want)
	}
	b.collapsed["remotes"] = true
	if got := itemIDs(b.branchItems()); slices.Contains(got, "remote:origin") {
		t.Fatalf("collapsed remote rendered children: %v", got)
	}
	b.text = "tp/a"
	items := b.branchItems()
	if got := itemIDs(items); !slices.Equal(got, []string{"remotes", "remote:team/backup", "remote:team/backup:team/backup/topic/a"}) {
		t.Fatalf("remote search rendered unrelated entries: %v", got)
	}
	if got := items[2]; got.remote != "team/backup" || len(got.hl) == 0 {
		t.Fatalf("remote search item = %+v", got)
	}
	b.sel = -1
	b.move(items, -1)
	if b.sel != 2 {
		t.Fatalf("keyboard selection = %d, want the last actionable row", b.sel)
	}
	b.text = "rlse"
	if got := itemIDs(b.branchItems()); !slices.Equal(got, []string{"tags", "tags:release"}) {
		t.Fatalf("tag search = %v", got)
	}
	b.text = "zzzzzz"
	if got := b.branchItems(); len(got) != 0 {
		t.Fatalf("nonmatching search retained groups: %v", got)
	}
}

func TestGitBranchMenuOperationAvailability(t *testing.T) {
	w := &Workbench{git: newTestGitState()}
	w.git.status = gitx.Status{Branch: "main", Head: "commit"}
	local := branchItem{branch: gitx.Branch{Name: "topic"}}
	remote := branchItem{branch: gitx.Branch{Name: "origin/topic", Remote: true}, remote: "origin"}
	tag := branchItem{tag: gitx.Tag{Name: "v1", Commit: "commit"}}
	menuEntryFor := func(item branchItem, label string) menuEntry {
		t.Helper()
		entries := w.branchSubmenuEntries(item)
		idx := slices.IndexFunc(entries, func(entry menuEntry) bool { return entry.Label == label })
		if idx < 0 {
			t.Fatalf("entry %q missing in %+v", label, entries)
		}
		return entries[idx]
	}
	if len(w.branchSubmenuEntries(branchItem{branch: gitx.Branch{Current: true, Name: "main"}})) != 4 {
		t.Fatal("current branch should only have its four applicable actions")
	}
	if menuEntryFor(local, locales.GitBranchDelete()).Danger == false ||
		!menuEntryFor(remote, locales.GitBranchDeleteRemote()).Danger ||
		!menuEntryFor(tag, locales.GitTagDelete()).Danger {
		t.Fatal("delete actions must be marked dangerous")
	}
	if menuEntryFor(local, locales.GitBranchRebaseCheckout("topic", "main")).Disabled {
		t.Fatal("rebase other branch should be enabled before an operation begins")
	}
	w.git.status.Operation.Kind = gitx.OpMerge
	for _, item := range []branchItem{local, remote, tag} {
		checkout := locales.GitCheckout()
		if item.tag.Name != "" {
			checkout = locales.GitCheckoutCommit()
		}
		for _, label := range []string{checkout, locales.GitBranchMergeCurrent(item.name(), "main")} {
			entry := menuEntryFor(item, label)
			if !entry.Disabled || entry.Note == "" {
				t.Fatalf("operation should block %q with an explanation", label)
			}
		}
		if menuEntryFor(item, locales.GitBranchCompareRefs("main", item.name())).Disabled {
			t.Fatal("comparison remains available during operations")
		}
	}
}

func TestGitPushOptionsValidationAndRetry(t *testing.T) {
	remotes := []gitx.Remote{{Name: "fork"}, {Name: "origin"}, {Name: "origin/team"}}
	if remote, target := pushDestination("c28e", "origin/team/releases/stable", true, remotes); remote != "origin/team" || target != "releases/stable" {
		t.Fatalf("commit destination = %q:%q", remote, target)
	}
	if remote, target := pushDestination("c28e", "", true, remotes); remote != "origin" || target != "" {
		t.Fatalf("untracked commit should need a target, got %q:%q", remote, target)
	}
	s := gitPushForm{remote: "origin", target: "main", source: "refs/heads/main", previewOK: true}
	s.previewFor = s.options()
	if s.canPush() {
		t.Fatal("an empty preview allowed a plain push")
	}
	s.tags = "follow"
	if !s.canPush() || s.options().TagsMode != gitx.TagsFollow {
		t.Fatal("push was denied for selected tags")
	}
	s.target = "next"
	if s.canPush() {
		t.Fatal("editing the target reused a stale preview")
	}
	if !protectedPushTarget("refs/heads/master") || !protectedPushTarget("main") || protectedPushTarget("release/main") {
		t.Fatal("protected target matching did not consider the exact short name")
	}
	st := gitx.Status{Branch: "main", Upstream: "origin/main"}
	o := gitx.RemoteOptions{Source: "refs/heads/main", Branch: "main", Remote: "origin", Force: true, TagsMode: gitx.TagsFollow}
	next, allowed := pushAfterUpdate(st, o, true)
	if !allowed || next.Force || next.TagsMode != gitx.TagsFollow {
		t.Fatalf("push after successful update = %+v, allowed=%v", next, allowed)
	}
	if _, allowed := pushAfterUpdate(st, o, false); allowed {
		t.Fatal("a failed/conflicted update must not retry")
	}
	st.Operation.Kind = gitx.OpMerge
	if _, allowed := pushAfterUpdate(st, o, true); allowed {
		t.Fatal("a still-running merge must not retry")
	}
	st.Operation.Kind = gitx.OpNone
	for _, changed := range []gitx.RemoteOptions{
		{Source: "main", Branch: "main", Remote: "origin"},
		{Source: "refs/heads/other", Branch: "main", Remote: "origin"},
		{Source: "refs/heads/main", Branch: "different", Remote: "origin"},
		{Source: "refs/heads/main", Branch: "main", Remote: "fork"},
	} {
		if canUpdateForPush(st, changed) {
			t.Fatalf("would update a different branch for %+v", changed)
		}
	}
}

func TestGitPushForceConfirmationDoesNotStartPush(t *testing.T) {
	// A force push should only stage a confirmation in this step.
	w := &Workbench{set: settings.Defaults(), git: newTestGitState()}
	s := gitPushForm{form: &formDialog{}, remote: "origin", target: "main", source: "refs/heads/main",
		force: true, tags: "all", previewOK: true}
	s.previewFor = s.options()
	w.form = s.form
	w.confirmGitPush(&s)
	if w.ask == nil || !w.ask.danger || !strings.Contains(w.ask.body, locales.GitPushForceProtected("main")) {
		t.Fatalf("force confirmation = %+v", w.ask)
	}
	if w.form != s.form || w.git.busy {
		t.Fatal("force push started before confirmation")
	}
	w.ask = nil
	w.set.GitConfirmForcePush = false
	w.confirmGitPush(&s)
	if w.ask != nil || w.form != nil {
		t.Fatal("force push should skip the second confirmation when disabled")
	}
}

func TestGitUpdatePreferencesErrorAndMessages(t *testing.T) {
	if got := gitUpdateOptions(settings.Defaults()); got != (gitx.UpdateOptions{AutoStash: true}) {
		t.Fatalf("update defaults = %+v", got)
	}
	w := New(Options{})
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w.ws = ws
	defer w.shutdown()
	storeGitUpdateOptions(&w.set, gitx.UpdateOptions{Method: gitx.UpdateFastForward})
	st := session.State{GitUpdateMethod: "rebase", GitUpdateAutoStash: true, GitUpdateSkipDialog: true}
	w.restoreSession(st)
	got := w.sessionState()
	o := gitUpdateOptions(w.set)
	if got.GitUpdateMethod != "" || got.GitUpdateAutoStash || !got.GitUpdateSkipDialog || o.AutoStash || o.Method != gitx.UpdateFastForward || w.set.GitUpdateMethod != "ffOnly" {
		t.Fatalf("update options = %+v and snapshot %+v", o, got)
	}
	other := got
	other.GitUpdateSkipDialog = false
	if sessionEqual(got, other) {
		t.Fatal("toggling the update dialog was not detected by the session saver")
	}
	examples := []struct {
		err      error
		upstream string
		want     updateFailureKind
	}{
		{errors.New("no configured upstream"), "", updateMissingUpstream},
		{gitx.ErrNotFastForward, "origin/main", updateCannotFF},
		{&gitx.LocalChangesError{Files: []string{"edited.txt"}}, "origin/main", updateLocalChanges},
		{gitx.ErrConflicts, "origin/main", updateConflicted},
		{gitx.ErrStashConflict, "origin/main", updateConflicted},
		{errors.New("arbitrary failure"), "origin/main", updateFailed},
	}
	for _, tc := range examples {
		if kind := classifyUpdateError(tc.err, tc.upstream); kind != tc.want {
			t.Errorf("update error %v = %v, want %v", tc.err, kind, tc.want)
		}
	}
	if got := updateToastMessage(gitx.UpdateResult{Before: "same", After: "same"}, 0); got != locales.GitUpdateCurrent() {
		t.Errorf("up to date message = %q", got)
	}
	if got := updateToastMessage(gitx.UpdateResult{Before: "old", After: "new"}, gitUpdateCountLimit+1); got != locales.GitUpdateCount("1000+") {
		t.Errorf("truncated updated count message = %q", got)
	}
}
