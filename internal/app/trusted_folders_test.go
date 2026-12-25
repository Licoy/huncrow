package app

import (
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
)

func TestRevokeTrustedFolders(t *testing.T) {
	data, open, closed := t.TempDir(), t.TempDir(), t.TempDir()
	dir := stateDirFor(Options{UserData: data})
	var roots []string
	for _, root := range []string{open, closed} {
		id, err := gitx.InspectWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := session.SaveWorkspaceTrust(dir, id); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, id.Workspace.Path)
	}

	w, updates := openTestFolderWithUpdates(t, data, open)
	list := func() []string {
		t.Helper()
		drainFileTreeUpdates(t, updates, nil, func() bool {
			w.ensureTrustedFoldersLoaded() // as each frame of the page does
			return w.trustedFolders.loaded
		}, "the trusted folders to load")
		return w.trustedFolders.roots
	}
	want := slices.Sorted(slices.Values(roots))
	if got := list(); !slices.Equal(got, want) {
		t.Fatalf("trusted folders = %v, want %v", got, want)
	}

	// A folder open nowhere loses trust at once.
	w.revokeTrustedFolder(roots[1])
	if w.ask != nil || w.trust.ctx == nil {
		t.Fatalf("revoking another folder: ask = %+v, trusted = %v", w.ask, w.trust.ctx != nil)
	}
	drainFileTreeUpdates(t, updates, nil, func() bool { return !w.trustedFolders.loaded }, "the revocation")
	if got := list(); !slices.Equal(got, roots[:1]) {
		t.Fatalf("trusted folders = %v, want %v", got, roots[:1])
	}

	// The open folder asks first, then goes back to restricted mode.
	w.revokeTrustedFolder(roots[0])
	if w.ask == nil || w.trust.ctx == nil {
		t.Fatal("revoking the open folder should ask first")
	}
	w.ask.do()
	if w.trust.ctx != nil {
		t.Fatal("the open folder is still trusted")
	}
	drainFileTreeUpdates(t, updates, nil, func() bool { return !w.trust.changing && !w.trustedFolders.loaded }, "the revocation")
	if got := list(); len(got) != 0 {
		t.Fatalf("trusted folders = %v, want none", got)
	}
}

func TestTrustHoldersAcrossWindows(t *testing.T) {
	first, second := newTestWorkbench(t, ""), newTestWorkbench(t, "")
	root := attachTestWorkspace(t, first, nil)
	attachTestWorkspace(t, second, nil)
	id, err := gitx.InspectWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{windows: []*appWindow{{wb: first}, {wb: second}}}
	first.host, second.host = a, a
	if got := second.trustHolders(id.Workspace.Path); len(got) != 0 {
		t.Fatalf("holders before trusting = %d, want none", len(got))
	}
	first.allowWorkspace(id)
	if got := second.trustHolders(id.Workspace.Path); len(got) != 1 || got[0] != first {
		t.Fatalf("holders = %d, want the first window", len(got))
	}
}
