package app

import (
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const recentMenuMax = 10

func (w *Workbench) recentFileRecordPath(path string, isRemote bool) (recordPath, workspaceID string, ok bool) {
	if path == "" {
		return "", "", false
	}
	if isRemote {
		if target, parsed := remoteuri.Parse(path); parsed {
			return target.URI(), w.workspaceID(), true
		}
		auth := w.remoteAuthority()
		if auth == "" || !strings.HasPrefix(path, "/") {
			return "", "", false
		}
		target := remoteuri.Target{Authority: auth, Path: fsutil.POSIXStyle().Clean(path)}
		return target.URI(), w.workspaceID(), true
	}
	if target, parsed := remoteuri.Parse(path); parsed {
		return target.URI(), "", true
	}
	if !filepath.IsAbs(path) {
		return "", "", false
	}
	path = filepath.Clean(path)
	wsID := ""
	if w.ws != nil && !w.ws.IsRemote() && w.ws.Contains(path) {
		wsID = w.ws.ID()
	}
	return path, wsID, true
}

func sameRecentFilePath(a, b string) bool {
	if remoteuri.IsSSH(a) || remoteuri.IsSSH(b) {
		return remoteuri.Equal(a, b)
	}
	return fsutil.EqualPath(a, b)
}

// noteRecentFile records a user-opened or saved file in the persistent recent
// files list.
func (w *Workbench) noteRecentFile(path string, isRemote bool) {
	if w.shutDown || w.suppressRecentFileRecord || path == "" {
		return
	}
	recordPath, wsID, ok := w.recentFileRecordPath(path, isRemote)
	if !ok {
		return
	}
	dir := w.stateDir()
	if dir == "" {
		entries := slices.DeleteFunc(slices.Clone(w.recentFiles), func(e session.RecentFileEntry) bool {
			return sameRecentFilePath(e.Path, recordPath)
		})
		entries = append([]session.RecentFileEntry{{Path: recordPath, Workspace: wsID, Opened: time.Now().UTC()}}, entries...)
		if len(entries) > session.RecentFilesLimit {
			entries = entries[:session.RecentFilesLimit]
		}
		w.setRecentFiles(entries)
		return
	}
	w.recentFilesGen++
	gen := w.recentFilesGen
	w.recentJobs.Go(func() {
		if err := session.AddRecentFile(dir, recordPath, wsID); err != nil {
			slog.Error("save recent file", "error", err)
			return
		}
		entries := session.RecentFiles(dir)
		w.update(func() {
			if gen == w.recentFilesGen {
				w.setRecentFiles(entries)
			}
		})
	})
}

func (w *Workbench) setRecentFiles(entries []session.RecentFileEntry) {
	w.recentFiles = entries
	w.rebuildAppMenu()
	w.syncDockRecentDocuments(false)
}

func (w *Workbench) removeRecentFile(path string) {
	dir := w.stateDir()
	if w.shutDown {
		return
	}
	if dir == "" {
		entries := slices.DeleteFunc(slices.Clone(w.recentFiles), func(e session.RecentFileEntry) bool {
			return sameRecentFilePath(e.Path, path)
		})
		w.setRecentFiles(entries)
		return
	}
	w.recentFilesGen++
	gen := w.recentFilesGen
	w.recentJobs.Go(func() {
		_ = session.RemoveRecentFile(dir, path)
		entries := session.RecentFiles(dir)
		w.update(func() {
			if gen != w.recentFilesGen {
				return
			}
			w.setRecentFiles(entries)
		})
	})
}

func (w *Workbench) clearRecentFiles() {
	dir := w.stateDir()
	if w.shutDown {
		return
	}
	if dir == "" {
		w.setRecentFiles(nil)
		return
	}
	w.recentFilesGen++
	gen := w.recentFilesGen
	w.recentJobs.Go(func() {
		_ = session.ClearRecentFiles(dir)
		w.update(func() {
			if gen != w.recentFilesGen {
				return
			}
			w.setRecentFiles(nil)
		})
	})
}

func (w *Workbench) clearAllRecent() {
	dir := w.stateDir()
	if w.shutDown {
		return
	}
	if dir == "" {
		w.recentFolders = nil
		w.recentFiles = nil
		w.rebuildAppMenu()
		w.syncDockMenu()
		return
	}
	w.recentGen++
	w.recentFilesGen++
	gen, fileGen := w.recentGen, w.recentFilesGen
	w.recentJobs.Go(func() {
		_ = session.ClearRecent(dir)
		_ = session.ClearRecentFiles(dir)
		w.update(func() {
			if gen == w.recentGen {
				w.recentFolders = nil
			}
			if fileGen == w.recentFilesGen {
				w.recentFiles = nil
			}
			w.rebuildAppMenu()
			w.syncDockMenu()
			w.syncDockRecentDocuments(false)
		})
	})
}

// dockRecentCombinedPaths merges local non-missing recent folders and recent
// files in newest-first order up to dockRecentDocsMax.
func dockRecentCombinedPaths(folders []session.RecentEntry, files []session.RecentFileEntry) []string {
	if len(files) == 0 {
		return dockRecentPaths(folders)
	}
	type candidate struct {
		path   string
		opened time.Time
		rank   int
	}
	all := make([]candidate, 0, len(folders)+len(files))
	for i, e := range folders {
		if e.Missing || e.Path == "" || remoteuri.IsSSH(e.Path) || workspace.IsUntitledID(e.Path) {
			continue
		}
		all = append(all, candidate{path: e.Path, opened: e.Opened, rank: i})
	}
	offset := len(folders)
	for i, e := range files {
		if e.Missing || e.Path == "" || remoteuri.IsSSH(e.Path) {
			continue
		}
		all = append(all, candidate{path: e.Path, opened: e.Opened, rank: offset + i})
	}
	slices.SortStableFunc(all, func(a, b candidate) int {
		if c := b.opened.Compare(a.opened); c != 0 {
			return c
		}
		return a.rank - b.rank
	})
	var paths []string
	for _, c := range all {
		if slices.ContainsFunc(paths, func(p string) bool { return fsutil.EqualPath(p, c.path) }) {
			continue
		}
		paths = append(paths, c.path)
		if len(paths) == dockRecentDocsMax {
			break
		}
	}
	return paths
}

func (w *Workbench) syncDockRecentDocuments(force bool) {
	if w.goos != "darwin" || w.host == nil || !mygo.App.IsReady() {
		return
	}
	w.syncRecentDocumentPaths(dockRecentCombinedPaths(w.recentFolders, w.recentFiles), force)
}

func (w *Workbench) openRecentFile(e session.RecentFileEntry, toSide bool) {
	if e.Missing {
		w.toast(locales.RecentFileMissingToast())
		return
	}
	if target, ok := remoteuri.Parse(e.Path); ok {
		if w.ws != nil && w.ws.IsRemote() && w.hasRemoteAuthority(target.Authority) {
			posix := fsutil.POSIXStyle()
			clean := posix.Clean(target.Path)
			if posix.Within(w.ws.Root(), clean) && !posix.Equal(w.ws.Root(), clean) {
				if toSide {
					w.openDocumentToSide(clean, false, workspaceDocument)
				} else {
					w.openFile(clean, false)
				}
				return
			}
			if toSide {
				w.openRemoteDocumentToSide(clean)
			} else {
				w.openRemoteExternalFile(clean, false)
			}
			return
		}
		w.openRemoteAuthority(target.Authority, []cli.Target{{Path: target.URI()}})
		return
	}
	if w.ws != nil && !w.ws.IsRemote() {
		if pathInWS := cliWorkspacePathInRoots(w.ws.ID(), w.ws.Roots(), e.Path); pathInWS != "" {
			if toSide {
				w.openDocumentToSide(pathInWS, false, workspaceDocument)
			} else {
				w.openFile(pathInWS, false)
			}
			return
		}
	}
	if toSide {
		w.openExternalFileToSide(e.Path)
		return
	}
	w.openExternalFile(e.Path, false)
}

func (w *Workbench) openRemoteDocumentToSide(path string) {
	dst := 1 - w.activeGroup
	if !w.splitOpen {
		dst = 1
		w.splitOpen = true
	}
	if tab := w.openRemoteDocument(path, false, dst, externalDocument); tab != nil {
		w.tabGroup[dst].tabRevealID = tab.id
	}
}

func (w *Workbench) openExternalFileToSide(path string) {
	if w.ws == nil || w.scopedTab(path, -1, standaloneDocument) != nil {
		if !w.ensureStandaloneDrafts(func() { w.openExternalFileToSide(path) }, nil) {
			return
		}
		w.openDocumentToSide(path, false, standaloneDocument)
		return
	}
	w.openDocumentToSide(path, false, externalDocument)
}

// recentFileRow renders one recent file entry on the Welcome page.
func (w *Workbench) recentFileRow(c *ui.Context, p *theme.Palette, e session.RecentFileEntry) ui.Element {
	name := projectBaseName(e.Path)
	parent := formatParentPath(e.Path, w.opts.HomeDir)
	tip := formatDisplayPath(e.Path, w.opts.HomeDir)
	current := w.isRecentFileActive(e.Path)

	row := ui.Row(c).Height(theme.RecentRowHeight).Gap(theme.Space2).Radius(theme.RadiusS).
		Padding(0, theme.Space4, 0, 0)
	hovered := row.Hovered()
	if hovered {
		row.Background(p.Hover)
	}
	row.Children(func() {
		btn := ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).Height(theme.RecentRowHeight).
			Padding(0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).Justify(ui.Start).
			Label(name).Tooltip(tip).Cursor(ui.CursorPointer)
		if e.Missing {
			btn.Description(locales.RecentMissing())
		}
		nameColor := p.Text
		if e.Missing {
			nameColor = p.Text3
			btn.Opacity(theme.ExitedCapsuleAlpha)
		}
		btn.Children(func() {
			ui.Image(c, fileicons.Lookup(name, false, false)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
			ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).
				TextColor(nameColor).SingleLine().Shrink(0).MaxWidth(theme.TabTitleMax)
			ui.Text(c, parent).FontSize(theme.FontCaption).TextColor(p.Text3).
				SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			if e.Missing {
				ui.Text(c, locales.RecentMissing()).FontSize(theme.FontCaption).TextColor(p.Text3).
					SingleLine().Shrink(0)
			} else if current {
				ui.Text(c, locales.OmniCurrent()).FontSize(theme.FontCaption).TextColor(p.AccentText).
					SingleLine().Shrink(0)
			}
		})
		btn.OnClick(func() { w.openRecentFile(e, false) })
		if hovered && !e.Missing {
			IconButton{Icon: icons.SplitEditor, Label: locales.ActionOpenToSide()}.
				Build(c.Key("open-side")).OnClick(func() { w.openRecentFile(e, true) })
		}
		if hovered || e.Missing {
			IconButton{Icon: icons.Close, Label: locales.ActionRemoveRecent()}.
				Build(c.Key("remove")).Cursor(ui.CursorPointer).OnClick(func() { w.removeRecentFile(e.Path) })
		}
	})
	w.contextMenu(row, func() []menuEntry { return w.recentFileMenuEntries(e) })
	return row
}

