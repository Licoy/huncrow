package app

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
	"github.com/egoist/mygo/ui"
)

type gitLogPathPicker struct {
	current, input string
	paths          []string
	entries        []workspace.Entry
	list           ui.ListState
	seq            uint64
}

func (w *Workbench) openGitLogPathForm() {
	s := &w.git.log
	f := &gitLogPathPicker{paths: slices.Clone(s.state.Paths)}
	d := &formDialog{id: "git-log-path-dialog", title: locales.GitLogPath(), primary: locales.GitLogApply()}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) { w.gitLogPathBody(c, p, d, f) }
	d.submit = func() {
		if strings.TrimSpace(f.input) != "" && !f.addInput(d) {
			return
		}
		s.state.Paths = f.paths
		w.dismissForm(d)
		w.gitLogFilterChanged()
	}
	w.showGitForm(d)
	if w.ws != nil {
		w.listGitLogPaths(d, f, gitLogPathRoot(w.ws.Root(), w.gitLogRepos()))
	}
}

// gitLogPathRoot is the folder the path picker starts in: the workspace
// folder of the first repository the log shows, or root without one.
func gitLogPathRoot(root string, repos []*repoState) string {
	for _, rs := range repos {
		if rs != nil && rs.wsRoot != "" {
			return rs.wsRoot
		}
	}
	return root
}

func (f *gitLogPathPicker) addInput(d *formDialog) bool {
	value, ok := gitLogPath(f.input)
	if !ok {
		d.err = locales.GitLogInvalidPath()
		return false
	}
	if !slices.Contains(f.paths, value) {
		f.paths = append(slices.Clone(f.paths), value)
	}
	f.input, d.err = "", ""
	return true
}

func (w *Workbench) listGitLogPaths(d *formDialog, f *gitLogPathPicker, dir string) {
	ws := w.ws
	if ws == nil {
		return
	}
	f.seq++
	seq := f.seq
	go func() {
		entries, err := ws.List(dir)
		w.update(func() {
			if w.form != d || w.ws != ws || seq != f.seq {
				return
			}
			if err != nil {
				d.err = shortMessage(err)
				return
			}
			f.current, f.entries, d.err = dir, entries, ""
			f.list.ScrollTo(0, ui.Start)
		})
	}()
}

func (w *Workbench) gitLogPathBody(c *ui.Context, p *theme.Palette, d *formDialog, f *gitLogPathPicker) {
	ui.Row(c.Key("git-log-path-input-actions")).Gap(theme.Space6).Children(func() {
		d.input(c.Key("git-log-path-input"), p, locales.GitLogPath(), &f.input, true).
			Placeholder(locales.GitLogPathHint()).OnChange(func() { d.err = "" })
		IconButton{Icon: icons.Add, Label: locales.GitLogAddPath(), Disabled: strings.TrimSpace(f.input) == ""}.
			Build(c.Key("git-log-path-add")).OnClick(func() { f.addInput(d) })
	})
	for _, value := range f.paths {
		branchMenuButton(c.Key("git-log-path-selected-"+value), p, menuEntry{Label: value, Icon: icons.Close, Checked: true}).
			OnClick(func() { f.paths = deleteGitLogValue(f.paths, value) })
	}
	if w.ws == nil || f.current == "" {
		return
	}
	parent := filepath.Dir(f.current)
	if parent != f.current && !w.ws.IsRoot(f.current) {
		branchMenuButton(c.Key("git-log-path-parent"), p, menuEntry{Label: locales.GitLogParentDirectory(), Icon: icons.ChevronUp}).
			OnClick(func() { w.listGitLogPaths(d, f, parent) })
	}
	entries := f.entries
	listTheme(c, p).Grow(0).Shrink(0).Basis(theme.GitLogPathPickerHeight).Children(func() {
		ui.List(c.Key("git-log-path-tree"), &f.list, len(entries)).Grow(1).MinHeight(0).
			ItemKey(func(i int) any { return entries[i].Path }).Rows(func(row ui.ListRow) {
			w.gitLogPathRow(row.Context, p, d, f, entries[row.Index])
		})
	})
}

func (w *Workbench) gitLogPathRow(c *ui.Context, p *theme.Palette, d *formDialog, f *gitLogPathPicker, e workspace.Entry) {
	var rel string
	var ok bool
	if w.git.log.multi {
		if owner := w.git.repoFor(e.Path); owner != nil && w.gitLogIncludesRepo(owner) {
			rel, ok = owner.relPath(w.git.discovery.Repos, e.Path)
		} else {
			for _, rs := range w.gitLogRepos() {
				if r, matched := rs.relPath(w.git.discovery.Repos, e.Path); matched {
					rel, ok = r, true
					break
				}
			}
		}
	} else if rs := w.gitLogRepo(); rs != nil {
		rel, ok = rs.relPath(w.git.discovery.Repos, e.Path)
	} else {
		rel, ok = w.git.relPath(e.Path)
	}
	if !ok {
		return
	}
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		if e.IsDir {
			rel += "/"
		}
		branchMenuButton(c.Key(e.Path), p, menuEntry{Label: e.Name, Icon: fileicons.Lookup(e.Name, e.IsDir, false), Checked: slices.Contains(f.paths, rel)}).
			Grow(1).OnClick(func() {
			if e.IsDir {
				w.listGitLogPaths(d, f, e.Path)
			} else {
				f.paths = toggleGitLogValue(f.paths, rel)
			}
		})
		if e.IsDir {
			IconButton{Icon: icons.Add, Label: locales.GitLogAddPath(), On: slices.Contains(f.paths, rel)}.
				Build(c.Key("add-" + e.Path)).OnClick(func() { f.paths = toggleGitLogValue(f.paths, rel) })
		}
	})
}
