package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/recovery"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

type gitRecoveryState struct {
	ws      *workspace.Workspace
	rs      *repoState
	repo    *gitx.Repo
	repoGen uint64
	ctx     context.Context
	open    bool
	loading bool
	err     error
	items   []gitRecoveryItem
}

type gitRecoveryItem struct {
	id, root, backupPath string
	paths                []string
	unverified           int
	windows              bool
}

func (w *Workbench) canShowGitRecovery() bool {
	return w.ws != nil && (recovery.Enabled || w.git.repo != nil && w.stateDir() != "")
}

func (w *Workbench) gitRecoveryAction() func() {
	ws, rs := w.ws, w.git.repoState
	gen := rs.gen
	return func() {
		if w.ws == ws && w.git.repoIsCurrent(rs, gen) {
			w.openGitRecovery()
		}
	}
}

func (w *Workbench) openGitRecovery() {
	if !w.canShowGitRecovery() {
		return
	}
	rs := w.git.repoState
	d := &gitRecoveryState{ws: w.ws, rs: rs, repo: rs.repo, repoGen: rs.gen, ctx: w.wsCtx, open: true}
	if d.repo != nil {
		d.ctx = rs.ctx
	}
	w.recoveryDialog = d
	w.loadGitRecovery(d)
}

func (w *Workbench) currentGitRecovery(d *gitRecoveryState) bool {
	if w.recoveryDialog != d || w.ws != d.ws {
		return false
	}
	if d.repo == nil {
		return true
	}
	if d.rs != nil {
		return w.git.repoIsCurrent(d.rs, d.repoGen) && d.rs.repo == d.repo
	}
	return w.git.repo == d.repo
}

func (w *Workbench) loadGitRecovery(d *gitRecoveryState) {
	d.loading = true
	stateDir := w.stateDir()
	roots := gitRecoveryRoots(d.ws, d.rs, d.repo)
	go func() {
		items, err := readGitRecovery(d.ctx, roots, d.repo, stateDir != "")
		w.update(func() {
			if w.currentGitRecovery(d) {
				d.items, d.err, d.loading = items, err, false
			}
		})
	}()
}

// gitRecoveryRoots are the folders whose removed items the recovery dialog
// lists: the workspace folder of rs when it has a repository, else every
// workspace folder.
func gitRecoveryRoots(ws *workspace.Workspace, rs *repoState, repo *gitx.Repo) []string {
	if repo != nil && rs != nil && rs.repo == repo && rs.wsRoot != "" {
		return []string{rs.wsRoot}
	}
	return ws.Roots()
}

// readGitRecovery lists the discard backups of repo and the removed items of
// roots and of the repository's root.
func readGitRecovery(ctx context.Context, roots []string, repo *gitx.Repo, tracked bool) ([]gitRecoveryItem, error) {
	var items []gitRecoveryItem
	var err error
	roots = slices.Clone(roots)
	if repo != nil {
		if tracked {
			var backups []gitx.DiscardBackup
			backups, err = repo.ListDiscardBackupsContext(ctx)
			for _, backup := range backups {
				items = append(items, describeGitBackup(repo.Root(), backup))
			}
		}
		if !slices.ContainsFunc(roots, func(root string) bool { return fsutil.EqualPath(root, repo.Root()) }) {
			roots = append(roots, repo.Root())
		}
	}
	if recovery.Enabled {
		for _, root := range roots {
			if ctx.Err() != nil {
				return items, errors.Join(err, ctx.Err())
			}
			found, readErr := recovery.List(root)
			err = errors.Join(err, readErr)
			for _, item := range found {
				items = append(items, gitRecoveryItem{id: item.ID, root: root, backupPath: item.Payload,
					paths: []string{item.Path}, windows: true})
			}
		}
	}
	return items, err
}

func describeGitBackup(root string, backup gitx.DiscardBackup) gitRecoveryItem {
	item := gitRecoveryItem{id: backup.ID, root: root, backupPath: backup.Directory}
	for _, file := range backup.Files {
		item.paths = append(item.paths, filepath.Join(root, filepath.FromSlash(file.Path)))
		if file.Unverified {
			item.unverified++
		}
	}
	return item
}

