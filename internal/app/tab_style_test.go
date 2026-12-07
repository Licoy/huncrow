package app

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
)

func TestResolveTabStylePrecedence(t *testing.T) {
	for _, pal := range []struct {
		name string
		p    *theme.Palette
	}{
		{"light", &theme.Light},
		{"dark", &theme.Dark},
	} {
		t.Run(pal.name, func(t *testing.T) {
			p := pal.p

			// 1. Default (non-Git or clean Git file): Text2 when inactive, Text + bold when active.
			if got := resolveTabStyle(p, markNone, false, false, false); got != (tabStyle{textColor: p.Text2}) {
				t.Errorf("default inactive = %+v; want Text2", got)
			}
			if got := resolveTabStyle(p, markNone, false, true, false); got != (tabStyle{textColor: p.Text, bold: true}) {
				t.Errorf("default active = %+v; want Text+bold", got)
			}

			// 2. Git-ignored without status: TreeIgnored + dimIcon; active preserves bold.
			if got := resolveTabStyle(p, markNone, true, false, false); got != (tabStyle{textColor: p.TreeIgnored(), dimIcon: true}) {
				t.Errorf("ignored inactive = %+v", got)
			}
			if got := resolveTabStyle(p, markNone, true, true, false); got != (tabStyle{textColor: p.TreeIgnored(), bold: true, dimIcon: true}) {
				t.Errorf("ignored active = %+v", got)
			}

			// 3. Git status overrides default and ignored; active and inactive share the same status color.
			for _, tc := range []struct {
				kind markKind
				want ui.Color
			}{
				{markAdded, p.Added},
				{markModified, p.Modified},
				{markDeleted, p.Deleted},
				{markConflict, p.Deleted},
			} {
				if got := resolveTabStyle(p, tc.kind, true, false, false); got != (tabStyle{textColor: tc.want}) {
					t.Errorf("kind=%v ignored inactive = %+v; want color=%v", tc.kind, got, tc.want)
				}
				if got := resolveTabStyle(p, tc.kind, true, true, false); got != (tabStyle{textColor: tc.want, bold: true}) {
					t.Errorf("kind=%v ignored active = %+v; want color=%v bold", tc.kind, got, tc.want)
				}
			}

			// 4. Deleted on disk overrides default, ignored, and Git status with Deleted + strikethrough.
			for _, tc := range []struct {
				name    string
				kind    markKind
				ignored bool
				active  bool
				bold    bool
			}{
				{"non-git inactive", markNone, false, false, false},
				{"non-git active", markNone, false, true, true},
				{"ignored inactive", markNone, true, false, false},
				{"modified active", markModified, false, true, true},
				{"added inactive", markAdded, false, false, false},
				{"deleted active", markDeleted, false, true, true},
			} {
				want := tabStyle{textColor: p.Deleted, bold: tc.bold, dimIcon: false, strikethrough: true}
				if got := resolveTabStyle(p, tc.kind, tc.ignored, tc.active, true); got != want {
					t.Errorf("deleted %s = %+v; want %+v", tc.name, got, want)
				}
			}
		})
	}
}

func TestTabStatusPath(t *testing.T) {
	w := newTestWorkbench(t, "")
	file := filepath.FromSlash("/ws/main.go")

	if got := w.tabStatusPath(nil); got != "" {
		t.Fatalf("nil tab status path = %q; want empty", got)
	}
	if got := w.tabStatusPath(&docTab{kind: kindText}); got != "" {
		t.Fatalf("empty path tab = %q; want empty", got)
	}
	if got := w.tabStatusPath(&docTab{kind: kindText, untitled: 1, path: file}); got != "" {
		t.Fatalf("untitled tab = %q; want empty", got)
	}

	for _, k := range []tabKind{
		kindLoading, kindText, kindImage, kindVideo, kindAudio, kindBinary, kindTooLarge, kindFailed,
	} {
		if got := w.tabStatusPath(&docTab{kind: k, path: file}); got != file {
			t.Errorf("file tab kind=%v status path = %q; want %q", k, got, file)
		}
	}

	for _, k := range []tabKind{
		kindSettings, kindSnippets, kindDiff, kindMerge, kindRevision, kindSelectionHistory,
	} {
		if got := w.tabStatusPath(&docTab{kind: k, path: file}); got != "" {
			t.Errorf("virtual tab kind=%v status path = %q; want empty", k, got)
		}
	}

	// Remote workbench skips local external tabs and keeps remote tabs.
	w.remote.authority = "dev-box"
	if got := w.tabStatusPath(&docTab{kind: kindText, path: "/local/settings.json", access: externalDocument}); got != "" {
		t.Errorf("local external tab in remote workbench = %q; want empty", got)
	}
	if got := w.tabStatusPath(&docTab{kind: kindText, path: "/srv/app/main.go", access: externalDocument, externalRemote: true}); got != "/srv/app/main.go" {
		t.Errorf("remote external tab in remote workbench = %q; want /srv/app/main.go", got)
	}
}

