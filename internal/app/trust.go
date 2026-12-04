package app

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type workspaceTrust struct {
	id       gitx.WorkspaceIdentity
	ctx      context.Context
	cancel   context.CancelFunc
	changing bool
}

func (w *Workbench) allowWorkspace(id gitx.WorkspaceIdentity) {
	w.trust.id = id
	w.trust.ctx, w.trust.cancel = context.WithCancel(context.Background())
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
	ctx, id := w.trust.ctx, w.trust.id
	return func() error {
		if ctx == nil {
			return gitx.ErrWorkspaceChanged
		}
		if err := ctx.Err(); err != nil {
			return err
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

func (w *Workbench) manageWorkspaceTrust() {
	if w.ws == nil || w.ws.IsRemote() || w.trust.changing {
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
	w.trust.changing = true
	go func() {
		id, err := gitx.InspectWorkspace(ws.Root())
		w.update(func() {
			if ws != w.ws {
				return
			}
			w.trust.changing = false
			if err != nil {
				w.reportTrustError(err)
				return
			}
			w.askWorkspaceTrust(id)
		})
	}()
}

// askWorkspaceTrust asks whether to trust the open workspace of id; Cancel
// has the focus and keeps it restricted.
func (w *Workbench) askWorkspaceTrust(id gitx.WorkspaceIdentity) {
	ws := w.ws
	w.ask = &askRequest{title: locales.WorkspaceTrustTitle(), body: trustDescription(id),
		confirm: locales.WorkspaceTrustTitle(), open: true, do: func() {
			if ws == w.ws && !w.trust.changing {
				w.saveWorkspaceTrust(id)
			}
		}}
}

func trustDescription(id gitx.WorkspaceIdentity) string {
	lines := []string{locales.WorkspaceTrustHint(), "", locales.WorkspaceTrustFolder(id.Workspace.Path)}
	if id.Worktree.Path != "" {
		lines = append(lines, locales.WorkspaceTrustWorktree(id.Worktree.Path), locales.WorkspaceTrustMetadata(id.GitDir.Path))
		if id.CommonDir != id.GitDir {
			lines = append(lines, locales.WorkspaceTrustSharedMetadata(id.CommonDir.Path))
		}
	}
	return strings.Join(lines, "\n")
}

func (w *Workbench) saveWorkspaceTrust(id gitx.WorkspaceIdentity) {
	ws, dir := w.ws, w.stateDir()
	w.trust.changing = true
	go func() {
		err := session.SaveWorkspaceTrust(dir, id)
		w.update(func() {
			if ws != w.ws {
				return
			}
			w.trust.changing = false
			if err != nil {
				w.reportTrustError(err)
				return
			}
			delete(w.revokedTrust, id.Workspace.Path)
			w.stopWorkspaceTrust()
			w.allowWorkspace(id)
			w.detectGit()
			w.startIndex()
			w.dropResults()
			if w.aiOpen {
				w.aiMaybeAutoConnect()
			}
		})
	}()
}

func (w *Workbench) revokeWorkspaceTrust() {
	if w.ws == nil || w.trust.ctx == nil || w.trust.changing {
		return
	}
	ws, dir := w.ws, w.stateDir()
	if w.revokedTrust == nil {
		w.revokedTrust = make(map[string]bool)
	}
	w.revokedTrust[ws.Root()] = true
	w.stopWorkspaceTrust()
	w.stopLSP()
	w.resetAIChatOnWorkspaceChange()
	w.stopRepoDiscovery()
	w.closeAllRepos()
	for _, term := range slices.Clone(w.term.sessions) {
		if term.autoRoot == ws.Root() {
			w.dropSession(term)
		}
	}
	w.dropResults()
	w.startIndex()
	w.trust.changing = true
	go func() {
		err := session.RevokeWorkspaceTrust(dir, ws.Root())
		w.update(func() {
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
	// Wave 5 enables remote workspace trust banner once remote Git/LSP/ACP trust is wired.
	return w.ws != nil && !w.ws.IsRemote() && w.trust.ctx == nil && !w.trustBannerClosed[w.ws.Root()]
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
	root := w.ws.Root()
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
