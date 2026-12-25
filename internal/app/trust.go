package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type workspaceTrust struct {
	id       gitx.WorkspaceIdentity
	ids      []gitx.WorkspaceIdentity
	ctx      context.Context
	cancel   context.CancelFunc
	changing bool
}

func (w *Workbench) allowWorkspace(id gitx.WorkspaceIdentity) {
	w.allowWorkspaceMulti([]gitx.WorkspaceIdentity{id})
}

func (w *Workbench) allowWorkspaceMulti(ids []gitx.WorkspaceIdentity) {
	w.trust.ids = slices.Clone(ids)
	if len(ids) > 0 {
		w.trust.id = ids[0]
	} else {
		w.trust.id = gitx.WorkspaceIdentity{}
	}
	w.trust.ctx, w.trust.cancel = context.WithCancel(context.Background())
}

func (w *Workbench) trustIdentities() []gitx.WorkspaceIdentity {
	if len(w.trust.ids) > 0 {
		return w.trust.ids
	}
	if w.trust.id.Workspace.Path != "" {
		return []gitx.WorkspaceIdentity{w.trust.id}
	}
	return nil
}

func (w *Workbench) trustIdentityFor(root string) *gitx.WorkspaceIdentity {
	if w.trust.ctx == nil || root == "" {
		return nil
	}
	for _, id := range w.trustIdentities() {
		if fsutil.EqualPath(id.Workspace.Path, root) {
			copyID := id
			return &copyID
		}
	}
	return nil
}

func (w *Workbench) stopWorkspaceTrust() {
	if w.trust.cancel != nil {
		w.trust.cancel()
	}
	w.trust = workspaceTrust{}
	w.gitGen++
	w.gitReady, w.gitEnv = false, gitEnv{}
}

