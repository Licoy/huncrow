package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/locales"
)

type testTrash func(string) error

func (f testTrash) Trash(path string) error { return f(path) }

// discardFileWorkbench opens a workspace that is a repository with files
// committed. sync reads the repository's status again.
func discardFileWorkbench(t *testing.T, files map[string]string) (w *Workbench, updates <-chan func(), root string, git func(...string), sync func()) {
	t.Helper()
	w = newTestWorkbench(t, "")
	w.openWait = 0
	ch := make(chan func(), 64)
	w.updateFn = func(fn func()) { ch <- fn }
	root = attachTestWorkspace(t, w, nil)
	repo, real, git := initTempGitAt(t, root, files)
	repo.SetBackupDir(t.TempDir())
	repo.SetTrasher(testTrash(os.Remove))
	g := &w.git
	g.repo, g.real, g.wsRoot, g.sub, g.ctx, g.loaded = repo, real, root, ".", t.Context(), true
	sync = func() {
		t.Helper()
		st, err := repo.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		g.status = st
		w.indexStatus()
	}
	return w, ch, root, git, sync
}

func openDiscardFile(t *testing.T, w *Workbench, updates <-chan func(), path string) *docTab {
	t.Helper()
	w.openFile(path, false)
	tab := w.activeTab()
	waitUpdateUntil(t, updates, func() bool { return tab.kind == kindText }, "open "+path)
	return tab
}

func writeDiscardFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// confirmDiscard runs git.discardFile, confirms it and waits for its toast.
func confirmDiscard(t *testing.T, w *Workbench, updates <-chan func()) {
	t.Helper()
	w.toasts, w.ask = nil, nil
	w.run(actionGitDiscardFile)
	if w.ask == nil || !w.ask.danger || !w.ask.open {
		t.Fatalf("discard did not ask for confirmation: ask=%+v toasts=%+v", w.ask, w.toasts)
	}
	do := w.ask.do
	w.ask = nil
	do()
	waitUpdateUntil(t, updates, func() bool { return len(w.toasts) > 0 && !w.git.busy }, "discard")
}

func assertDiscarded(t *testing.T, tab *docTab, updates <-chan func(), want string) {
	t.Helper()
	waitUpdateUntil(t, updates, func() bool { return tab.st.Buffer.String() == want && !tab.deleted }, "editor to follow the discarded file")
	if tab.dirty() || tab.conflict || tab.force || tab.deleted {
		t.Fatalf("after discard dirty=%t conflict=%t force=%t deleted=%t", tab.dirty(), tab.conflict, tab.force, tab.deleted)
	}
	raw, err := os.ReadFile(tab.path)
	if err != nil || strings.ReplaceAll(string(raw), "\r\n", "\n") != want {
		t.Fatalf("disk = %q, %v; want %q", raw, err, want)
	}
}

func TestDiscardActiveFile(t *testing.T) {
	t.Run("saved, staged and unsaved changes with undo", func(t *testing.T) {
		w, updates, root, git, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
		path := filepath.Join(root, "a.txt")
		tab := openDiscardFile(t, w, updates, path)
		if disabled, reason := w.gitActionDisabled(actionGitDiscardFile); !disabled || reason != locales.GitNoChanges() {
			t.Fatalf("clean file: disabled=%t reason=%q", disabled, reason)
		}
		writeDiscardFile(t, path, "staged\n")
		git("add", "a.txt")
		writeDiscardFile(t, filepath.Join(root, "b.txt"), "kept\n")
		sync()
		w.check(tab)
		waitUpdateUntil(t, updates, func() bool { return tab.st.Buffer.String() == "staged\n" }, "reload")
		tab.st.Buffer.Edit(editor.Edit{Text: "unsaved "})
		confirmDiscard(t, w, updates)
		assertDiscarded(t, tab, updates, "one\n")
		if raw, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(raw) != "kept\n" {
			t.Fatalf("another file was discarded: %q", raw)
		}
		if w.canAutoSave(tab) {
			t.Fatal("auto save would write the discarded text back")
		}
		undo := w.toasts[len(w.toasts)-1]
		if undo.Action != locales.ActionUndo() {
			t.Fatalf("discard offers no undo: %+v", undo)
		}
		undo.OnAction()
		waitUpdateUntil(t, updates, func() bool {
			raw, _ := os.ReadFile(path)
			return string(raw) == "unsaved staged\n"
		}, "undo to bring the unsaved text back")
	})

	t.Run("only unsaved changes", func(t *testing.T) {
		w, updates, root, _, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n"})
		sync()
		tab := openDiscardFile(t, w, updates, filepath.Join(root, "a.txt"))
		tab.st.Buffer.Edit(editor.Edit{Text: "unsaved "})
		w.gitActionDisabled(actionGitDiscardFile)
		waitUpdateUntil(t, updates, func() bool { return tab.gitTracking.known }, "tracking")
		confirmDiscard(t, w, updates)
		assertDiscarded(t, tab, updates, "one\n")
	})

	t.Run("deleted file comes back without a conflict", func(t *testing.T) {
		w, updates, root, _, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n"})
		path := filepath.Join(root, "a.txt")
		tab := openDiscardFile(t, w, updates, path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		w.check(tab)
		waitUpdateUntil(t, updates, func() bool { return tab.deleted }, "deletion")
		sync()
		confirmDiscard(t, w, updates)
		assertDiscarded(t, tab, updates, "one\n")
	})

	t.Run("untracked file goes to the trash", func(t *testing.T) {
		w, updates, root, _, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n"})
		path := filepath.Join(root, "new.txt")
		writeDiscardFile(t, path, "new\n")
		sync()
		tab := openDiscardFile(t, w, updates, path)
		confirmDiscard(t, w, updates)
		waitUpdateUntil(t, updates, func() bool { return tab.deleted }, "tab to show the file as deleted")
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("untracked file is still there: %v", err)
		}
	})

	t.Run("failed save discards nothing", func(t *testing.T) {
		w, updates, root, _, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n"})
		path := filepath.Join(root, "a.txt")
		tab := openDiscardFile(t, w, updates, path)
		writeDiscardFile(t, path, "changed\n")
		sync()
		// The save meets the text that changed on disk behind the editor.
		tab.st.Buffer.Edit(editor.Edit{Text: "unsaved "})
		confirmDiscard(t, w, updates)
		if raw, _ := os.ReadFile(path); string(raw) != "changed\n" {
			t.Fatalf("disk = %q, want it untouched", raw)
		}
		if tab.st.Buffer.String() != "unsaved one\n" || !tab.conflict {
			t.Fatalf("editor lost its text: %q conflict=%t", tab.st.Buffer.String(), tab.conflict)
		}
		if disabled, reason := w.gitActionDisabled(actionGitDiscardFile); !disabled || reason != locales.BannerChangedOnDisk() {
			t.Fatalf("disk conflict: disabled=%t reason=%q", disabled, reason)
		}
	})
}

