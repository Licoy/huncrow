package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestRemoteSSHRenameUpdatesHighlightingLSPAndCompletionWithoutClosingTab(t *testing.T) {
	dir := t.TempDir()
	txtFile := filepath.Join(dir, "script.txt")
	if err := os.WriteFile(txtFile, []byte("#!/usr/bin/env bash\necho hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain := openPhase2RemoteWorkbench(t, t.TempDir(), "rename-box", dir, func(w *Workbench) {
		w.set.LSPEnabled = true
		w.set.LSPServers = map[string]settings.LSPServer{
			"bash-language-server": {
				Command:   []string{"bash-language-server", "start"},
				Languages: []string{"shellscript"},
				FileTypes: []string{".sh"},
			},
		}
	})
	trustRemoteWorkbenchViaUI(t, w, drain)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.lsp.mgr != nil && w.lsp.settingsLoaded
	}, "remote LSP manager ready")

	remoteTxt := w.pathStyle().Join(w.ws.Root(), "script.txt")
	remoteSh := w.pathStyle().Join(w.ws.Root(), "script.sh")

	tab := w.openFile(remoteTxt, false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return tab.kind == kindText && tab.st != nil
	}, "open script.txt")
	if tab.st.Buffer.Language() != nil {
		t.Fatalf("script.txt language = %v, want nil plain text", tab.st.Buffer.Language())
	}
	if tab.lspOpen {
		t.Fatal("script.txt should not be lspOpen")
	}

	// Open a split peer sharing the same Buffer to verify peer synchronization too.
	peer := w.openFileInGroup(remoteTxt, false, 1)
	if peer == nil || peer == tab || peer.st == nil || peer.st.Buffer != tab.st.Buffer {
		t.Fatalf("failed to create shared-buffer split peer tab")
	}

	// Simulate an early remote watch marking the tab deleted before rename RPC returns.
	w.markDiskDeleted(tab, true)

	// Rename on the remote workspace and invoke moved() as file-tree rename does.
	if err := w.ws.Rename(remoteTxt, remoteSh); err != nil {
		t.Fatalf("ws.Rename err = %v", err)
	}
	w.moved(remoteTxt, remoteSh)

	if tab.path != remoteSh || peer.path != remoteSh {
		t.Fatalf("tab paths = (%q, %q), want %q", tab.path, peer.path, remoteSh)
	}
	if tab.deleted || peer.deleted {
		t.Fatalf("tab deleted flags = (%v, %v), want cleared after moved()", tab.deleted, peer.deleted)
	}
	lang := tab.st.Buffer.Language()
	if lang == nil || !strings.Contains(strings.ToLower(lang.Name), "shell") && !strings.Contains(strings.ToLower(lang.Name), "bash") && !slices.Contains(lang.Extensions, ".sh") {
		t.Fatalf("renamed script.sh Buffer.Language() = %+v, want shell language", lang)
	}
	if tab.st.Label != "script.sh" || peer.st.Label != "script.sh" {
		t.Fatalf("tab labels = (%q, %q), want script.sh", tab.st.Label, peer.st.Label)
	}
	if !tab.lspOpen || tab.lspLang != "shellscript" {
		t.Fatalf("renamed script.sh LSP state = (open=%v lang=%q), want (true, shellscript)", tab.lspOpen, tab.lspLang)
	}
	if !peer.lspOpen || peer.lspLang != "shellscript" {
		t.Fatalf("renamed peer LSP state = (open=%v lang=%q), want (true, shellscript)", peer.lspOpen, peer.lspLang)
	}

	// Verify built-in completion immediately recognizes shellscript keywords for script.sh.
	compLang := completionLanguageForPath(tab.path, w.lspLanguageForPath(tab.path))
	if kw := completion.KeywordItems(compLang, "ec"); !slices.ContainsFunc(kw, func(it completion.Item) bool { return it.Label == "echo" }) {
		t.Fatalf("completion keywords for %q (%q) missing echo: %+v", tab.path, compLang, kw)
	}

	// Now simulate an external terminal rename (mv script.sh notes.txt) via workspace.Renamed watch event.
	remoteBackTxt := w.pathStyle().Join(w.ws.Root(), "notes.txt")
	if err := w.ws.Rename(remoteSh, remoteBackTxt); err != nil {
		t.Fatalf("ws.Rename back err = %v", err)
	}
	w.applyChanges([]workspace.Change{{
		Op:      workspace.Renamed,
		OldPath: remoteSh,
		Path:    remoteBackTxt,
	}})

	if tab.path != remoteBackTxt || peer.path != remoteBackTxt {
		t.Fatalf("after external rename paths = (%q, %q), want %q", tab.path, peer.path, remoteBackTxt)
	}
	if tab.st.Buffer.Language() != nil {
		t.Fatalf("after rename to .txt language = %+v, want nil plain text", tab.st.Buffer.Language())
	}
	if tab.lspOpen || peer.lspOpen {
		t.Fatalf("after rename to .txt lspOpen = (%v, %v), want false", tab.lspOpen, peer.lspOpen)
	}

	// External rename must not merge/clobber when a distinct tab is already open at destination.
	otherSh := w.pathStyle().Join(w.ws.Root(), "existing.sh")
	if err := w.ws.CreateFile(otherSh); err != nil {
		t.Fatal(err)
	}
	existingTab := w.openFile(otherSh, false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return existingTab.kind == kindText }, "open existing.sh")
	w.followExternalRename(remoteBackTxt, otherSh)
	if tab.path != remoteBackTxt {
		t.Fatalf("followExternalRename collided with existing destination tab: tab.path = %q", tab.path)
	}
}

func TestMovedPreservesManualLanguageOverride(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "echo hi\n"})
	from := filepath.Join(root, "a.txt")
	to := filepath.Join(root, "a.sh")

	tab := w.openFile(from, false)
	if tab == nil || tab.st == nil {
		t.Fatal("failed to open a.txt")
	}
	goLang := editor.LanguageFor("main.go")
	if goLang == nil {
		t.Fatal("editor.LanguageFor(main.go) returned nil")
	}
	w.setTabLanguage(tab, goLang)

	if err := w.ws.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	w.moved(from, to)
	if tab.st.Buffer.Language() != goLang {
		t.Fatalf("manual language override was overwritten on rename: got %v, want Go", tab.st.Buffer.Language())
	}
}

func TestRenameTxtToShWithoutShellLSPStillEnablesHighlightAndBuiltinCompletion(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"run.txt": "echo hi\n"})
	from := filepath.Join(root, "run.txt")
	to := filepath.Join(root, "run.sh")

	tab := w.openFile(from, false)
	if tab == nil || tab.st == nil {
		t.Fatal("failed to open run.txt")
	}
	if tab.st.Buffer.Language() != nil {
		t.Fatalf("run.txt language = %v, want nil", tab.st.Buffer.Language())
	}
	if err := w.ws.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	w.moved(from, to)
	if tab.st.Buffer.Language() == nil {
		t.Fatal("run.sh Buffer.Language() is nil after rename")
	}
	compLang := completionLanguageForPath(tab.path, w.lspLanguageForPath(tab.path))
	if compLang != "shell" {
		t.Fatalf("completionLanguageForPath(%q) = %q, want shell", tab.path, compLang)
	}
	if kw := completion.KeywordItems(compLang, "if"); !slices.ContainsFunc(kw, func(it completion.Item) bool { return it.Label == "if" }) {
		t.Fatalf("builtin shell keyword completions missing if: %+v", kw)
	}
}