func (w *Workbench) isRecentFileActive(entryPath string) bool {
	t := w.activeTab()
	if t == nil || t.path == "" {
		return false
	}
	if recordPath, _, ok := w.recentFileRecordPath(t.path, t.isRemoteTab()); ok {
		return sameRecentFilePath(recordPath, entryPath)
	}
	return sameRecentFilePath(t.path, entryPath)
}

func (w *Workbench) recentFileMenuEntries(e session.RecentFileEntry) []menuEntry {
	isRemote := remoteuri.IsSSH(e.Path)
	entries := []menuEntry{
		{
			Icon:     icons.OpenFile,
			Label:    locales.ActionOpenFile(),
			Disabled: e.Missing,
			Do:       func() { w.openRecentFile(e, false) },
		},
		{
			Icon:     icons.SplitEditor,
			Label:    locales.ActionOpenToSide(),
			Disabled: e.Missing,
			Do:       func() { w.openRecentFile(e, true) },
		},
		{Sep: true},
		{
			Icon:  icons.Copy,
			Label: locales.ActionCopyPath(),
			Do:    func() { w.services.WriteClipboard(e.Path) },
		},
	}
	if !isRemote {
		entries = append(entries, menuEntry{
			Icon:     icons.FolderOpen,
			Label:    w.revealLabel(),
			Disabled: e.Missing,
			Do:       func() { mygo.Shell.ShowItemInFolder(e.Path) },
		})
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:  icons.Close,
			Label: locales.ActionRemoveRecent(),
			Do:    func() { w.removeRecentFile(e.Path) },
		},
		menuEntry{
			Icon:  icons.Clear,
			Label: locales.ActionClearRecent(),
			Do:    w.clearRecentFiles,
		},
	)
	return entries
}

