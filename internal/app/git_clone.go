package app

import (
	"context"
	"errors"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type gitCloneForm struct {
	source, parent, name, branch, depth string
	suggested, lastSource, authLine     string
	picking                             bool
	recurseSubmodules                   bool
}

func cloneDirName(source string) string {
	source = strings.TrimSpace(source)
	if strings.Contains(source, "://") {
		u, err := url.Parse(source)
		if err != nil {
			return ""
		}
		source = u.Path
	}
	if source == "" {
		return ""
	}
	source = strings.ReplaceAll(source, "\\", "/")
	base := path.Base(strings.TrimRight(source, "/"))
	if _, after, ok := strings.Cut(base, ":"); ok {
		base = after
	}
	if base == "." || base == "/" || base == ".." {
		return ""
	}
	return strings.TrimSuffix(base, ".git")
}

func validateGitDirectory(value string) string {
	if err := formRequired(value); err != "" {
		return err
	}
	if !filepath.IsAbs(strings.TrimSpace(value)) {
		return locales.GitDirectoryPathInvalid()
	}
	return ""
}

func (s *gitCloneForm) validateName() string {
	name := strings.TrimSpace(s.name)
	if err := formRequired(name); err != "" {
		return err
	}
	if strings.ContainsAny(name, "/\\\x00") || strings.Contains(name, ":") || name == "." || name == ".." {
		return locales.GitDirectoryNameInvalid()
	}
	return ""
}

func (s *gitCloneForm) validateDepth() string {
	if depth := strings.TrimSpace(s.depth); depth != "" {
		if n, err := strconv.Atoi(depth); err != nil || n <= 0 {
			return locales.GitCloneDepthInvalid()
		}
	}
	return ""
}

func (w *Workbench) openCloneForm() {
	s := &gitCloneForm{recurseSubmodules: !w.cloneSkipSubmodules}
	if w.ws != nil {
		s.parent = filepath.Dir(w.ws.Root())
	}
	d := &formDialog{id: "clone-dialog", title: locales.GitCloneTitle(), primary: locales.GitCloneSubmit()}
	d.rules = []formRule{
		requiredField(&s.source),
		{&s.parent, func() string { return validateGitDirectory(s.parent) }},
		{&s.name, s.validateName},
		{&s.depth, s.validateDepth},
	}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		d.field(c, p, "clone-url", locales.GitCloneURL(), &s.source, true, locales.GitCloneURLExample())
		if s.lastSource != s.source {
			next := cloneDirName(s.source)
			if s.name == "" || s.name == s.suggested {
				s.name = next
			}
			s.lastSource, s.suggested = s.source, next
		}
		w.gitDirectoryField(c.Key("clone-parent"), p, d, locales.GitCloneParent(), &s.parent, &s.picking, false)
		d.field(c, p, "clone-directory", locales.GitCloneDirectory(), &s.name, false)
		d.field(c, p, "clone-branch", locales.GitCloneBranch(), &s.branch, false)
		d.field(c, p, "clone-depth", locales.GitCloneDepth(), &s.depth, false, locales.GitCloneDepthExample())
		ui.Row(c.Key("clone-submodules-row")).Height(theme.ButtonHeight).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			color := p.Text
			if d.running {
				color = p.Text3
			}
			label := locales.GitCloneRecurseSubmodules()
			ui.Text(c, label).FontSize(theme.FontUI).TextColor(color).Grow(1).MinWidth(0)
			sw := setButtonDisabled(ui.Switch(c.Key("clone-submodules"), &s.recurseSubmodules).Label(label), d.running)
			sw.OnShortcut(0, ui.KeyEnter, d.trySubmit)
			sw.OnChange(func() { w.cloneSkipSubmodules = !s.recurseSubmodules })
		})
		if s.authLine != "" && !d.running {
			ui.Text(c, s.authLine).FontSize(theme.FontSmall).TextColor(p.Text2).Selectable()
			IconButton{Icon: icons.Copy, Label: locales.ActionCopyCommand()}.Build(c.Key("clone-copy-command")).
				OnClick(func() { w.services.WriteClipboard(s.authLine) })
		}
	}
	d.submit = func() { w.runClone(d, s) }
	w.showForm(d)
}