func TestDiscardHintOfLocalRepo(t *testing.T) {
	w, updates, root, _, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n"})
	path := filepath.Join(root, "a.txt")
	writeDiscardFile(t, path, "two\n")
	sync()
	tab := openDiscardFile(t, w, updates, path)
	for _, unsaved := range []bool{false, true} {
		if unsaved {
			tab.st.Buffer.Edit(editor.Edit{Text: "unsaved "})
		}
		w.run(actionGitDiscardFile)
		if w.ask == nil || w.ask.body != locales.GitDiscardHint() {
			t.Fatalf("unsaved=%t: ask = %+v, want the local hint", unsaved, w.ask)
		}
		w.ask = nil
	}
}

// The remote hints promise what a discard does on the host: no undo, the
// staged text kept, untracked files deleted and unsaved text lost.
func TestDiscardHintOfRemoteRepo(t *testing.T) {
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	dir := filepath.Join(base, "proj")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "init")
	runTestGit(t, dir, "config", "user.name", "Huncrow Test")
	runTestGit(t, dir, "config", "user.email", "test@huncrow.local")
	path, untracked := filepath.Join(dir, "a.txt"), filepath.Join(dir, "new.txt")
	writeDiscardFile(t, path, "one\n")
	runTestGit(t, dir, "add", "a.txt")
	runTestGit(t, dir, "commit", "-m", "initial")
	writeDiscardFile(t, path, "staged\n")
	runTestGit(t, dir, "add", "a.txt")
	writeDiscardFile(t, untracked, "new\n")

	w, drain := openPhase2RemoteWorkbench(t, filepath.Join(base, "userdata"), "discardbox", dir, nil)
	trustRemoteWorkbenchViaUI(t, w, drain)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.gitReady && w.git.repo != nil && w.git.repo.IsRemote() && len(w.git.status.Files) == 2 && !w.git.busy
	}, "remote repository status")
	tab := w.openFile(fsutil.POSIXStyle().Join(w.ws.Root(), "a.txt"), false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "remote file")

	w.askDiscard([]string{"a.txt", "new.txt"})
	if w.ask == nil || w.ask.body != locales.GitDiscardRemoteHint() {
		t.Fatalf("saved file: ask = %+v, want the remote hint", w.ask)
	}
	tab.st.Buffer.Edit(editor.Edit{Text: "unsaved "})
	w.askDiscard([]string{"new.txt"})
	if w.ask.body != locales.GitDiscardRemoteHint() {
		t.Fatalf("unsaved changes of another file: body = %q", w.ask.body)
	}
	w.askDiscard([]string{"a.txt", "new.txt"})
	if w.ask.body != locales.GitDiscardRemoteUnsavedHint() {
		t.Fatalf("unsaved file: body = %q, want the unsaved remote hint", w.ask.body)
	}

	do := w.ask.do
	w.toasts, w.ask = nil, nil
	do()
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return len(w.toasts) > 0 && !w.git.busy && tab.st.Buffer.String() == "one\n"
	}, "remote discard")
	if toast := w.toasts[len(w.toasts)-1]; toast.Action != "" {
		t.Fatalf("a remote discard offers %q", toast.Action)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "one\n" {
		t.Fatalf("remote file = %q, %v", raw, err)
	}
	if _, err := os.Stat(untracked); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untracked remote file is still there: %v", err)
	}
	if staged := runTestGit(t, dir, "show", ":a.txt"); strings.TrimSpace(staged) != "staged" {
		t.Fatalf("staged text = %q, want it kept", staged)
	}
}