func (w *Workbench) restoreGitRecovery(d *gitRecoveryState, item gitRecoveryItem) {
	if !w.currentGitRecovery(d) || d.loading || item.unverified == len(item.paths) {
		return
	}
	d.loading = true
	go func() {
		err := item.restore(d.ctx, d.repo)
		w.update(func() {
			if !w.currentGitRecovery(d) {
				return
			}
			if err != nil {
				msg := locales.GitRecoveryRestoreFailed(err.Error())
				w.logf(outputGit, true, msg)
				w.toast(msg)
			} else {
				w.toast(locales.GitRestored())
			}
			for _, path := range item.paths {
				if tab := w.scopedTab(path, -1, workspaceDocument); tab != nil {
					w.check(tab)
				}
				if parent := filepath.Dir(path); d.ws.Contains(parent) {
					w.listDir(parent)
				}
			}
			w.refreshGit()
			w.loadGitRecovery(d)
		})
	}()
}

func (item gitRecoveryItem) restore(ctx context.Context, repo *gitx.Repo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if item.windows {
		return recovery.Restore(item.root, item.id)
	}
	return repo.RestoreDiscardBackupContext(ctx, item.id)
}

func (w *Workbench) gitRecoveryView(c *ui.Context, p *theme.Palette) {
	d := w.recoveryDialog
	if d == nil {
		return
	}
	if !d.open || !w.currentGitRecovery(d) {
		w.recoveryDialog = nil
		return
	}
	ui.DialogBase(c.Key("git-recovery"), &d.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).Padding(theme.Space20).Gap(theme.Space8).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleDialog).Label(locales.GitRecoveryTitle())
		panel.Children(func() {
			ui.Text(c, locales.GitRecoveryTitle()).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			ui.Text(c, locales.GitRecoveryHint()).FontSize(theme.FontUI).TextColor(p.Text2)
			if d.err != nil {
				ui.Text(c, locales.GitRecoveryListFailed(d.err.Error())).FontSize(theme.FontUI).TextColor(p.Warning)
			}
			switch {
			case d.loading:
				ui.Text(c, locales.GitRecoveryLoading()).FontSize(theme.FontUI).TextColor(p.Text2)
			case len(d.items) == 0 && d.err == nil:
				ui.Text(c, locales.GitRecoveryEmpty()).FontSize(theme.FontUI).TextColor(p.Text2)
			}
			if len(d.items) > 0 {
				ui.Scroll(c).MaxHeight(theme.DialogListMax).AlignItems(ui.Stretch).Gap(theme.Space6).Children(func() {
					for _, item := range d.items {
						w.gitRecoveryRow(c.Key(item.root+":"+item.id), p, d, item)
					}
				})
			}
			ui.Row(c).Gap(theme.Space8).Children(func() {
				ui.Spacer(c)
				textButton(c.Key("recovery-close"), p, locales.ActionOK(), buttonPrimary).AutoFocus().
					OnClick(func() { d.open = false })
			})
		})
	})
}

func (w *Workbench) gitRecoveryRow(c *ui.Context, p *theme.Palette, d *gitRecoveryState, item gitRecoveryItem) {
	ui.Row(c).Gap(theme.Space6).Padding(theme.Space6).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space3).Children(func() {
			const maxShown = 3
			names := make([]string, 0, min(maxShown, len(item.paths)))
			for _, path := range item.paths[:min(maxShown, len(item.paths))] {
				rel, err := filepath.Rel(item.root, path)
				if err != nil {
					rel = path
				}
				names = append(names, rel)
			}
			if extra := len(item.paths) - len(names); extra > 0 {
				names = append(names, locales.GitRecoveryMoreFiles(extra))
			}
			ui.Text(c, strings.Join(names, "\n")).FontSize(theme.FontUI).TextColor(p.Text).
				Tooltip(strings.Join(item.paths, "\n"))
			if item.unverified > 0 {
				ui.Text(c, locales.GitRecoveryUnverified(item.unverified)).FontSize(theme.FontSmall).TextColor(p.Warning)
			}
		})
		IconButton{Icon: icons.Copy, Label: locales.GitRecoveryCopyPath()}.Build(c.Key("copy-recovery-path")).
			OnClick(func() { w.services.WriteClipboard(item.backupPath) })
		IconButton{Icon: icons.ArrowLeft, Label: locales.GitRecoveryRestore(),
			Disabled: d.loading || item.unverified == len(item.paths)}.Build(c.Key("restore-recovery")).
			OnClick(func() { w.restoreGitRecovery(d, item) })
	})
}
