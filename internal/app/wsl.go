package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/wsl"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionWSLOpenFolder  = "wsl.openFolder"
	actionWSLNewTerminal = "wsl.newTerminal"

	wslQueryTimeout = 5 * time.Second
)

type wslPickerMode int

const (
	wslPickOpenFolder wslPickerMode = iota
	wslPickNewTerminal
)

// wslState tracks asynchronous WSL distribution queries for the omnibar picker.
type wslState struct {
	mode    wslPickerMode
	loading bool
	distros []wsl.Distro
	err     error
	gen     uint64
}

func (w *Workbench) isWindows() bool {
	return w.goos == "windows"
}

func (w *Workbench) currentWSLTarget() (wsl.Target, bool) {
	if w.ws == nil {
		return wsl.Target{}, false
	}
	return wsl.ParsePath(w.ws.Root())
}

// openWSLPicker opens the omnibar to pick an installed WSL distribution and
// queries wsl.exe --list --verbose in the background.
func (w *Workbench) openWSLPicker(mode wslPickerMode) {
	w.wsl.mode = mode
	w.wsl.loading = true
	w.wsl.err = nil
	w.wsl.gen++
	gen := w.wsl.gen
	env := w.processEnv()
	w.openPicker(pickWSL)

	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, wslQueryTimeout)
		defer cancel()
		distros, err := wsl.ListDistros(ctx, env)
		w.updateLive(func() {
			if gen != w.wsl.gen {
				return
			}
			w.wsl.loading = false
			w.wsl.distros = distros
			w.wsl.err = err
			if w.omni.open && w.omni.picker == pickWSL {
				w.omni.stale = true
			}
		})
	}()
}

// wslPickerItems renders omnibar rows for installed WSL distributions.
func (w *Workbench) wslPickerItems(query string) []omniItem {
	if w.wsl.loading {
		return []omniItem{{title: locales.WslLoadingDistros(), icon: icons.Terminal, loading: true, disabled: true}}
	}
	if errors.Is(w.wsl.err, wsl.ErrNotInstalled) {
		return []omniItem{{title: locales.WslNotInstalled(), icon: icons.Info, disabled: true}}
	}
	if w.wsl.err != nil {
		return []omniItem{{title: locales.WslListFailed(w.wsl.err.Error()), icon: icons.Warning, disabled: true}}
	}
	if len(w.wsl.distros) == 0 {
		return []omniItem{{title: locales.WslNoDistros(), icon: icons.Info, disabled: true}}
	}

	query = strings.TrimSpace(query)
	type scored struct {
		it    omniItem
		score int
	}
	curDistro := ""
	if target, ok := w.currentWSLTarget(); ok {
		curDistro = target.Distro
	}
	found := make([]scored, 0, len(w.wsl.distros))
	for i, d := range w.wsl.distros {
		hl, score, ok := fuzzy(query, d.Name)
		if !ok {
			continue
		}
		if query == "" {
			score = -i
			if d.Default {
				score += len(w.wsl.distros)
			}
		}
		detail := locales.WslDistroDetail(d.Version, d.State)
		if d.Default {
			detail = locales.WslDistroDefaultDetail(d.Version, d.State)
		}
		name := d.Name
		found = append(found, scored{
			it: omniItem{
				title:  name,
				hl:     hl,
				detail: detail,
				icon:   icons.Terminal,
				on:     curDistro != "" && strings.EqualFold(curDistro, name),
				run:    func(bool) { w.chooseWSLDistro(name) },
			},
			score: score,
		})
	}
	if len(found) == 0 {
		return []omniItem{{title: locales.WslNoMatch(), icon: icons.Info, disabled: true}}
	}
	slices.SortStableFunc(found, func(a, b scored) int { return b.score - a.score })
	items := make([]omniItem, len(found))
	for i, f := range found {
		items[i] = f.it
	}
	return items
}

func (w *Workbench) chooseWSLDistro(distro string) {
	switch w.wsl.mode {
	case wslPickNewTerminal:
		w.newWSLTerminal(distro)
	default:
		w.chooseWSLFolder(distro)
	}
}

// chooseWSLFolder resolves distro's home directory in the background and opens
// the native folder picker starting at \\wsl.localhost\<distro>\<home>.
func (w *Workbench) chooseWSLFolder(distro string) {
	if w.opening || w.win == nil {
		return
	}
	w.opening = true
	win := w.win
	env := w.processEnv()
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, wslQueryTimeout)
		home, err := wsl.DefaultHome(ctx, env, distro)
		cancel()
		if err != nil {
			home = "/"
		}
		startPath := wsl.WindowsPath(distro, home)
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            win,
			Title:             locales.OpenFolderTitle(),
			DefaultPath:       startPath,
			ButtonLabel:       locales.ActionOpen(),
			Directory:         true,
			CreateDirectories: true,
		})
		w.updateLive(func() {
			w.opening = false
			if err != nil {
				w.toast(locales.WslOpenFailed(distro, err.Error()))
				return
			}
			if len(paths) == 0 {
				return
			}
			w.openFolder(paths[0])
		})
	}()
}

// newWSLTerminal starts a bottom-panel terminal inside the named WSL
// distribution.
func (w *Workbench) newWSLTerminal(distro string) *termSession {
	return w.newTerminalWithShell("", "wsl:"+distro)
}

// statusWSL renders a clickable WSL distribution badge in the status bar when
// the open workspace lives inside a WSL filesystem.
func (w *Workbench) statusWSL(c *ui.Context, p *theme.Palette) {
	target, ok := w.currentWSLTarget()
	if !ok {
		return
	}
	label := locales.WslStatusLabel(target.Distro)
	tip := locales.WslStatusTooltip(target.Distro)
	btn := statusButton(c.Key("status-wsl"), p, label, tip, func() {
		ui.Icon(c, icons.Terminal).FontSize(theme.IconSmall).TextColor(p.AccentText)
		ui.Text(c, label).TextColor(p.AccentText)
	})
	distro := target.Distro
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID:           "status-wsl",
		At:           ui.AnchorTopStart,
		Self:         ui.AnchorBottomStart,
		MarginBottom: theme.Space4,
	}, func() []menuEntry {
		return []menuEntry{
			{
				Icon:  icons.Terminal,
				Label: locales.WslNewTerminalInDistro(distro),
				Do:    func() { w.newWSLTerminal(distro) },
			},
			{
				Icon:  icons.FolderOpen,
				Label: actionName(actionWSLOpenFolder),
				Do:    func() { w.openWSLPicker(wslPickOpenFolder) },
			},
		}
	})
}

func projectBaseName(p string) string {
	if target, ok := remoteuri.Parse(p); ok {
		return target.BaseName()
	}
	if target, ok := wsl.ParsePath(p); ok {
		return target.BaseName()
	}
	return filepath.Base(p)
}

func formatDisplayPath(p, home string) string {
	if target, ok := remoteuri.Parse(p); ok {
		return locales.RemoteSSHPathBadge(target.Authority, target.Path)
	}
	if target, ok := wsl.ParsePath(p); ok {
		return locales.WslPathBadge(target.Distro, target.LinuxPath)
	}
	return tildePath(p, home)
}

func formatParentPath(p, home string) string {
	if target, ok := remoteuri.Parse(p); ok {
		return locales.RemoteSSHPathBadge(target.Authority, target.Parent())
	}
	if target, ok := wsl.ParsePath(p); ok {
		return locales.WslPathBadge(target.Distro, target.Parent())
	}
	return tildePath(filepath.Dir(p), home)
}