func TestDiscardActiveFileAvailability(t *testing.T) {
	w, updates, root, _, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n", ".gitignore": "ignored.txt\n"})
	check := func(name, want string) {
		t.Helper()
		if disabled, reason := w.gitActionDisabled(actionGitDiscardFile); disabled != (want != "") || reason != want {
			t.Fatalf("%s: disabled=%t reason=%q, want %q", name, disabled, reason, want)
		}
	}
	check("no tab", locales.GitFileUnavailable())
	path := filepath.Join(root, "a.txt")
	writeDiscardFile(t, path, "two\n")
	sync()
	tab := openDiscardFile(t, w, updates, path)
	check("changed file", "")
	entry, ok := findMenuEntry(w.editorGitMenu(tab).Sub, locales.GitDiscardFile())
	if !ok || entry.Disabled || !entry.Danger {
		t.Fatalf("editor menu entry found=%t %+v", ok, entry)
	}

	g := &w.git
	g.busy = true
	check("busy repository", locales.GitOperationInProgress())
	g.busy = false
	g.loaded = false
	check("loading repository", locales.GitLoading())
	g.loaded = true
	status := g.byRel["a.txt"]
	g.byRel["a.txt"] = gitx.FileStatus{Path: "a.txt", Conflict: true}
	check("conflicted file", locales.GitCommitConflicted())
	g.byRel["a.txt"] = status

	diff := &docTab{id: -1, kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: path}}
	w.tabs = append(w.tabs, diff)
	w.active = diff.id
	check("working diff", "")
	for _, mode := range []diffMode{diffStaged, diffDisk, diffCommit, diffCompareFile} {
		diff.diff.mode = mode
		check("other diff", locales.GitDiscardFileReadOnly())
	}
	diff.kind, diff.diff, diff.revision = kindRevision, nil, &gitRevisionFile{rel: "a.txt", hash: "abc"}
	check("historical revision", locales.GitDiscardFileReadOnly())

	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeDiscardFile(t, outside, "x\n")
	external := w.openExternalFile(outside, false)
	waitUpdateUntil(t, updates, func() bool { return external.kind == kindText }, "open external file")
	check("outside the repository", locales.GitFileOutsideRepo())

	// Discarding an ignored file would delete it.
	ignored := filepath.Join(root, "ignored.txt")
	writeDiscardFile(t, ignored, "x\n")
	tab = openDiscardFile(t, w, updates, ignored)
	tab.st.Buffer.Edit(editor.Edit{Text: "unsaved "})
	w.gitActionDisabled(actionGitDiscardFile)
	waitUpdateUntil(t, updates, func() bool { return tab.gitTracking.known }, "tracking")
	check("ignored file", locales.GitFileUntracked())
}

func TestDiscardActiveFileUsesOwningRepo(t *testing.T) {
	w, updates, root, _, sync := discardFileWorkbench(t, map[string]string{"a.txt": "one\n"})
	outer := w.git.repoState
	nested := filepath.Join(root, "sub")
	repo, real, _ := initTempGitAt(t, nested, map[string]string{"n.txt": "nested\n"})
	repo.SetBackupDir(t.TempDir())
	target := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: real, Rel: "sub", Parent: outer.real, Initialized: true}
	rs := w.openRepoState(target, repo, root, real, ".", "sub")
	t.Cleanup(w.closeAllRepos)
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{target}}
	w.git.invalidateRepoForCache()
	path := filepath.Join(nested, "n.txt")
	writeDiscardFile(t, path, "changed\n")
	st, err := repo.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	rs.status, rs.loaded = st, true
	rs.indexStatusData()
	sync()
	tab := openDiscardFile(t, w, updates, path)
	item, reason := w.discardFileItem(tab)
	if reason != "" || item.repo != rs || item.file.Path != "n.txt" {
		t.Fatalf("item = %+v, reason %q; want n.txt of the nested repository", item, reason)
	}
	confirmDiscard(t, w, updates)
	assertDiscarded(t, tab, updates, "nested\n")
	waitUpdateUntil(t, updates, func() bool { return !rs.busy }, "nested repository")
}

func TestDiscardFileCommandIsSearchable(t *testing.T) {
	w := newTestWorkbench(t, "")
	for locale, query := range map[string]string{"en": "discard", "zh-Hans": "丢弃", "zh-Hant": "捨棄"} {
		m := locales.In(locale)
		if _, _, ok := fuzzy(query, m.GitActionLabel(m.GitDiscardFile())); !ok {
			t.Errorf("%s: %q does not find the command", locale, query)
		}
	}
	title := actionName(actionGitDiscardFile)
	if items := w.commandItems(title); items[0].title != title || !items[0].disabled || items[0].keys != "" {
		t.Fatalf("command palette item = %+v, want an unbound, disabled command", items[0])
	}
}
