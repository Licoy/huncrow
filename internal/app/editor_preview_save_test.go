package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExplicitSaveKeepsUnchangedQuickOpenTab(t *testing.T) {
	w := newTestWorkbench(t, "")
	const original = "keep these spaces   "
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": original, "b.txt": "next", "c.txt": "last"})
	w.set.FilesTrimTrailing, w.set.FilesFinalNewline = true, true
	path := filepath.Join(root, "a.txt")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	w.fileItem("a.txt", nil).run(false)
	tab := w.activeTab()
	if tab == nil || !tab.preview || tab.dirty() || !tab.canSaveOriginal() {
		t.Fatalf("expected a clean quick-open preview, got %+v", tab)
	}
	w.run("file.save")
	if tab.preview || tab.sticky || tab.saving || tab.dirty() {
		t.Fatalf("save did not keep a clean regular tab: preview=%t sticky=%t saving=%t dirty=%t", tab.preview, tab.sticky, tab.saving, tab.dirty())
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("saving a clean preview touched its file: %+v, %v", after, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != original {
		t.Fatalf("clean save changed the file: %q, %v", data, err)
	}
	w.fileItem("b.txt", nil).run(false)
	w.fileItem("c.txt", nil).run(false)
	if tab.path != path || w.tabFor(path) != tab || len(w.groupTabs(0)) != 2 || !w.activeTab().preview || w.activeTab().name() != "c.txt" {
		t.Fatalf("quick open did not preserve the saved tab and recycle the next preview: %+v", w.groupTabs(0))
	}
}

func TestCleanPreviewSurvivesOnlyExplicitActiveSave(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "a", "b.txt": "b"})
	tab := w.openFile(filepath.Join(root, "a.txt"), true)
	w.saveAll()
	w.saveTabFrom(tab, saveAfterDelay, nil)
	w.set.FilesAutoSave = autoSaveOnFocus
	w.autoSaveFocusChanged(tab.st.Buffer)
	w.autoSaveFocusChanged(nil)
	if !tab.preview || tab.sticky || tab.saving {
		t.Fatal("automatic or bulk save promoted a clean preview")
	}
	peer := w.openFileInGroup(tab.path, true, 1)
	w.run("file.save")
	if peer.preview || peer.sticky || !tab.preview {
		t.Fatal("save must only promote the active preview in a split editor")
	}
	w.openFileInGroup(filepath.Join(root, "b.txt"), true, 0)
	if tab.name() != "b.txt" || peer.name() != "a.txt" {
		t.Fatal("the inactive group lost its preview replacement behavior")
	}
}
