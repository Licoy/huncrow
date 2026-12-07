package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestTrustedLocalWorkspaceDefersIndexUntilGitDetect(t *testing.T) {
	t.Run("trusted folder waits for detectGit before indexing", func(t *testing.T) {
		data, root := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		id, err := gitx.InspectWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		setup := New(Options{UserData: data})
		stateDir := setup.stateDir()
		setup.shutdown()
		if err := session.SaveWorkspaceTrust(stateDir, id); err != nil {
			t.Fatal(err)
		}

		updates := make(chan func(), 64)
		w := New(Options{
			UserData: data,
			LoginEnv: func(context.Context) ([]string, error) {
				return []string{"PATH=" + t.TempDir()}, nil
			},
		})
		w.updateFn = func(fn func()) {
			select {
			case updates <- fn:
			default:
			}
		}
		t.Cleanup(w.shutdown)

		folder, err := loadFolder(root, "", w.stateDir(), "", workspace.Options{})
		if err != nil || folder.drafts.err != nil {
			t.Fatalf("load folder: %v, %v", err, folder.drafts.err)
		}
		w.finishFolderLoad(w.folderLoad, folder, nil)

		if w.trust.ctx == nil {
			t.Fatal("expected trusted local workspace")
		}
		if w.index != nil {
			t.Fatal("trusted local workspace started indexing before detectGit completed")
		}

		deadline := time.After(5 * time.Second)
		for !w.gitReady {
			select {
			case fn := <-updates:
				fn()
			case <-deadline:
				t.Fatal("timed out waiting for detectGit")
			}
		}
		if w.index == nil {
			t.Fatal("detectGit did not start indexing after completing")
		}
	})

	t.Run("omnibar lazily starts indexing if opened before detectGit finishes", func(t *testing.T) {
		data, root := t.TempDir(), t.TempDir()
		id, err := gitx.InspectWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		setup := New(Options{UserData: data})
		stateDir := setup.stateDir()
		setup.shutdown()
		if err := session.SaveWorkspaceTrust(stateDir, id); err != nil {
			t.Fatal(err)
		}

		updates := make(chan func(), 64)
		w := New(Options{
			UserData: data,
			LoginEnv: func(context.Context) ([]string, error) {
				return []string{"PATH=" + t.TempDir()}, nil
			},
		})
		w.updateFn = func(fn func()) {
			select {
			case updates <- fn:
			default:
			}
		}
		t.Cleanup(w.shutdown)

		folder, err := loadFolder(root, "", w.stateDir(), "", workspace.Options{})
		if err != nil || folder.drafts.err != nil {
			t.Fatalf("load folder: %v, %v", err, folder.drafts.err)
		}
		w.finishFolderLoad(w.folderLoad, folder, nil)
		if w.index != nil {
			t.Fatal("expected deferred index before omnibar")
		}

		w.findFiles("main")
		if w.index == nil {
			t.Fatal("findFiles did not start deferred index")
		}
	})

	t.Run("untrusted folder still indexes immediately without detectGit", func(t *testing.T) {
		w := openTestFolder(t, t.TempDir(), t.TempDir())
		if w.trust.ctx != nil {
			t.Fatal("expected untrusted workspace")
		}
		if w.index == nil {
			t.Fatal("untrusted workspace did not start indexing immediately")
		}
	})
}

func TestLSPInstallStartupSkipsDetailProbesUntilRequested(t *testing.T) {
	updates := make(chan func(), 32)
	env := []string{"PATH=" + t.TempDir()}
	w := &Workbench{
		ctx:  t.Context(),
		goos: runtime.GOOS,
		opts: Options{
			UserData: t.TempDir(),
			LoginEnv: func(context.Context) ([]string, error) { return env, nil },
		},
		set:      settings.Defaults(),
		lsp:      lspState{install: &lspInstallState{}},
		updateFn: func(fn func()) { updates <- fn },
	}
	w.applied = cloneSettings(w.set)
	t.Cleanup(func() {
		if w.lsp.install != nil {
			w.lsp.install.stop()
		}
	})

	if !w.configureLSPInstaller(env) {
		t.Fatal("configureLSPInstaller did not start initial commands snapshot")
	}
	s := w.lsp.install
	if w.lspInstallerCommandsReady() {
		t.Fatal("commands should not be reported ready before initial snapshot finishes")
	}

	s.epoch.workers.Wait()
	drainTestUpdates(updates)

	if !w.lspInstallerCommandsReady() {
		t.Fatal("commands were not ready after initial snapshot")
	}
	if s.detailsLoaded || s.detailsLoading || s.snapshot.full {
		t.Fatalf("startup refresh unexpectedly loaded full details: loaded=%v loading=%v full=%v",
			s.detailsLoaded, s.detailsLoading, s.snapshot.full)
	}
	if len(s.snapshot.servers) != 0 {
		t.Fatalf("startup commands-only snapshot probed uninstalled servers: %+v", s.snapshot.servers)
	}

	w.ensureLSPInstallDetails()
	if !s.wantDetails || !s.detailsLoading {
		t.Fatalf("ensureLSPInstallDetails did not trigger detail probe: want=%v loading=%v", s.wantDetails, s.detailsLoading)
	}
	s.epoch.workers.Wait()
	drainTestUpdates(updates)

	if !s.detailsLoaded || s.detailsLoading || !s.snapshot.full {
		t.Fatalf("detail probe did not complete: loaded=%v loading=%v full=%v",
			s.detailsLoaded, s.detailsLoading, s.snapshot.full)
	}
	if _, ok := s.snapshot.servers["pyright"]; !ok {
		t.Fatal("full snapshot did not populate server availability details")
	}
}