func TestTabVisualStyleMatchesSidebarAndOverflowMenu(t *testing.T) {
	w := newTestWorkbench(t, "")
	ws := filepath.FromSlash("/ws")
	nestedRoot := filepath.Join(ws, "apps", "web")

	tRoot := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: ws, Rel: ".", Initialized: true}
	tNested := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: nestedRoot, Rel: "apps/web", Parent: ws, Initialized: true}
	rsRoot := w.openRepoState(tRoot, &gitx.Repo{}, ws, ws, ".", ".")
	rsNested := w.openRepoState(tNested, &gitx.Repo{}, ws, nestedRoot, ".", "apps/web")
	t.Cleanup(func() { w.closeAllRepos() })
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{tRoot, tNested}}
	w.activateRepoState(rsRoot)

	w.applyStatus(rsRoot, statusResult{seq: 1, st: gitx.Status{
		Files: []gitx.FileStatus{
			{Path: "src/mod.go", Index: '.', Worktree: 'M'},
			{Path: "src/new.go", Index: '?', Worktree: '?'},
			{Path: "src/conflict.go", Index: 'U', Worktree: 'U', Conflict: true},
		},
		Ignored: []string{"dist", "app.log"},
	}})
	w.applyStatus(rsNested, statusResult{seq: 1, st: gitx.Status{
		Files: []gitx.FileStatus{
			{Path: "index.ts", Index: 'A', Worktree: '.'},
		},
	}})

	cleanPath := filepath.Join(ws, "src", "clean.go")
	modPath := filepath.Join(ws, "src", "mod.go")
	newPath := filepath.Join(ws, "src", "new.go")
	conflictPath := filepath.Join(ws, "src", "conflict.go")
	ignoredPath := filepath.Join(ws, "dist", "bundle.js")
	nestedAddedPath := filepath.Join(nestedRoot, "index.ts")
	deletedNonGitPath := filepath.FromSlash("/other/gone.txt")

	cleanTab := makeEditorTab(1, cleanPath, "package src\n")
	modTab := makeEditorTab(2, modPath, "package src\n")
	// Unsaved edit must not override the tab's Git status color (the tab already shows a dirty dot).
	modTab.st.Buffer.Edit(textEdit("package src\n", "package src // edited\n"))
	newTab := makeEditorTab(3, newPath, "package src\n")
	conflictTab := makeEditorTab(4, conflictPath, "package src\n")
	ignoredTab := makeEditorTab(5, ignoredPath, "console.log(1)\n")
	nestedTab := makeEditorTab(6, nestedAddedPath, "export {}\n")
	deletedTab := makeEditorTab(7, deletedNonGitPath, "gone\n")
	deletedTab.deleted = true
	settingsTab := &docTab{id: 8, kind: kindSettings, path: settingsPagePath}

	w.tabs = []*docTab{cleanTab, modTab, newTab, conflictTab, ignoredTab, nestedTab, deletedTab, settingsTab}
	w.active = modTab.id
	w.groupActive[0] = modTab.id

	for _, p := range []*theme.Palette{&theme.Light, &theme.Dark} {
		// Compare tabs against sidebar file-tree colors (unselected, non-dirty file rows).
		for _, tc := range []struct {
			name   string
			tab    *docTab
			path   string
			active bool
		}{
			{"modified active", modTab, modPath, true},
			{"modified inactive", modTab, modPath, false},
			{"untracked inactive", newTab, newPath, false},
			{"conflict inactive", conflictTab, conflictPath, false},
			{"ignored inactive", ignoredTab, ignoredPath, false},
			{"nested added active", nestedTab, nestedAddedPath, true},
		} {
			treeSt := resolveTreeRowStyle(p, false, w.git.treeFileMark(tc.path).kind, w.git.treeIsIgnored(tc.path), false, false)
			tabSt := w.tabVisualStyle(p, tc.tab, tc.active)
			if tabSt.textColor != treeSt.textColor || tabSt.dimIcon != treeSt.dimIcon {
				t.Errorf("%s: tab style %+v != sidebar style %+v", tc.name, tabSt, treeSt)
			}
			if tabSt.bold != tc.active {
				t.Errorf("%s: tab bold=%v; want %v", tc.name, tabSt.bold, tc.active)
			}
		}

		// Clean and virtual tabs keep default inactive/active colors.
		if got := w.tabVisualStyle(p, cleanTab, false); got != (tabStyle{textColor: p.Text2}) {
			t.Errorf("clean inactive tab = %+v; want Text2", got)
		}
		if got := w.tabVisualStyle(p, cleanTab, true); got != (tabStyle{textColor: p.Text, bold: true}) {
			t.Errorf("clean active tab = %+v; want Text+bold", got)
		}
		if got := w.tabVisualStyle(p, settingsTab, false); got != (tabStyle{textColor: p.Text2}) {
			t.Errorf("settings inactive tab = %+v; want Text2", got)
		}

		// Deleted non-Git tab is red with strikethrough.
		if got := w.tabVisualStyle(p, deletedTab, false); got != (tabStyle{textColor: p.Deleted, strikethrough: true}) {
			t.Errorf("deleted non-git tab = %+v; want Deleted+strikethrough", got)
		}

		// Case-insensitive and uncleaned path matching on macOS/Windows.
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			altPath := filepath.Join(ws, "SRC", ".", "MOD.GO")
			altTab := &docTab{id: 99, kind: kindText, path: altPath}
			if got := w.tabVisualStyle(p, altTab, false); got.textColor != p.Modified {
				t.Errorf("case-insensitive tab path %q got %+v; want Modified", altPath, got)
			}
		}

		// Overflow dropdown entries synchronize LabelColor, DimImage, and Strikethrough.
		entries := w.tabOverflowMenuEntriesFor(p, 0)
		_, _, items := extractMenuSearch(entries)
		byLabel := map[string]menuEntry{}
		for _, e := range items {
			byLabel[e.Label] = e
		}
		if e := byLabel["clean.go"]; e.LabelColor != (ui.Color{}) || e.DimImage || e.Strikethrough {
			t.Errorf("overflow clean.go = %+v; want default menu styling", e)
		}
		if e := byLabel["mod.go"]; e.LabelColor != p.Modified || e.DimImage || e.Strikethrough || !e.Checked {
			t.Errorf("overflow mod.go = %+v; want Modified + Checked", e)
		}
		if e := byLabel["new.go"]; e.LabelColor != p.Added || e.DimImage {
			t.Errorf("overflow new.go = %+v; want Added", e)
		}
		if e := byLabel["conflict.go"]; e.LabelColor != p.Deleted || e.DimImage {
			t.Errorf("overflow conflict.go = %+v; want Deleted", e)
		}
		if e := byLabel["bundle.js"]; e.LabelColor != p.TreeIgnored() || !e.DimImage {
			t.Errorf("overflow bundle.js = %+v; want TreeIgnored + DimImage", e)
		}
		if e := byLabel["index.ts"]; e.LabelColor != p.Added || e.DimImage {
			t.Errorf("overflow nested index.ts = %+v; want Added", e)
		}
		if e := byLabel["gone.txt"]; e.LabelColor != p.Deleted || !e.Strikethrough || e.DimImage {
			t.Errorf("overflow gone.txt = %+v; want Deleted + Strikethrough", e)
		}
	}

	// Closing repositories clears Git/ignore styling back to default.
	w.closeAllRepos()
	if got := w.tabVisualStyle(&theme.Dark, modTab, true); got != (tabStyle{textColor: theme.Dark.Text, bold: true}) {
		t.Errorf("after closeAllRepos modTab = %+v; want default active", got)
	}
	if got := w.tabVisualStyle(&theme.Dark, ignoredTab, false); got != (tabStyle{textColor: theme.Dark.Text2}) {
		t.Errorf("after closeAllRepos ignoredTab = %+v; want default inactive", got)
	}
}