func (w *Workbench) trustGuard() func() error {
	ctx, id, ids := w.trust.ctx, w.trust.id, slices.Clone(w.trust.ids)
	return func() error {
		if ctx == nil {
			return gitx.ErrWorkspaceChanged
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(ids) > 0 {
			for _, item := range ids {
				if err := item.Validate(); err != nil {
					return err
				}
			}
			return nil
		}
		return id.Validate()
	}
}

func (w *Workbench) searchGit() (string, *gitx.Git, []string, *gitx.WorkspaceIdentity) {
	if w.trust.ctx == nil || !w.gitReady {
		return "", nil, nil, nil
	}
	id := w.trust.id
	var bin *gitx.Git
	if w.gitEnv.bin.WSLDistro != "" {
		b := w.gitEnv.bin
		bin = &b
	}
	return w.gitEnv.path, bin, w.gitEnv.env, &id
}

// svnClient is the Subversion client search and the file index read
// svn:ignore rules with, looked up on the login shell's PATH. Like Git it
// runs only once the workspace is trusted, which trust being set reports.
func svnClient(trust *gitx.WorkspaceIdentity) string {
	if trust == nil {
		return ""
	}
	return "svn"
}

func (w *Workbench) statusTrust(c *ui.Context, p *theme.Palette) {
	if w.ws == nil {
		return
	}
	label, icon := locales.WorkspaceTrustRestricted(), icons.Warning
	if w.trust.ctx != nil {
		label, icon = locales.WorkspaceTrustTrusted(), icons.Check
	}
	statusButton(c.Key("workspace-trust"), p, label, locales.WorkspaceTrustTitle(), func() {
		ui.Icon(c, icon).FontSize(theme.IconSmall)
		ui.Text(c, label)
	}).OnClick(w.manageWorkspaceTrust)
}

func (w *Workbench) trustScopeKey() string {
	if w.ws == nil {
		return ""
	}
	return w.ws.ID()
}

func (w *Workbench) manageWorkspaceTrust() {
	if w.ws == nil || w.trust.changing {
		return
	}
	if w.trust.ctx != nil {
		ws := w.ws
		w.ask = &askRequest{title: locales.WorkspaceTrustRevoke(), body: locales.WorkspaceTrustRevokeHint(),
			confirm: locales.WorkspaceTrustRevoke(), open: true, do: func() {
				if ws == w.ws {
					w.revokeWorkspaceTrust()
				}
			}}
		return
	}
	ws := w.ws
	isRemote := ws.IsRemote()
	var sess *remotessh.Session
	var wsHandleID string
	var ctx context.Context
	if isRemote {
		sess = w.remote.session
		wsHandleID = w.remoteWorkspaceHandleID()
		if sess == nil || wsHandleID == "" {
			return
		}
		ctx = w.wsCtx
		if ctx == nil {
			ctx = w.ctx
		}
		if ctx == nil {
			ctx = context.Background()
		}
	}
	w.trust.changing = true
	roots := ws.Roots()
	go func() {
		var ids []gitx.WorkspaceIdentity
		var err error
		if isRemote {
			remoteGit := (gitx.Git{}).WithRemote(sess.Authority(), sess.GitBackend(wsHandleID))
			var id gitx.WorkspaceIdentity
			id, err = remoteGit.InspectWorkspace(ctx, ws.Root())
			if err == nil {
				ids = []gitx.WorkspaceIdentity{id}
			}
		} else {
			ids = make([]gitx.WorkspaceIdentity, 0, len(roots))
			for _, root := range roots {
				id, ierr := gitx.InspectWorkspace(root)
				if ierr != nil {
					err = ierr
					break
				}
				ids = append(ids, id)
			}
		}
		w.update(func() {
			if ws != w.ws {
				return
			}
			w.trust.changing = false
			if err != nil {
				w.reportTrustError(err)
				return
			}
			w.askWorkspaceTrustMulti(ids)
		})
	}()
}

// askWorkspaceTrust asks whether to trust the open workspace of id; Cancel
// has the focus and keeps it restricted.
func (w *Workbench) askWorkspaceTrust(id gitx.WorkspaceIdentity) {
	w.askWorkspaceTrustMulti([]gitx.WorkspaceIdentity{id})
}

func (w *Workbench) askWorkspaceTrustMulti(ids []gitx.WorkspaceIdentity) {
	ws := w.ws
	w.ask = &askRequest{title: locales.WorkspaceTrustTitle(), body: trustDescriptionMulti(ids),
		confirm: locales.WorkspaceTrustTitle(), open: true, do: func() {
			if ws == w.ws && !w.trust.changing {
				w.saveWorkspaceTrustMulti(ids)
			}
		}}
}

func trustDescription(id gitx.WorkspaceIdentity) string {
	return trustDescriptionMulti([]gitx.WorkspaceIdentity{id})
}

func trustDescriptionMulti(ids []gitx.WorkspaceIdentity) string {
	lines := []string{locales.WorkspaceTrustHint()}
	for _, id := range ids {
		lines = append(lines, "", locales.WorkspaceTrustFolder(id.Workspace.Path))
		if id.Worktree.Path != "" {
			lines = append(lines, locales.WorkspaceTrustWorktree(id.Worktree.Path), locales.WorkspaceTrustMetadata(id.GitDir.Path))
			if id.CommonDir != id.GitDir {
				lines = append(lines, locales.WorkspaceTrustSharedMetadata(id.CommonDir.Path))
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (w *Workbench) saveWorkspaceTrust(id gitx.WorkspaceIdentity) {
	w.saveWorkspaceTrustMulti([]gitx.WorkspaceIdentity{id})
}

func (w *Workbench) saveWorkspaceTrustMulti(ids []gitx.WorkspaceIdentity) {
	ws, dir := w.ws, w.stateDir()
	if ws == nil || len(ids) == 0 {
		return
	}
	isRemote := ws.IsRemote()
	wsID := ws.ID()
	var sess *remotessh.Session
	var wsHandleID string
	var ctx context.Context
	if isRemote {
		sess = w.remote.session
		wsHandleID = w.remoteWorkspaceHandleID()
		ctx = w.wsCtx
		if ctx == nil {
			ctx = w.ctx
		}
		if ctx == nil {
			ctx = context.Background()
		}
	}
	w.trust.changing = true
	savedIDs := slices.Clone(ids)
	go func() {
		var err error
		if isRemote {
			if sess == nil || wsHandleID == "" {
				err = remotessh.ErrSessionDisconnected
			} else if err = session.SaveRemoteWorkspaceTrust(dir, wsID, savedIDs[0]); err == nil {
				err = sess.SetRestricted(ctx, wsHandleID, false)
			}
		} else {
			for _, id := range savedIDs {
				if serr := session.SaveWorkspaceTrust(dir, id); serr != nil {
					err = serr
					break
				}
			}
		}
		w.update(func() {
			w.forgetTrustedFolders()
			if ws != w.ws {
				return
			}
			w.trust.changing = false
			if err != nil {
				w.reportTrustError(err)
				return
			}
			delete(w.revokedTrust, wsID)
			if !isRemote {
				for _, id := range savedIDs {
					delete(w.revokedTrust, id.Workspace.Path)
				}
			}
			w.stopWorkspaceTrust()
			w.allowWorkspaceMulti(savedIDs)
			w.refreshPythonEnv()
			w.detectGit()
			if isRemote {
				w.startIndex()
			}
			w.reloadSnippets()
			w.dropResults()
			if isRemote {
				w.resetAIAgentsCache()
			}
			if w.aiOpen {
				w.aiMaybeAutoConnect()
			} else if isRemote && w.settingsTabVisible() {
				w.detectAIAgents()
			}
			w.maybeAutoStartTerminal()
		})
	}()
}

// revokeWorkspaceTrust revokes the trust in every folder of the workspace.
func (w *Workbench) revokeWorkspaceTrust() {
	if w.ws == nil {
		return
	}
	if w.ws.IsRemote() {
		w.revokeTrustIn([]string{w.ws.ID()})
		return
	}
	records := w.ws.Roots()
	for _, id := range w.trustIdentities() {
		if !slices.Contains(records, id.Workspace.Path) {
			records = append(records, id.Workspace.Path)
		}
	}
	w.revokeTrustIn(records)
}

// revokeTrustIn revokes the trust recorded for records, which the workspace
// relies on, and restricts the whole workspace.
func (w *Workbench) revokeTrustIn(records []string) {
	if w.ws == nil || w.trust.ctx == nil || w.trust.changing {
		return
	}
	ws, dir := w.ws, w.stateDir()
	isRemote := ws.IsRemote()
	wsID := ws.ID()
	roots := ws.Roots()
	var sess *remotessh.Session
	var wsHandleID string
	var ctx context.Context
	if isRemote {
		sess = w.remote.session
		wsHandleID = w.remoteWorkspaceHandleID()
		ctx = w.wsCtx
		if ctx == nil {
			ctx = w.ctx
		}
		if ctx == nil {
			ctx = context.Background()
		}
	}
	if w.revokedTrust == nil {
		w.revokedTrust = make(map[string]bool)
	}
	w.revokedTrust[wsID] = true
	for _, r := range records {
		w.revokedTrust[r] = true
	}
	w.stopWorkspaceTrust()
	w.refreshPythonEnv()
	w.stopLSP()
	if isRemote {
		w.resetRemoteAIRuntime()
	} else {
		w.resetAIChatOnWorkspaceChange()
	}
	w.stopRepoDiscovery()
	w.closeAllRepos()
	for _, term := range slices.Clone(w.term.sessions) {
		if term.autoRoot == wsID || slices.Contains(roots, term.autoRoot) {
			w.closeSession(term.id)
		}
	}
	w.dropResults()
	w.startIndex()
	w.trust.changing = true
	go func() {
		var err error
		for _, r := range records {
			err = errors.Join(err, session.RevokeWorkspaceTrust(dir, r))
		}
		if isRemote && sess != nil && wsHandleID != "" {
			err = errors.Join(err, sess.SetRestricted(ctx, wsHandleID, true))
		}
		w.update(func() {
			w.forgetTrustedFolders()
			if ws != w.ws {
				return
			}
			w.trust.changing = false
			if err != nil {
				w.reportTrustError(err)
			}
		})
	}()
}

func (w *Workbench) reportTrustError(err error) {
	msg := locales.WorkspaceTrustFailed(err.Error())
	w.logf(outputApp, true, msg)
	w.toast(msg)
}

// trustBannerShown reports whether the restricted mode banner shows: a
// folder is open, untrusted, and its banner was not closed.
func (w *Workbench) trustBannerShown() bool {
	return w.ws != nil && w.trust.ctx == nil && !w.trustBannerClosed[w.trustScopeKey()]
}

// trustBannerHeight is the height the restricted mode banner takes.
func (w *Workbench) trustBannerHeight() float32 {
	if w.trustBannerShown() {
		return theme.BannerHeight
	}
	return 0
}

// trustBanner is the bar under the title bar telling that the folder open
// is in restricted mode, with a link to trust it, until it is trusted or
// closed.
func (w *Workbench) trustBanner(c *ui.Context, p *theme.Palette) {
	if !w.trustBannerShown() {
		return
	}
	root := w.trustScopeKey()
	ui.Row(c.Key("trust-banner")).Height(theme.BannerHeight).Shrink(0).Padding(0, theme.Space8, 0, theme.Space14).
		Gap(theme.Space8).Background(p.Accent).Role(ui.RoleAlert).Children(func() {
		ui.Icon(c, icons.ShieldAlert).FontSize(theme.IconSize).TextColor(p.OnAccent)
		ui.Text(c, locales.WorkspaceTrustBanner()).FontSize(theme.FontUI).TextColor(p.OnAccent).
			SingleLine().MinWidth(0).Shrink(1)
		bannerLink(c.Key("trust-banner-manage"), p, locales.WorkspaceTrustBannerManage()).
			OnClick(w.manageWorkspaceTrust)
		ui.Spacer(c)
		IconButton{Icon: icons.Close, Label: locales.WorkspaceTrustBannerClose(), Tint: p.OnAccent}.
			Build(c.Key("trust-banner-close")).OnClick(func() {
			if w.trustBannerClosed == nil {
				w.trustBannerClosed = make(map[string]bool)
			}
			w.trustBannerClosed[root] = true
		})
	})
}

// bannerLink is an underlined text button on the accent, as the restricted
// mode banner's.
func bannerLink(c *ui.Context, p *theme.Palette, label string) ui.Element {
	b := ui.ButtonBase(c).Height(theme.ButtonSmallHeight).Padding(0, theme.Space6).Radius(theme.RadiusS).
		Shrink(0).Label(label).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.OnAccent).
			Underline().SingleLine()
	})
	return b
}