func TestGitHistoryDeferredWhenHiddenAndSingleLoadWhenVisible(t *testing.T) {
	t.Run("hidden git panel defers git log across setRepo and applyStatus", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		w.leftOpen = true
		w.view = viewFiles
		repo, root := openTempGitRepo(t, map[string]string{"a.txt": "alpha\n"})
		rs := w.openRepoState(gitx.DiscoveredRepo{Root: root, Rel: ".", Initialized: true}, repo, root, root, ".", ".")
		t.Cleanup(func() { w.closeAllRepos() })

		w.activateRepoState(rs)
		w.setRepo(rs)
		if w.git.historyGen != 0 || w.git.historyLoading {
			t.Fatalf("setRepo started git log eagerly: gen=%d loading=%v", w.git.historyGen, w.git.historyLoading)
		}

		w.applyStatus(rs, statusResult{seq: 1, st: gitx.Status{Branch: "main", Head: "aaaa1111"}})
		if !w.git.historyDirty || w.git.historyGen != 0 || w.git.historyLoading {
			t.Fatalf("hidden applyStatus did not defer git log: dirty=%v gen=%d loading=%v",
				w.git.historyDirty, w.git.historyGen, w.git.historyLoading)
		}

		// Repeated status with unchanged HEAD stays deferred with zero git log runs.
		w.applyStatus(rs, statusResult{seq: 2, st: gitx.Status{Branch: "main", Head: "aaaa1111"}})
		if !w.git.historyDirty || w.git.historyGen != 0 {
			t.Fatalf("unchanged hidden applyStatus triggered git log: dirty=%v gen=%d", w.git.historyDirty, w.git.historyGen)
		}
	})

	t.Run("visible git panel loads history once across setRepo and applyStatus", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		w.leftOpen = true
		w.view = viewGit
		w.git.graphCollapsed = false
		repo, root := openTempGitRepo(t, map[string]string{"a.txt": "alpha\n"})
		rs := w.openRepoState(gitx.DiscoveredRepo{Root: root, Rel: ".", Initialized: true}, repo, root, root, ".", ".")
		t.Cleanup(func() { w.closeAllRepos() })

		w.activateRepoState(rs)
		w.setRepo(rs)
		if w.git.historyGen != 0 {
			t.Fatalf("setRepo launched pre-status git log: gen=%d", w.git.historyGen)
		}

		w.applyStatus(rs, statusResult{seq: 1, st: gitx.Status{Branch: "main", Head: "aaaa1111"}})
		if w.git.historyGen != 1 || !w.git.historyLoading || w.git.historyDirty {
			t.Fatalf("first applyStatus did not start single git log: gen=%d loading=%v dirty=%v",
				w.git.historyGen, w.git.historyLoading, w.git.historyDirty)
		}

		// A second status with the same HEAD while history is loading must not cancel and restart git log.
		w.applyStatus(rs, statusResult{seq: 2, st: gitx.Status{Branch: "main", Head: "aaaa1111"}})
		if w.git.historyGen != 1 {
			t.Fatalf("unchanged applyStatus restarted git log: gen=%d, want 1", w.git.historyGen)
		}
	})

	t.Run("activateExistingRepo with loaded status does not double load on matching applyStatus", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		w.leftOpen = true
		w.view = viewGit
		w.git.graphCollapsed = false
		repo, root := openTempGitRepo(t, map[string]string{"a.txt": "alpha\n"})
		rs := w.openRepoState(gitx.DiscoveredRepo{Root: root, Rel: ".", Initialized: true}, repo, root, root, ".", ".")
		t.Cleanup(func() { w.closeAllRepos() })

		rs.loaded = true
		rs.status = gitx.Status{Branch: "main", Head: "bbbb2222"}
		w.activateRepoState(rs)
		w.activateExistingRepo(rs)
		if w.git.historyGen != 1 {
			t.Fatalf("activateExistingRepo gen = %d, want 1", w.git.historyGen)
		}

		w.applyStatus(rs, statusResult{seq: 1, st: rs.status})
		if w.git.historyGen != 1 {
			t.Fatalf("matching applyStatus restarted git log: gen=%d, want 1", w.git.historyGen)
		}
	})
}
