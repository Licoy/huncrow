package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/vim"
)

func TestVimTargetedEx(t *testing.T) {
	t.Run("named write while Save As is pending", testVimWriteDuringSaveAs)
	tab := vimFile(t, "old\n")
	other := makeEditorTab(2, "other", "unrelated")
	w, q := vimTestWorkbench(tab, other)
	v := w.vimViewFor(tab)
	action := vimActions{w: w, view: v}
	clean := 0
	action.Dispatch(vim.Save, func(result vim.ActionResult) {
		if result.Err != nil {
			t.Fatalf("clean :w failed: %v", result.Err)
		}
		clean++
	})
	if clean != 1 || tab.saving {
		t.Fatal("clean :w should finish immediately")
	}
	tab.st.Buffer.Set("changed\n")
	if err := vimEx(w, tab, "w"); err != nil {
		t.Fatal(err)
	}
	w.activate(other.id, false)
	pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
	got, err := os.ReadFile(tab.path)
	if err != nil || string(got) != "changed\n" || tab.dirty() || other.st.Buffer.String() != "unrelated" || w.activeTab() != other {
		t.Fatalf("targeted save = %q, %v, active %v", got, err, w.activeTab().id)
	}
	w.activate(tab.id, false)
	tab.st.Buffer.Set("pending\n")
	action.Dispatch(vim.Close, func(result vim.ActionResult) {
		if result.Err != nil || result.Disposition != vim.CloseRequested {
			t.Fatalf("dirty :q = %+v", result)
		}
	})
	if w.confirm == nil || len(w.confirm.dirty) != 1 || w.confirm.dirty[0] != tab.id {
		t.Fatal("dirty :q did not enter native confirmation")
	}
	req := w.confirm
	w.confirm = nil
	req.cancelClose()
	if !w.hasTab(tab) || tab.st.Buffer.String() != "pending\n" {
		t.Fatal("canceling native confirmation discarded edits")
	}
	w.closeTabs([]int{other.id})
	action = vimActions{w: w, view: w.vimViewFor(tab)}
	tab.lossy = true
	action.Dispatch(vim.Save, func(result vim.ActionResult) {
		if result.Err == nil || !tab.dirty() || tab.saving {
			t.Fatalf("lossy save = %+v", result)
		}
	})
	tab.lossy = false
	if err := os.WriteFile(tab.path, []byte("external\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var conflict error
	action.Dispatch(vim.Save, func(result vim.ActionResult) { conflict = result.Err })
	pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
	if !errors.Is(conflict, document.ErrConflict) || !tab.conflict || tab.st.Buffer.String() != "pending\n" {
		t.Fatalf("external edit lost save protection: %v, conflict %v", conflict, tab.conflict)
	}
}

func testVimWriteDuringSaveAs(t *testing.T) {
	tab := vimFile(t, "original\n")
	w, q := vimTestWorkbench(tab)
	tab.st.Buffer.Set("draft\n")
	original := tab.path
	destination := filepath.Join(filepath.Dir(original), "copy.txt")
	picked := make(chan string, 1)
	w.saveDialogFn = func(mygo.SaveDialogOptions) (string, error) { return <-picked, nil }
	w.saveAs(tab)
	var results []vim.ActionResult
	action := vimActions{w: w, view: w.vimViewFor(tab)}
	action.Dispatch(vim.Save, func(r vim.ActionResult) { results = append(results, r) })
	if !tab.saving || len(results) != 0 {
		t.Fatalf(":w finished before the picker: %+v", results)
	}
	picked <- destination
	pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
	var rejected *vim.CommandError
	if len(results) != 1 || !errors.As(results[0].Err, &rejected) || rejected.Code != vim.StaleSnapshot {
		t.Fatalf(":w of the original document = %+v", results)
	}
	checkFormatSavedFile(t, original, "original\n")
	checkFormatSavedFile(t, destination, "draft\n")
}

func TestVimWriteQuit(t *testing.T) {
	t.Run("split changes line endings while format is in flight", testVimWriteQuitMetadata)
	for _, scenario := range []string{"switch tab", "shared edit", "disable", "replace", "fail", "already saving"} {
		t.Run(scenario, func(t *testing.T) {
			tab := vimFile(t, "old\n")
			other := makeEditorTab(2, "other", "stay")
			w, q := vimTestWorkbench(tab, other)
			var peer *docTab
			if scenario == "shared edit" {
				w.splitTab(tab.id)
				peer = w.activeTab()
				w.activate(tab.id, false)
			}
			tab.st.Buffer.Set("changed\n")
			if scenario == "already saving" {
				w.save(tab)
			}
			if scenario == "fail" {
				if err := os.WriteFile(tab.path, []byte("external modification\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			v := w.vimViewFor(tab)
			action := vimActions{w: w, view: v}
			var results []vim.ActionResult
			done := func(r vim.ActionResult) { results = append(results, r) }
			action.Dispatch(vim.SaveAndClose, done)
			pending := v.writeQuit
			action.Dispatch(vim.SaveAndClose, done)
			if pending == nil || v.writeQuit != pending || !tab.saving || len(results) != 0 {
				t.Fatal("duplicate :wq changed the in-flight write")
			}
			switch scenario {
			case "switch tab":
				w.activate(other.id, false)
			case "shared edit":
				peer.st.Buffer.Set("newer peer edit\n")
			case "disable":
				old := w.set
				w.set.EditorVimMode = false
				w.settingsChanged(old, w.set)
				off := w.set
				w.set.EditorVimMode = true
				w.settingsChanged(off, w.set)
				w.vimViewFor(tab)
			case "replace":
				tab.st = makeEditorTab(3, "replacement", "new buffer").st
				w.vimViewFor(tab)
			}
			pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
			shouldClose := scenario == "switch tab" || scenario == "already saving"
			if w.hasTab(tab) == shouldClose || !w.hasTab(other) || w.confirm != nil {
				t.Fatalf("original tab present %v, other present %v, confirmation %v", w.hasTab(tab), w.hasTab(other), w.confirm != nil)
			}
			switch scenario {
			case "switch tab", "already saving":
				if len(results) != 2 || results[0] != results[1] || results[0].Disposition != vim.Closed || results[0].Err != nil {
					t.Fatalf("successful write-quit = %+v", results)
				}
			case "disable", "replace":
				if len(results) != 0 || tab.vim == v || tab.vim.session.Status().Message.Code != "" {
					t.Fatalf("late write returned to replaced Vim view: %+v", results)
				}
			case "shared edit", "fail":
				if len(results) != 2 || results[0] != results[1] || results[0].Err == nil || !tab.dirty() {
					t.Fatalf("failed write-quit = %+v", results)
				}
				if scenario == "fail" && !errors.Is(results[0].Err, document.ErrConflict) {
					t.Fatalf("both :wq requests should see the disk conflict: %+v", results)
				}
			}
		})
	}
	t.Run("untitled", func(t *testing.T) {
		for _, scenario := range []string{"cancel", "complete", "edit in dialog", "picker error", "confirm save from q"} {
			t.Run(scenario, func(t *testing.T) {
				tab := makeEditorTab(1, "", "untitled draft")
				tab.untitled = 1
				w, q := vimTestWorkbench(tab)
				dst := filepath.Join(t.TempDir(), "named.txt")
				picked := make(chan string, 1)
				pickerErr := errors.New("picker error")
				w.saveDialogFn = func(mygo.SaveDialogOptions) (string, error) {
					path := <-picked
					if scenario == "picker error" {
						return "", pickerErr
					}
					return path, nil
				}
				var result vim.ActionResult
				if scenario == "confirm save from q" {
					if err := vimEx(w, tab, "q"); err != nil || w.confirm == nil {
						t.Fatalf("untitled :q = %v, confirm %v", err, w.confirm != nil)
					}
					w.saveAndClose(w.confirm)
				} else {
					action := vimActions{w: w, view: w.vimViewFor(tab)}
					command := vim.SaveAndClose
					if scenario == "picker error" {
						command = vim.Save
					}
					action.Dispatch(command, func(r vim.ActionResult) { result = r })
				}
				if scenario == "edit in dialog" {
					tab.st.Buffer.Set("new draft")
				}
				if scenario == "cancel" {
					picked <- ""
				} else {
					picked <- dst
				}
				pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
				if scenario == "complete" || scenario == "confirm save from q" {
					if w.hasTab(tab) {
						t.Fatal("successful untitled save did not close original view")
					}
					return
				}
				if !w.hasTab(tab) {
					t.Fatal("canceled or edited untitled draft was dropped")
				}
				if scenario == "cancel" && (!tab.isUntitled() || tab.st.Buffer.String() != "untitled draft") {
					t.Fatal("canceling Save As did not preserve the draft")
				}
				if scenario == "picker error" && !errors.Is(result.Err, pickerErr) {
					t.Fatalf("Save As picker error = %v", result.Err)
				}
				if scenario == "edit in dialog" && tab.st.Buffer.String() != "new draft" {
					t.Fatal("edit in Save As dialog was lost")
				}
			})
		}
	})
}

func testVimWriteQuitMetadata(t *testing.T) {
	w, tab, updates := formatSaveWorkbench(t, t.TempDir())
	w.set.EditorVimMode = true
	w.splitTab(tab.id)
	peer := w.activeTab()
	w.activate(tab.id, false)
	started, release := pendingSaveFormatter(tab)
	var result vim.ActionResult
	action := vimActions{w: w, view: w.vimViewFor(tab)}
	action.Dispatch(vim.SaveAndClose, func(r vim.ActionResult) { result = r })
	waitSignal(t, started, "start Vim save formatter")
	w.setTabEOL(peer, document.CRLF)
	close(release)
	pumpUpdatesUntil(t, updates, func() bool { return !tab.saving })
	checkFormatSavedFile(t, tab.path, "formatted café\r\n")
	if !w.hasTab(tab) || !w.hasTab(peer) || tab.dirty() || peer.dirty() || result.Err == nil {
		t.Fatalf(":wq after changing EOL = %+v, tab present %v, peer present %v, dirty %v/%v",
			result, w.hasTab(tab), w.hasTab(peer), tab.dirty(), peer.dirty())
	}
}