// recentFilePickerItems builds omnibar rows for w.recentFiles matching query.
func (w *Workbench) recentFilePickerItems(query string) []omniItem {
	if len(w.recentFiles) == 0 {
		return []omniItem{{title: locales.OmniNoRecentFiles(), icon: icons.Info, disabled: true}}
	}
	found := w.matchedRecentFileItems(query, 0)
	if len(found) == 0 {
		return []omniItem{{title: locales.OmniNoMatchingFiles(), icon: icons.Info, disabled: true}}
	}
	slices.SortStableFunc(found, func(a, b scoredOmniItem) int {
		if a.nameMatch != b.nameMatch {
			if a.nameMatch {
				return -1
			}
			return 1
		}
		return b.score - a.score
	})
	items := make([]omniItem, len(found))
	for i, f := range found {
		items[i] = f.it
	}
	return items
}

type scoredOmniItem struct {
	it        omniItem
	nameMatch bool
	score     int
}

func (w *Workbench) matchedRecentFileItems(query string, baseOrder int) []scoredOmniItem {
	query = strings.TrimSpace(query)
	found := make([]scoredOmniItem, 0, len(w.recentFiles))
	for i, entry := range w.recentFiles {
		title := projectBaseName(entry.Path)
		displayPath := formatParentPath(entry.Path, w.opts.HomeDir)
		hl, score, ok := fuzzy(query, title)
		nameMatch := ok
		var dhl []int
		if !ok {
			if dp, ds, dok := fuzzy(query, displayPath); dok {
				dhl, score, ok = dp, ds, true
			}
		}
		if !ok {
			continue
		}
		if query == "" {
			score = -(baseOrder + i)
		}
		detail := displayPath
		if entry.Missing {
			missing := locales.RecentMissing()
			if displayPath == "" {
				detail = missing
			} else {
				prefix := missing + " · "
				detail = prefix + displayPath
				if len(dhl) > 0 {
					shifted := make([]int, len(dhl))
					for j, off := range dhl {
						shifted[j] = off + len(prefix)
					}
					dhl = shifted
				}
			}
		}
		current := !entry.Missing && w.isRecentFileActive(entry.Path)
		e := entry
		found = append(found, scoredOmniItem{
			it: omniItem{
				title:    title,
				hl:       hl,
				detail:   detail,
				dhl:      dhl,
				file:     title,
				on:       current,
				disabled: e.Missing,
				run: func(split bool) {
					w.openRecentFile(e, split)
				},
			},
			nameMatch: nameMatch,
			score:     score,
		})
	}
	return found
}
