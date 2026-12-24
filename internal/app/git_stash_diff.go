package app

import (
	"context"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) stashDiffView(c *ui.Context, p *theme.Palette, st *editor.DiffState, overview *minimapTrack) {
	st.RenderSeparator = func(c *ui.Context, sep ui.Element, s *editor.DiffSeparator) {
		if s.Lines > 0 {
			sep.Row().AlignItems(ui.Stretch).Background(p.InsetChrome())
		}
		editor.DefaultSeparator(c, sep, s)
	}
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c.Key("stash-diff-labels")).Shrink(0).Children(func() {
			for _, text := range []string{locales.GitStashBefore(), locales.GitStashAfter()} {
				ui.Text(c, text).Basis(0).Grow(1).MinWidth(0).Padding(theme.Space4, theme.Space12).
					FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine()
			}
		})
		ui.Row(c.Key("stash-diff-body")).FillWidth().Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			editor.DiffView(c.Key("stash-diff-view"), st).Grow(1).MinHeight(0).MinWidth(0)
			if overview != nil {
				w.diffOverviewStrip(c, p, st, overview, "stash-diff-overview")
			}
		})
	})
}

func (w *Workbench) askDropStash(item gitx.Stash) {
	rs := w.git.repoState
	gen := rs.gen
	w.ask = &askRequest{title: locales.GitStashDropAsk(stashTitle(item)), confirm: locales.ActionDelete(),
		danger: true, open: true, do: func() {
			if !w.git.repoIsCurrent(rs, gen) {
				return
			}
			w.startGitMutationFor(rs, "stash drop", false, func(ctx context.Context, repo *gitx.Repo) error {
				index, err := stashIndex(ctx, repo, item.Hash)
				if err != nil {
					return err
				}
				return repo.StashDrop(ctx, index)
			}, func(err error) {
				if w.git.isActiveRepoState(rs) {
					w.gitIntegrationDone(err, "stash drop", locales.GitStashDropped())
				}
			})
		}}
}

func (w *Workbench) askClearStash() {
	rs := w.git.repoState
	gen := rs.gen
	w.ask = &askRequest{title: locales.GitStashClearAsk(), confirm: locales.GitStashClearSubmit(), danger: true, open: true, do: func() {
		if w.git.repoIsCurrent(rs, gen) {
			w.startGitMutationFor(rs, "stash clear", false, func(ctx context.Context, repo *gitx.Repo) error { return repo.StashClear(ctx) }, func(err error) {
				if w.git.isActiveRepoState(rs) {
					w.gitIntegrationDone(err, "stash clear", locales.GitStashCleared())
				}
			})
		}
	}}
}

func (w *Workbench) openStashDiff(hash string, f gitx.CommitFile) {
	file := w.git.absPath(f.Path)
	d := &diffDoc{mode: diffStash, file: file, commitHash: hash, relPath: f.Path, origPath: f.OrigPath, fileStatus: f.Status}
	w.openDiffDoc(diffPath(diffStash, hash+"\x00"+f.Path), d)
}

func readStashDiff(ctx context.Context, repo *gitx.Repo, hash, path, original, file string, fallback document.Encoding) diffSides {
	index, err := stashIndex(ctx, repo, hash)
	if err != nil {
		return diffSides{err: err}
	}
	before, after, err := repo.StashShow(ctx, index, path)
	if err != nil {
		return diffSides{err: err}
	}
	if original != "" && original != path {
		before, _, err = repo.StashShow(ctx, index, original)
		if err != nil {
			return diffSides{err: err}
		}
	}
	var s diffSides
	validOld, validNext := true, true
	if before != nil {
		s.old, s.oldFormat, validOld = blobSide(file, before, fallback)
	}
	if after != nil {
		s.new, s.newFormat, validNext = blobSide(file, after, fallback)
	}
	s.notText = !validOld || !validNext
	return s
}
