package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func evalTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

func runUpdateLoop(t *testing.T, ch <-chan func(), done func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !done() {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for workbench update callback")
		}
	}
}

// processLoginEnv stands in for the login shell's environment: the test
// process's own, which already finds git, so loading a repository does not
// wait seconds for the user's shell profile to run.
func processLoginEnv(context.Context) ([]string, error) { return os.Environ(), nil }

func openTestFolderWithUpdates(t *testing.T, data, root string) (*Workbench, chan func()) {
	t.Helper()
	updates := make(chan func(), 128)
	w := New(Options{UserData: data, LoginEnv: processLoginEnv})
	w.updateFn = func(fn func()) { updates <- fn }
	t.Cleanup(w.shutdown)
	folder, err := loadFolder(root, "", w.stateDir(), "", workspace.Options{})
	if err != nil || folder.drafts.err != nil {
		t.Fatalf("load folder: %v, %v", err, folder.drafts.err)
	}
	w.finishFolderLoad(w.folderLoad, folder, nil)
	return w, updates
}

func openTestMultiRootWithUpdates(t *testing.T, data string, specs []workspace.FolderSpec) (*Workbench, chan func()) {
	t.Helper()
	updates := make(chan func(), 128)
	w := New(Options{UserData: data, LoginEnv: processLoginEnv})
	w.updateFn = func(fn func()) { updates <- fn }
	t.Cleanup(w.shutdown)
	folder, err := loadMultiRootWorkspace(workspace.MultiOptions{
		Folders:    specs,
		ForceMulti: len(specs) > 1,
	}, nil, "", w.stateDir(), "", workspace.Options{})
	if err != nil || folder.drafts.err != nil {
		t.Fatalf("load multi-root: %v, %v", err, folder.drafts.err)
	}
	w.finishFolderLoad(w.folderLoad, folder, nil)
	return w, updates
}

func openTestMultiRoot(t *testing.T, data string, specs []workspace.FolderSpec) *Workbench {
	t.Helper()
	w, _ := openTestMultiRootWithUpdates(t, data, specs)
	return w
}