func (w *Workbench) gitDirectoryField(c *ui.Context, p *theme.Palette, d *formDialog, label string, value *string, picking *bool, focus bool) {
	ui.Row(c).Gap(theme.Space6).AlignItems(ui.End).Children(func() {
		ui.Column(c.Key("path")).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			d.field(c, p, "folder-path", label, value, focus)
		})
		IconButton{Icon: icons.FolderOpen, Label: locales.GitChooseDirectory(), Framed: true,
			Disabled: d.running || *picking || w.win == nil}.Build(c.Key("choose-directory")).OnClick(func() {
			w.chooseGitDirectory(d, value, picking)
		})
	})
}

func (w *Workbench) chooseGitDirectory(d *formDialog, value *string, picking *bool) {
	win := w.win
	*picking = true
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: locales.GitChooseDirectoryTitle(), ButtonLabel: locales.ActionOpen(),
			Directory: true, CreateDirectories: true,
		})
		w.update(func() {
			*picking = false
			if w.form != d {
				return
			}
			if err != nil {
				d.err = shortMessage(err)
			} else if len(paths) != 0 {
				*value = paths[0]
				d.edit(value)
			}
		})
	}()
}

func (w *Workbench) runClone(d *formDialog, s *gitCloneForm) {
	source := strings.TrimSpace(s.source)
	dir := filepath.Join(strings.TrimSpace(s.parent), strings.TrimSpace(s.name))
	o := gitx.CloneOptions{
		Branch:            strings.TrimSpace(s.branch),
		RecurseSubmodules: s.recurseSubmodules,
	}
	o.Depth, _ = strconv.Atoi(strings.TrimSpace(s.depth))
	w.cloneSkipSubmodules = !s.recurseSubmodules
	d.err, s.authLine, d.progress, d.running = "", "", locales.GitCloneRunning(), true
	d.generation++
	gen := d.generation
	ctx, cancel := context.WithCancel(w.ctx)
	d.cancelRunning = cancel
	path, env, shell := w.set.GitPath, w.processEnv(), w.goos
	resolveLoginEnv := w.loginEnvFunc()
	proxy := w.opts.Proxy
	go func() {
		defer cancel()
		var last time.Time
		loginEnv, resolveErr := resolveLoginEnv(ctx)
		if resolveErr == nil && len(loginEnv) != 0 {
			env = loginEnv
		}
		bin, err := gitx.DetectContext(ctx, env, path)
		if err == nil {
			bin = bin.WithProxy(proxy)
			err = bin.Clone(ctx, source, dir, o, func(progress string) {
				if time.Since(last) >= progressInterval {
					last = time.Now()
					w.update(func() {
						if w.form == d && d.generation == gen {
							d.progress = progress
						}
					})
				}
			})
		}
		w.update(func() { w.finishClone(d, s, gen, source, dir, o, shell, err) })
	}()
}

func (w *Workbench) finishClone(d *formDialog, s *gitCloneForm, gen uint64, source, dir string, o gitx.CloneOptions, shell string, err error) {
	if w.form != d || d.generation != gen {
		return
	}
	d.running, d.progress, d.cancelRunning = false, "", nil
	switch {
	case err == nil:
		w.openClonedProject(dir)
	case errors.Is(err, context.Canceled):
		d.err = locales.GitCloneCanceled()
	default:
		d.err = gitMessage(err)
		if errors.Is(err, gitx.ErrAuthRequired) {
			s.authLine = cloneTerminalLine(source, dir, o, shell)
		}
	}
}

func cloneTerminalLine(source, dir string, o gitx.CloneOptions, shell string) string {
	args := []string{"git", "clone"}
	if o.Branch != "" {
		args = append(args, "--branch="+o.Branch)
	}
	if o.Depth > 0 {
		args = append(args, "--no-local", "--depth="+strconv.Itoa(o.Depth))
	}
	if o.RecurseSubmodules {
		args = append(args, "--recurse-submodules")
		if o.Depth > 0 {
			args = append(args, "--shallow-submodules")
		}
	}
	return shellLine(append(args, "--", source, dir), shell)
}

func (w *Workbench) openClonedProject(dir string) {
	d := &formDialog{id: "clone-success-dialog", title: locales.GitCloneFinished(), primary: locales.GitCloneCurrent()}
	d.focusPrimary = w.host == nil
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		ui.Text(c, dir).FontSize(theme.FontUI).TextColor(p.Text2).Selectable()
		if w.host != nil {
			textButton(c.Key("clone-open-new"), p, locales.GitCloneNewWindow(), buttonNormal).OnClick(func() {
				w.form = nil
				w.host.openFolderInNewWindow(dir)
			})
		}
	}
	d.submit = func() {
		w.form = nil
		w.openFolder(dir)
	}
	w.showForm(d)
}
