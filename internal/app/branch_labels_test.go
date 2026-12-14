package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/locales"
)

func TestBranchMenuRefDirections(t *testing.T) {
	w := &Workbench{git: newTestGitState()}
	w.git.status = gitx.Status{Branch: "main", Head: "123456789"}
	item := branchItem{branch: gitx.Branch{Name: "feature"}}
	entries := w.branchSubmenuEntries(item)
	for _, want := range []string{
		locales.GitBranchCompareRefs("main", "feature"),
		locales.GitBranchMergeCurrent("feature", "main"),
		locales.GitBranchRebaseCurrent("main", "feature"),
		locales.GitBranchRebaseCheckout("feature", "main"),
	} {
		if !slices.ContainsFunc(entries, func(e menuEntry) bool { return e.Label == want && !e.Disabled }) {
			t.Errorf("missing active branch action %q", want)
		}
	}
	w.git.status.Detached = true
	entries = w.branchSubmenuEntries(item)
	head := "HEAD (1234567)"
	if !slices.ContainsFunc(entries, func(e menuEntry) bool {
		return e.Label == locales.GitBranchRebaseCheckout("feature", head) && e.Disabled
	}) ||
		!slices.ContainsFunc(entries, func(e menuEntry) bool { return e.Label == locales.GitBranchCompareRefs(head, "feature") && !e.Disabled }) {
		t.Fatalf("detached HEAD actions = %+v", entries)
	}
}

func TestBranchMenuLongNames(t *testing.T) {
	w := &Workbench{git: newTestGitState()}
	main := "release/" + strings.Repeat("分支", 30) + "/main"
	topic := "origin/" + strings.Repeat("feature/", 30) + "topic"
	w.git.status = gitx.Status{Branch: main, Head: "123456789"}
	entries := w.branchSubmenuEntries(branchItem{branch: gitx.Branch{Name: topic, Remote: true}, remote: "origin"})
	want := locales.GitBranchMergeCurrent(topic, main)
	at := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Tooltip == want })
	if at < 0 || !strings.Contains(entries[at].Label, "topic") || !strings.Contains(entries[at].Label, "main") ||
		!strings.Contains(entries[at].Label, "…") || strings.ContainsRune(entries[at].Label, '�') {
		t.Fatalf("long branch action lost an operand or its full description: %+v", entries)
	}
}
