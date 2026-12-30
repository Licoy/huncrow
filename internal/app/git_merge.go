package app

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type mergeRef struct{ name, ref string }

type mergeFormState struct {
	refs   []mergeRef
	text   string
	chosen mergeRef
	o      gitx.MergeOptions
}

func (w *Workbench) openMergeForm() {
	rs := w.defaultGitRepo()
	multi := w.git.isMultiRepoOpen()
	if rs == nil || rs.repo == nil {
		return
	}
	if !multi && (rs.writeBlocked() || rs.integrationBlocked()) {
		return
	}
	s := &mergeFormState{}
	d := &formDialog{
		id:             "merge-dialog",
		title:          locales.GitMergeTitle(),
		primary:        locales.GitUpdateMerge(),
		disabled:       true,
		repoSelectable: true,
		repoCheck:      func(cur *repoState) bool { return !cur.integrationBlocked() },
	}
	loadRefs := func() {
		gitFormRead(w, d, readMergeRefs, func(refs []mergeRef, err error) {
			if err != nil {
				d.err = gitMessage(err)
				return
			}
			s.refs = refs
			d.disabled = false
		})
	}
	d.onRepoSwitch = func(_ *repoState) {
		s.refs = nil
		s.text = ""
		s.chosen = mergeRef{}
		d.err = ""
		d.disabled = true
		loadRefs()
	}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		w.gitFormRepoField(c, p, d)
		if d.repo != nil && d.repo.integrationBlocked() {
			ui.Text(c, locales.GitOperationInProgress()).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
		s.buildRefs(c.Key("merge-ref"), p, d)
		d.check(c.Key("merge-no-ff"), p, locales.GitMergeNoFF(), &s.o.NoFF, s.o.FFOnly || s.o.Squash)
		d.check(c.Key("merge-ff-only"), p, locales.GitMergeFFOnly(), &s.o.FFOnly, s.o.NoFF || s.o.Squash || s.o.NoCommit)
		d.check(c.Key("merge-squash"), p, locales.GitMergeSquash(), &s.o.Squash, s.o.NoFF || s.o.FFOnly)
		d.check(c.Key("merge-no-commit"), p, locales.GitMergeNoCommit(), &s.o.NoCommit, s.o.FFOnly || s.o.Squash)
		d.field(c, p, "merge-message", locales.GitMergeMessage(), &s.o.Message, false)
	}
	d.rules = []formRule{{&s.text, func() string {
		if s.chosen.ref == "" || s.text != s.chosen.name {
			return locales.GitFieldRequired()
		}
		return ""
	}}}
	d.submit = func() {
		target := d.repo
		w.form = nil
		w.mergeGitRefFor(target, s.chosen.ref, s.o)
	}
	w.showGitFormFor(rs, d)
	loadRefs()
}

func readMergeRefs(repo *gitx.Repo, ctx context.Context) ([]mergeRef, error) {
	branches, err := repo.Branches(ctx)
	if err != nil {
		return nil, err
	}
	tags, err := repo.Tags(ctx)
	if err != nil {
		return nil, err
	}
	var refs []mergeRef
	for _, b := range branches {
		if !b.Current {
			ref := (branchItem{branch: b}).ref()
			name := b.Name
			if b.Remote {
				name = ref
			}
			refs = append(refs, mergeRef{name: name, ref: ref})
		}
	}
	for _, tag := range tags {
		if tag.Commit != "" {
			ref := (branchItem{tag: tag}).ref()
			// The full name differentiates a tag from a same-named branch.
			refs = append(refs, mergeRef{name: ref, ref: ref})
		}
	}
	return refs, nil
}

func (s *mergeFormState) buildRefs(c *ui.Context, p *theme.Palette, d *formDialog) {
	label := locales.GitMergeRef()
	ui.Text(c.Key("merge-ref-label"), label).FontSize(theme.FontSmall).TextColor(p.Text2)
	cb := ui.ComboboxBase(c, &s.text)
	withEditMenu(c, cb.Input, nil).Height(theme.ButtonHeight).MinWidth(0).Padding(0, theme.Space8).Radius(theme.RadiusM).
		Background(p.Base).Border(theme.Hairline, p.Line).FontSize(theme.FontUI).TextColor(p.Text).Label(label).AutoFocus()
	cb.Input.Disabled(d.running)
	if cb.Input.Changed() {
		d.edit(&s.text)
	}
	cb.Popup(func(panel ui.Element) {
		theme.ShadowPopover.On(panel, p).Padding(theme.Space4).
			AlignItems(ui.Stretch).Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line)
		ui.Scroll(c).MaxHeight(theme.DialogListMax).AlignItems(ui.Stretch).Children(func() {
			for _, ref := range s.refs {
				if cb.Filtering() {
					if _, _, matches := fuzzy(strings.TrimSpace(s.text), ref.name); !matches {
						continue
					}
				}
				item := cb.Item(ref.ref).Height(theme.MenuRowHeight).Padding(0, theme.Space8).
					Cursor(ui.CursorPointer).Radius(theme.RadiusS)
				color := p.Text
				if item.Highlighted() {
					item.Background(p.Hover)
				}
				if ref.ref == s.chosen.ref {
					item.Background(p.Select)
					color = p.AccentText
				}
				item.Children(func() {
					ui.Text(c, ref.name).FontSize(theme.FontUI).TextColor(color).SingleLine()
				})
			}
		})
	})
	if selected, ok := cb.Chosen(); ok {
		for _, ref := range s.refs {
			if ref.ref == selected {
				s.chosen, s.text = ref, ref.name
				break
			}
		}
	}
}
