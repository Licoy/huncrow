package app

import (
	"path"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// trustedFolders is the list of trusted folders on the settings page.
type trustedFolders struct {
	roots           []string
	err             error
	loaded, loading bool
	gen             uint64
}

// ensureTrustedFoldersLoaded reads the list in the background unless it is
// known already.
func (w *Workbench) ensureTrustedFoldersLoaded() {
	l := &w.trustedFolders
	if l.loaded || l.loading {
		return
	}
	l.loading = true
	l.gen++
	gen, dir := l.gen, w.stateDir()
	go func() {
		roots, err := session.ListWorkspaceTrust(dir)
		w.update(func() {
			if l := &w.trustedFolders; l.gen == gen {
				l.roots, l.err, l.loaded, l.loading = roots, err, true, false
			}
		})
	}()
}

// forgetTrustedFolders has the list read again when it next shows, keeping
// what it shows until then.
func (w *Workbench) forgetTrustedFolders() {
	l := &w.trustedFolders
	l.gen++
	l.loaded, l.loading = false, false
}

func (w *Workbench) trustedFoldersMatch(matches func(...string) bool) bool {
	if matches(locales.SettingsTrustedFolders(), locales.SettingsTrustedFoldersHint()) {
		return true
	}
	w.ensureTrustedFoldersLoaded()
	return matches(w.trustedFolders.roots...)
}

// holdsTrust reports whether the open workspace relies on the trust in root,
// a path or ssh:// URI as session.ListWorkspaceTrust returns it.
func (w *Workbench) holdsTrust(root string) bool {
	if w.ws == nil || w.trust.ctx == nil {
		return false
	}
	if w.ws.IsRemote() {
		return w.ws.ID() == root
	}
	for _, id := range w.trustIdentities() {
		if fsutil.EqualPath(id.Workspace.Path, root) {
			return true
		}
	}
	return false
}

// trustHolders are the workbenches of all windows relying on the trust in
// root.
func (w *Workbench) trustHolders(root string) []*Workbench {
	if w.host != nil {
		return w.host.trustHolders(root)
	}
	if w.holdsTrust(root) {
		return []*Workbench{w}
	}
	return nil
}

// revokeTrustedFolder revokes the trust in root, asking first if that stops
// what runs in a window.
func (w *Workbench) revokeTrustedFolder(root string) {
	revoke := func() {
		for _, holder := range w.trustHolders(root) {
			holder.revokeTrustIn([]string{root})
		}
		dir := w.stateDir()
		go func() {
			err := session.RevokeWorkspaceTrust(dir, root)
			w.update(func() {
				w.forgetTrustedFolders()
				if err != nil {
					w.reportTrustError(err)
				}
			})
		}()
	}
	if len(w.trustHolders(root)) == 0 {
		revoke()
		return
	}
	w.ask = &askRequest{
		title: locales.WorkspaceTrustRevoke(),
		body: locales.WorkspaceTrustFolder(formatDisplayPath(root, w.opts.HomeDir)) + "\n\n" +
			locales.WorkspaceTrustRevokeHint(),
		confirm: locales.WorkspaceTrustRevoke(), open: true, do: revoke,
	}
}

// trustedFoldersSection lists the trusted folders, each with a button
// revoking the trust in it.
func (w *Workbench) trustedFoldersSection(c *ui.Context, p *theme.Palette) {
	w.ensureTrustedFoldersLoaded()
	l := &w.trustedFolders
	ui.Column(c).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Text(c, locales.SettingsTrustedFolders()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text)
		ui.Text(c, locales.SettingsTrustedFoldersHint()).FontSize(theme.FontSmall).TextColor(p.Text2)
		switch {
		case l.err != nil:
			ui.Text(c, locales.WorkspaceTrustFailed(l.err.Error())).FontSize(theme.FontSmall).TextColor(p.Deleted)
		case len(l.roots) > 0:
			ui.Column(c).AlignItems(ui.Stretch).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
				Radius(theme.RadiusM).Clip().Children(func() {
				for i, root := range l.roots {
					if i > 0 {
						ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
					}
					w.trustedFolderRow(c.Key("trusted-"+root), p, root)
				}
			})
		case l.loaded:
			ui.Text(c, locales.SettingsTrustedFoldersEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
		}
	})
}

func (w *Workbench) trustedFolderRow(c *ui.Context, p *theme.Palette, root string) {
	icon, name := icons.FolderOpen, filepath.Base(root)
	if target, ok := remoteuri.Parse(root); ok {
		icon, name = icons.Server, path.Base(target.Path)
	}
	ui.Row(c).Gap(theme.Space10).AlignItems(ui.Center).
		Padding(theme.Space8, theme.Space8, theme.Space8, theme.Space12).Children(func() {
		ui.Icon(c, icon).FontSize(theme.IconSize).TextColor(p.Text2).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
			ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).TextColor(p.Text).SingleLine().MinWidth(0)
			ui.Text(c, formatDisplayPath(root, w.opts.HomeDir)).Font(theme.CodeFont).FontSize(theme.FontSmall).
				TextColor(p.Text3).SingleLine().MinWidth(0).Tooltip(root)
		})
		IconButton{Icon: icons.Close, Label: locales.WorkspaceTrustRevoke()}.Build(c.Key("revoke")).
			OnClick(func() { w.revokeTrustedFolder(root) })
	})
}