func TestWorkspaceMultiOpenCodeWorkspaceFile(t *testing.T) {
	base := evalTempDir(t)
	dirA := filepath.Join(base, "svc-a")
	dirB := filepath.Join(base, "svc-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.go"), []byte("package b\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	wsFile := filepath.Join(base, "platform.code-workspace")
	rawJSONC := `{
		// Workspace folders with custom display name and one missing entry
		"folders": [
			{ "path": "svc-a", "name": "API" },
			{ "path": "missing-dir" },
			{ "path": "svc-b" },
		],
		"settings": { "editor.tabSize": 2 },
	}`
	if err := os.WriteFile(wsFile, []byte(rawJSONC), 0o600); err != nil {
		t.Fatal(err)
	}

	w := openTestFolder(t, t.TempDir(), wsFile)
	if !w.isMultiRoot() {
		t.Fatal("expected .code-workspace to open in multi-root mode")
	}
	if w.ws.WorkspaceFile() != wsFile {
		t.Fatalf("WorkspaceFile = %q, want %q", w.ws.WorkspaceFile(), wsFile)
	}
	folders := w.ws.Folders()
	if len(folders) != 2 {
		t.Fatalf("Folders = %+v, want 2 surviving folders", folders)
	}
	if folders[0].Root != dirA || folders[0].Name != "API" {
		t.Fatalf("folder[0] = %+v, want root=%q name=API", folders[0], dirA)
	}
	if folders[1].Root != dirB || folders[1].Name != "svc-b" {
		t.Fatalf("folder[1] = %+v, want root=%q name=svc-b", folders[1], dirB)
	}
	if got, want := w.projectName(), locales.WorkspaceTitleNamed("platform"); got != want {
		t.Fatalf("projectName = %q, want %q", got, want)
	}
	if got := w.relPath(filepath.Join(dirA, "a.go")); got != "API/a.go" {
		t.Fatalf("relPath(a.go) = %q, want %q", got, "API/a.go")
	}
	if got := w.relPath(filepath.Join(dirB, "b.go")); got != "svc-b/b.go" {
		t.Fatalf("relPath(b.go) = %q, want %q", got, "svc-b/b.go")
	}
	if _, ok := w.wsFileRaw["settings"]; !ok {
		t.Fatalf("expected unknown top-level settings key to be preserved in wsFileRaw: %+v", w.wsFileRaw)
	}
	if !hasToastContaining(w, "missing-dir") {
		t.Fatalf("expected skipped missing folder toast, got %+v", w.toasts)
	}
}

func TestWorkspaceMultiAddAndRemoveFoldersInPlace(t *testing.T) {
	base := evalTempDir(t)
	dirA := filepath.Join(base, "alpha")
	dirB := filepath.Join(base, "beta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(dirA, "a.txt")
	fileB := filepath.Join(dirB, "b.txt")
	if err := os.WriteFile(fileA, []byte("hello a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("hello b\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, updates := openTestFolderWithUpdates(t, t.TempDir(), dirA)

	// Open a dirty tab in dirA before adding dirB.
	tabA := w.openFile(fileA, false)
	runUpdateLoop(t, updates, func() bool { return tabA.st != nil })
	tabA.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "EDIT "})
	if !tabA.dirty() {
		t.Fatal("expected tabA to be dirty")
	}

	// Add dirB in-place: becomes untitled multi-root and preserves dirty tabA.
	w.addFoldersToWorkspace([]string{dirB})
	runUpdateLoop(t, updates, func() bool { return !w.openingWorkspace && w.isMultiRoot() })

	if !workspace.IsUntitledID(w.ws.ID()) {
		t.Fatalf("expected untitled workspace ID, got %q", w.ws.ID())
	}
	if got := w.ws.Roots(); !slices.Equal(got, []string{dirA, dirB}) {
		t.Fatalf("Roots = %v, want [%q %q]", got, dirA, dirB)
	}
	if got, want := w.projectName(), locales.WorkspaceTitleUntitled("alpha", 1); got != want {
		t.Fatalf("projectName = %q, want %q", got, want)
	}
	if len(w.tabs) != 1 || w.tabs[0] != tabA || !tabA.dirty() {
		t.Fatalf("expected dirty tabA to survive addFoldersToWorkspace, tabs=%d dirty=%v", len(w.tabs), tabA.dirty())
	}

	// Duplicate folder addition shows toast and keeps 2 roots.
	w.toasts = nil
	w.addFoldersToWorkspace([]string{dirA})
	if !hasToastContaining(w, locales.WorkspaceFolderAlreadyAdded()) {
		t.Fatalf("duplicate add toasts = %+v, want %q", w.toasts, locales.WorkspaceFolderAlreadyAdded())
	}

	// Open a file in dirB, then remove dirB: tabB survives as externalDocument
	// and untitled multi-root downgrades cleanly to single-root dirA.
	tabB := w.openFile(fileB, false)
	runUpdateLoop(t, updates, func() bool { return tabB.st != nil })
	tabB.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "KEEP "})

	w.removeFolderFromWorkspace(dirB)
	runUpdateLoop(t, updates, func() bool { return !w.openingWorkspace && !w.isMultiRoot() })

	if w.ws.Root() != dirA {
		t.Fatalf("downgraded single root = %q, want %q", w.ws.Root(), dirA)
	}
	if len(w.tabs) != 2 {
		t.Fatalf("expected both tabs to survive folder removal, got %d", len(w.tabs))
	}
	if tabB.access != externalDocument || !tabB.dirty() {
		t.Fatalf("tabB after folder removal: access=%v dirty=%v, want externalDocument & dirty", tabB.access, tabB.dirty())
	}

	// Removing the sole remaining folder is a no-op.
	genBefore := w.folderLoad
	w.removeFolderFromWorkspace(dirA)
	if w.folderLoad != genBefore || w.ws.Root() != dirA {
		t.Fatal("removing sole root folder must be a no-op")
	}
}

