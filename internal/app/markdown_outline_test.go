package app

import (
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func TestMarkdownOutlineTabLifetime(t *testing.T) {
	for _, mode := range []string{settings.MarkdownOpenModeEdit, settings.MarkdownOpenModePreview, settings.MarkdownOpenModeSplit} {
		t.Run(mode, func(t *testing.T) {
			w := newTestWorkbench(t, "")
			root := attachTestWorkspace(t, w, map[string]string{"a.md": "# A", "b.markdown": "# B", "main.go": "package main"})
			w.set.MarkdownOpenMode = mode
			w.set.MarkdownOpenOutline = true
			a := w.openFile(filepath.Join(root, "a.md"), false)
			if !w.structureVisible() || w.sessionState().StructureOpen {
				t.Fatal("opening a Markdown file should show its outline without changing the workspace layout")
			}
			w.run("view.structure")
			w.loaded(a, &document.Doc{Text: "# Changed"}, nil, false, nil, true)
			if w.structureVisible() {
				t.Fatal("reloading reopened the outline")
			}
			w.openFile(filepath.Join(root, "b.markdown"), false)
			if !w.structureVisible() {
				t.Fatal("a new Markdown tab inherited another tab's closed outline")
			}
			w.openFile(filepath.Join(root, "main.go"), false)
			if w.structureVisible() {
				t.Fatal("a code file inherited the Markdown outline")
			}
			if tab := w.openFile(a.path, false); tab != a || w.structureVisible() {
				t.Fatal("returning to the same Markdown tab reopened the outline")
			}
			w.dropTabs([]int{a.id})
			if tab := w.openFile(a.path, false); tab == a || !w.structureVisible() {
				t.Fatal("opening a fresh tab for the same path did not apply the default")
			}
		})
	}
}

func TestMarkdownOutlinePreviewReplacement(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.md": "# A", "b.md": "# B", "icon.svg": "<svg/>", "data.csv": "a,b"})
	tab := w.openFile(filepath.Join(root, "a.md"), true)
	if w.structureVisible() {
		t.Fatal("default settings opened the outline")
	}
	w.set.MarkdownOpenOutline = true
	w.loaded(tab, &document.Doc{Text: "# A2"}, nil, false, nil, false)
	if w.structureVisible() {
		t.Fatal("enabling the setting affected a previously opened tab on reload")
	}
	w.run("view.structure")
	if !w.sessionState().StructureOpen {
		t.Fatal("the original Markdown tab no longer uses the workspace toggle")
	}
	if next := w.openFile(filepath.Join(root, "b.md"), true); next != tab || !w.structureVisible() {
		t.Fatal("new file in the preview tab did not open its own outline")
	}
	w.run("view.structure")
	if w.structureVisible() || !w.sessionState().StructureOpen {
		t.Fatal("closing the outline changed the saved workspace layout")
	}
	w.openFile(filepath.Join(root, "a.md"), true)
	if !w.structureVisible() {
		t.Fatal("replacing a preview retained the previous file's closed outline")
	}
	for _, name := range []string{"icon.svg", "data.csv"} {
		w.openFile(filepath.Join(root, name), true)
		if !w.structureVisible() || w.structureOpenFor(w.activeTab()) != &w.structureOpen {
			t.Fatalf("%s no longer follows the workspace toggle", name)
		}
	}
}

func TestMarkdownOutlineCommandsAndSplit(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"doc.md": "# Doc"})
	w.set.MarkdownOpenOutline = true
	tab := w.openFile(filepath.Join(root, "doc.md"), false)
	item, ok := findMenuEntry(w.appViewMenuEntries(), locales.ActionViewStructure())
	native := findNativeItem(w.nativeViewMenuItems(), locales.ActionViewStructure())
	if !ok || !item.Checked || native == nil || !native.Checked || !w.nativeMenuState().structureOpen {
		t.Fatal("the menus did not reflect the active Markdown outline")
	}
	item.Do()
	if w.nativeMenuState().structureOpen || w.structureVisible() {
		t.Fatal("the menu command did not close the outline")
	}
	w.splitTab(tab.id)
	if w.activeTab() == tab || !w.structureVisible() || *w.structureOpenFor(tab) {
		t.Fatal("split editor tabs should have independent outlines")
	}
	w.activate(tab.id, false)
	w.bottomMax = true
	w.run("view.structure")
	if !w.structureVisible() || w.bottomMax || w.sessionState().StructureOpen {
		t.Fatal("the command should reopen only this outline and restore the editor")
	}
}