func TestWorkspaceMultiSaveWorkspaceAsAndEditSync(t *testing.T) {
	base := evalTempDir(t)
	dirA := filepath.Join(base, "one")
	dirB := filepath.Join(base, "two")
	dirC := filepath.Join(base, "three")
	for _, d := range []string{dirA, dirB, dirC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	dataDir := t.TempDir()
	w, updates := openTestMultiRootWithUpdates(t, dataDir, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}})

	// Seed recent list with the untitled workspace entry.
	oldUntitledID := w.ws.ID()
	if err := session.AddRecentWorkspace(w.stateDir(), oldUntitledID, w.ws.Roots()); err != nil {
		t.Fatal(err)
	}

	// Pre-write an existing .code-workspace with custom settings to verify preservation.
	wsFile := filepath.Join(base, "team.code-workspace")
	if err := os.WriteFile(wsFile, []byte(`{"folders":[],"settings":{"files.trimTrailingWhitespace":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	w.saveWorkspaceToFile(wsFile)
	runUpdateLoop(t, updates, func() bool { return !w.openingWorkspace && w.ws.WorkspaceFile() == wsFile })

	if got, want := w.projectName(), locales.WorkspaceTitleNamed("team"); got != want {
		t.Fatalf("projectName = %q, want %q", got, want)
	}
	parsed, err := workspace.ReadWorkspaceFile(wsFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Folders) != 2 || parsed.Folders[0].Path != "one" || parsed.Folders[1].Path != "two" {
		t.Fatalf("saved workspace folders = %+v, want [one two]", parsed.Folders)
	}
	if _, ok := parsed.Raw["settings"]; !ok {
		t.Fatalf("expected existing settings key preserved after Save Workspace As: %+v", parsed.Raw)
	}

	// Wait for recent replacement write to flush.
	deadline := time.Now().Add(2 * time.Second)
	for {
		rec := session.Recent(w.stateDir())
		if len(rec) > 0 && rec[0].Path == wsFile && !slices.ContainsFunc(rec, func(e session.RecentEntry) bool { return e.Path == oldUntitledID }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recent list not updated to %q: %+v", wsFile, rec)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Add dirC to the active .code-workspace: file on disk updates and keeps settings.
	w.addFoldersToWorkspace([]string{dirC})
	runUpdateLoop(t, updates, func() bool { return !w.openingWorkspace && len(w.ws.Roots()) == 3 })

	parsed, err = workspace.ReadWorkspaceFile(wsFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Folders) != 3 || parsed.Folders[2].Path != "three" {
		t.Fatalf("updated workspace folders = %+v, want 3 folders", parsed.Folders)
	}
	if _, ok := parsed.Raw["settings"]; !ok {
		t.Fatalf("settings lost after adding folder to .code-workspace: %+v", parsed.Raw)
	}

	// Remove two folders down to 1: because it is a .code-workspace, stays in multi-root workspace mode.
	w.removeFolderFromWorkspace(dirC)
	runUpdateLoop(t, updates, func() bool { return !w.openingWorkspace && len(w.ws.Roots()) == 2 })
	w.removeFolderFromWorkspace(dirB)
	runUpdateLoop(t, updates, func() bool { return !w.openingWorkspace && len(w.ws.Roots()) == 1 })

	if !w.isMultiRoot() || w.ws.WorkspaceFile() != wsFile {
		t.Fatalf("1-folder .code-workspace must remain in workspace mode: multi=%v file=%q", w.isMultiRoot(), w.ws.WorkspaceFile())
	}
	parsed, err = workspace.ReadWorkspaceFile(wsFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Folders) != 1 || parsed.Folders[0].Path != "one" {
		t.Fatalf("after removing to 1 folder, file folders = %+v", parsed.Folders)
	}

	// Manually edit the .code-workspace file on disk (swap "one" -> "two"+"three")
	// and reload in-place: removed root "one" is forgotten from tree, new roots are opened.
	w.tree.state.Open.Add(dirA)
	if err := workspace.WriteWorkspaceFile(wsFile, []workspace.FolderSpec{{Path: dirB}, {Path: dirC}}, parsed.Raw); err != nil {
		t.Fatal(err)
	}
	w.reloadWorkspaceFromConfigFile()
	runUpdateLoop(t, updates, func() bool { return !w.openingWorkspace && len(w.ws.Roots()) == 2 })
	if !slices.Equal(w.ws.Roots(), []string{dirB, dirC}) {
		t.Fatalf("after reloadWorkspaceFromConfigFile roots = %v, want [%q %q]", w.ws.Roots(), dirB, dirC)
	}
	if w.tree.state.Open.Has(dirA) {
		t.Fatal("removed root dirA must be pruned from open tree dirs on config reload")
	}
}

func TestWorkspaceMultiRemoteRejected(t *testing.T) {
	projDir := evalTempDir(t)
	w, _, _ := openTestRemoteWorkbench(t, projDir)

	w.toasts = nil
	w.addFoldersToWorkspace([]string{t.TempDir()})
	if !hasToastContaining(w, locales.WorkspaceMultiRootRemoteUnsupported()) {
		t.Fatalf("remote addFolders toasts = %+v, want %q", w.toasts, locales.WorkspaceMultiRootRemoteUnsupported())
	}
	w.toasts = nil
	w.saveWorkspaceToFile(filepath.Join(t.TempDir(), "x.code-workspace"))
	if !hasToastContaining(w, locales.WorkspaceMultiRootRemoteUnsupported()) {
		t.Fatalf("remote saveWorkspace toasts = %+v, want %q", w.toasts, locales.WorkspaceMultiRootRemoteUnsupported())
	}
}

func TestWorkspaceMultiTrustAllFoldersRequired(t *testing.T) {
	base := evalTempDir(t)
	dirA := filepath.Join(base, "trusted-a")
	dirB := filepath.Join(base, "untrusted-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	data := t.TempDir()
	wProbe := New(Options{UserData: data})
	stateDir := wProbe.stateDir()
	wProbe.shutdown()

	idA, err := gitx.InspectWorkspace(dirA)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.SaveWorkspaceTrust(stateDir, idA); err != nil {
		t.Fatal(err)
	}

	// Only dirA is trusted; multi-root [dirA, dirB] must open restricted.
	w, updates := openTestMultiRootWithUpdates(t, data, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}})
	if w.trust.ctx != nil || !w.trustBannerShown() {
		t.Fatalf("expected partially trusted multi-root workspace to open restricted: ctx=%v banner=%v", w.trust.ctx, w.trustBannerShown())
	}

	// Trusting all folders persists trust for both dirA and dirB.
	ids, _, err := inspectMultiRootTrust(stateDir, []string{dirA, dirB})
	if err != nil {
		t.Fatal(err)
	}
	w.saveWorkspaceTrustMulti(ids)
	runUpdateLoop(t, updates, func() bool { return !w.trust.changing && w.trust.ctx != nil })
	w.shutdown()

	// Reopening opens trusted with no banner.
	w2, updates2 := openTestMultiRootWithUpdates(t, data, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}})
	if w2.trust.ctx == nil || w2.trustBannerShown() {
		t.Fatalf("expected fully trusted multi-root workspace to open trusted: ctx=%v banner=%v", w2.trust.ctx, w2.trustBannerShown())
	}

	// Revoking trust revokes both folders.
	w2.revokeWorkspaceTrust()
	runUpdateLoop(t, updates2, func() bool { return !w2.trust.changing && w2.trust.ctx == nil })

	_, trustedA, err := session.LoadWorkspaceTrust(stateDir, dirA)
	if err != nil {
		t.Fatal(err)
	}
	_, trustedB, err := session.LoadWorkspaceTrust(stateDir, dirB)
	if err != nil {
		t.Fatal(err)
	}
	if trustedA || trustedB {
		t.Fatalf("expected revoking multi-root trust to revoke all folder identities: trustedA=%v trustedB=%v", trustedA, trustedB)
	}
}

func TestWorkspaceMultiGitDiscovery(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	base := evalTempDir(t)
	repoA := filepath.Join(base, "svc-a")
	repoB := filepath.Join(base, "svc-b")
	for _, r := range []string{repoA, repoB} {
		if err := os.MkdirAll(r, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "init")
		cmd.Dir = r
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init %s: %v\n%s", r, err, out)
		}
	}

	ws, _, err := workspace.OpenMulti(workspace.MultiOptions{
		Folders:    []workspace.FolderSpec{{Path: repoA}, {Path: repoB}},
		ForceMulti: true,
	}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	ids, _, err := inspectMultiRootTrust(t.TempDir(), ws.Roots())
	if err != nil {
		t.Fatal(err)
	}
	disc, err := discoverMultiRootRepositories(context.Background(), gitx.Git{}, ids, ws.DisambiguatedFolderLabels(), gitx.DiscoverOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(disc.Repos) != 2 {
		t.Fatalf("discovered repos = %+v, want 2", disc.Repos)
	}
	rels := []string{disc.Repos[0].Rel, disc.Repos[1].Rel}
	if !slices.Contains(rels, "svc-a") || !slices.Contains(rels, "svc-b") {
		t.Fatalf("discovered repo Rels = %v, want svc-a and svc-b", rels)
	}
}

type multiRootReopenHost struct {
	windowHost
	first   windowWorkbench
	entries []session.OpenWindow
}

func (h *multiRootReopenHost) reopenWindowEntries(first windowWorkbench, entries []session.OpenWindow) {
	h.first, h.entries = first, entries
}

func (h *multiRootReopenHost) openMultiRootInNewWindow(roots []string) {}

func TestWorkspaceMultiSessionRecentAndOpenWindows(t *testing.T) {
	base := evalTempDir(t)
	dirA := filepath.Join(base, "app-a")
	dirB := filepath.Join(base, "app-b")
	subA := filepath.Join(dirA, "pkg")
	subB := filepath.Join(dirB, "cmd")
	for _, d := range []string{subA, subB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	dataDir := t.TempDir()
	w := openTestMultiRoot(t, dataDir, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}})
	w.tree.state.Open.Add(dirA)
	w.tree.state.Open.Add(subA)
	w.tree.state.Open.Add(dirB)
	w.tree.state.Open.Add(subB)

	st := w.sessionState()
	if !slices.Contains(st.ExpandedPaths, subA) || !slices.Contains(st.ExpandedPaths, subB) {
		t.Fatalf("sessionState ExpandedPaths = %v, want %q and %q", st.ExpandedPaths, subA, subB)
	}
	if err := session.Save(w.stateDir(), st); err != nil {
		t.Fatal(err)
	}
	w.shutdown()

	// Reopen same untitled multi-root workspace and verify ExpandedPaths restore.
	w2 := openTestMultiRoot(t, dataDir, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}})
	if !w2.tree.state.Open.Has(subA) || !w2.tree.state.Open.Has(subB) {
		t.Fatalf("restored tree open dirs missing subA=%v subB=%v", w2.tree.state.Open.Has(subA), w2.tree.state.Open.Has(subB))
	}

	// Recent display formatting for .code-workspace and untitled multi-root.
	wsFile := filepath.Join(base, "stack.code-workspace")
	name, sub, tip, isWS := recentEntryDisplay(session.RecentEntry{Path: wsFile}, base)
	if !isWS || name != locales.WorkspaceTitleNamed("stack") || sub == "" || tip == "" {
		t.Fatalf("recentEntryDisplay(.code-workspace) = (%q, %q, %q, %v)", name, sub, tip, isWS)
	}
	untitledEntry := (session.RecentEntry{Path: workspace.UntitledID([]string{dirA, dirB})}).WithFolders([]string{dirA, dirB})
	name, sub, tip, isWS = recentEntryDisplay(untitledEntry, base)
	if !isWS || name != locales.WorkspaceTitleUntitled("app-a", 1) || !strings.Contains(sub, "app-a") || !strings.Contains(sub, "app-b") || !strings.Contains(tip, "app-a") {
		t.Fatalf("recentEntryDisplay(untitled) = (%q, %q, %q, %v)", name, sub, tip, isWS)
	}

	// OpenWindowEntries startup restore via multiRootWindowHost.
	stateDir := t.TempDir()
	wantEntries := []session.OpenWindow{{Path: workspace.UntitledID([]string{dirA, dirB}), Folders: []string{dirA, dirB}}}
	if err := session.SaveOpenWindowEntries(stateDir, wantEntries); err != nil {
		t.Fatal(err)
	}
	host := &multiRootReopenHost{}
	w3 := New(Options{StateDir: stateDir})
	t.Cleanup(w3.shutdown)
	w3.host = host
	updates := make(chan func(), 4)
	w3.updateFn = func(fn func()) { updates <- fn }
	w3.loadRecent(true)
	(<-updates)()
	if host.first != windowWorkbench(w3) || len(host.entries) != 1 || !slices.Equal(host.entries[0].Folders, []string{dirA, dirB}) {
		t.Fatalf("reopenWindowEntries got first=%v entries=%+v, want %+v", host.first, host.entries, wantEntries)
	}
}

func TestWorkspaceMultiTreeMenusRootGuardsAndSticky(t *testing.T) {
	base := evalTempDir(t)
	dirA := filepath.Join(base, "group-1", "service")
	dirB := filepath.Join(base, "group-2", "service")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 8 {
			p := filepath.Join(d, "file"+string(rune('0'+i))+".go")
			if err := os.WriteFile(p, []byte("package p\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	wsFile := filepath.Join(base, "mono.code-workspace")
	if err := workspace.WriteWorkspaceFile(wsFile, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}}, nil); err != nil {
		t.Fatal(err)
	}
	w := openTestFolder(t, t.TempDir(), wsFile)

	// Root row context menu has Remove Folder enabled.
	rootMenu := w.treeRowMenuEntries(dirA)
	removeIdx := slices.IndexFunc(rootMenu, func(e menuEntry) bool { return e.Label == locales.ActionWorkspaceRemoveFolder() })
	if removeIdx < 0 || rootMenu[removeIdx].Disabled {
		t.Fatalf("expected enabled Remove Folder entry in multi-root menu: %+v", rootMenu)
	}

	// Workspace header context menu includes Open Workspace Configuration File for .code-workspace.
	wsMenu := w.treeWorkspaceMenuEntries()
	for _, want := range []string{
		locales.ActionWorkspaceAddFolder(),
		locales.ActionWorkspaceSaveAs(),
		locales.ActionWorkspaceOpenConfig(),
		locales.ActionCollapseAll(),
	} {
		if !slices.ContainsFunc(wsMenu, func(e menuEntry) bool { return e.Label == want }) {
			t.Fatalf("workspace menu missing %q: %+v", want, wsMenu)
		}
	}

	// Root guards: cannot rename, trash, or copy a root folder.
	w.startRename(dirA)
	if w.tree.edit != nil {
		t.Fatal("startRename on root folder must be ignored")
	}
	w.trash(dirA)
	if w.ask != nil {
		t.Fatal("trash on root folder must be ignored")
	}

	// Populate tree children synchronously and render in both light and dark themes
	// with sticky scroll scrolled past dirA's top row.
	for _, d := range []string{dirA, dirB} {
		entries, err := w.ws.List(d)
		if err != nil {
			t.Fatal(err)
		}
		w.tree.setEntries(d, entries)
		w.tree.state.Open.Add(d)
	}
	w.tree.selectOnly(dirA)
	if w.canCopyTree() {
		t.Fatal("canCopyTree must be false when only a workspace root is selected")
	}

	mode := theme.ModeLight
	var viewportH float32
	tester := ui.NewTester(func(c *ui.Context) {
		w.services = c.Services()
		p := theme.Apply(c, mode)
		w.filesView(c, p)
		viewportH = w.tree.state.List.Bounds(c).H
	}, 280, 200)
	tester.Frame()
	tester.Frame()
	tester.Scroll(140, 120, 0, theme.TreeRowHeight*2)
	tester.Frame()
	sticky := w.currentTreeSticky(viewportH)
	if len(sticky.Entries) != 1 || sticky.Entries[0].Path != dirA || sticky.Entries[0].Depth != 0 {
		t.Fatalf("light sticky entries = %+v (scrollY=%v vpH=%v), want dirA at depth 0", sticky.Entries, w.tree.scroll.Y, viewportH)
	}
	mode = theme.ModeDark
	tester.Frame()
	sticky = w.currentTreeSticky(viewportH)
	if len(sticky.Entries) != 1 || sticky.Entries[0].Path != dirA || sticky.Entries[0].Depth != 0 {
		t.Fatalf("dark sticky entries = %+v, want dirA at depth 0", sticky.Entries)
	}
}

func TestWorkspaceMultiTerminalDirDropAndMenus(t *testing.T) {
	base := evalTempDir(t)
	dirA := filepath.Join(base, "front")
	dirB := filepath.Join(base, "back")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fileB := filepath.Join(dirB, "main.go")
	if err := os.WriteFile(fileB, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := openTestMultiRoot(t, t.TempDir(), []workspace.FolderSpec{{Path: dirA}, {Path: dirB}})
	if got := w.termDir(); got != dirA {
		t.Fatalf("termDir without active tab = %q, want %q", got, dirA)
	}

	// Active tab inside dirB makes termDir prefer dirB.
	buf := editor.NewBuffer("package main\n")
	tab := &docTab{id: 1, path: fileB, st: &editor.State{Buffer: buf}}
	w.tabs = []*docTab{tab}
	w.active = tab.id
	if got := w.termDir(); got != dirB {
		t.Fatalf("termDir with active tab in dirB = %q, want %q", got, dirB)
	}

	// Native menu snapshot exposes workspace actions and Close Workspace label.
	snap := w.nativeMenuState()
	if !snap.hasWS || !snap.isMultiRoot {
		t.Fatalf("nativeMenuState flags = %+v, want hasWS & isMultiRoot", snap)
	}
	fileMenu := w.appFileMenuEntries(false)
	for _, want := range []string{
		locales.ActionWorkspaceOpenFile(),
		locales.ActionWorkspaceAddFolder(),
		locales.ActionWorkspaceSaveAs(),
		locales.ActionCloseWorkspace(),
	} {
		if !slices.ContainsFunc(fileMenu, func(e menuEntry) bool { return e.Label == want }) {
			t.Fatalf("File menu missing %q: %+v", want, fileMenu)
		}
	}

	// Dropping multiple directories opens an untitled multi-root workspace.
	wDrop := New(Options{UserData: t.TempDir()})
	t.Cleanup(wDrop.shutdown)
	updates := make(chan func(), 16)
	wDrop.updateFn = func(fn func()) { updates <- fn }
	wDrop.openDropped([]string{dirA, dirB}, nil)
	runUpdateLoop(t, updates, func() bool { return !wDrop.openingWorkspace && wDrop.ws != nil })
	if !wDrop.isMultiRoot() || !slices.Equal(wDrop.ws.Roots(), []string{dirA, dirB}) {
		t.Fatalf("dropped multi-dir workspace = multi:%v roots:%v", wDrop.isMultiRoot(), wDrop.ws.Roots())
	}

	// Dropping a .code-workspace file opens that workspace.
	wsFile := filepath.Join(base, "drop.code-workspace")
	if err := workspace.WriteWorkspaceFile(wsFile, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}}, nil); err != nil {
		t.Fatal(err)
	}
	wDropWS := New(Options{UserData: t.TempDir()})
	t.Cleanup(wDropWS.shutdown)
	updatesWS := make(chan func(), 16)
	wDropWS.updateFn = func(fn func()) { updatesWS <- fn }
	wDropWS.openDropped(nil, []string{wsFile})
	runUpdateLoop(t, updatesWS, func() bool { return !wDropWS.openingWorkspace && wDropWS.ws != nil })
	if !wDropWS.isMultiRoot() || wDropWS.ws.WorkspaceFile() != wsFile {
		t.Fatalf("dropped .code-workspace = multi:%v file:%q", wDropWS.isMultiRoot(), wDropWS.ws.WorkspaceFile())
	}
}

func TestWorkspaceMultiSingleRootBackwardCompat(t *testing.T) {
	base := evalTempDir(t)
	dir := filepath.Join(base, "solo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := openTestFolder(t, t.TempDir(), dir)
	if w.isMultiRoot() {
		t.Fatal("single folder must not be multi-root")
	}
	if w.projectName() != "solo" {
		t.Fatalf("single-root projectName = %q, want solo", w.projectName())
	}
	fileMenu := w.appFileMenuEntries(false)
	if !slices.ContainsFunc(fileMenu, func(e menuEntry) bool { return e.Label == locales.ActionCloseFolder() }) {
		t.Fatalf("single-root File menu should still say Close Folder: %+v", fileMenu)
	}
}
