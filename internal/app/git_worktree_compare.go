package app

import (
	"context"
	"errors"
	"io/fs"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) withGitTextTab(file string, ready func(*docTab)) {
	t := w.tabFor(file)
	if t == nil {
		if w.ws == nil || !w.ws.Contains(file) {
			w.toast(locales.GitFileOutsideRepo())
			return
		}
		t = w.openFile(file, false)
	}
	if t == nil {
		w.toast(locales.GitFileUnavailable())
		return
	}
	switch {
	case t.kind == kindText && t.st != nil:
		ready(t)
	case t.kind == kindLoading:
		t.afterGitTextLoad = ready
	case t.err != nil:
		w.toast(locales.FileReadError(t.name(), t.err.Error()))
	default:
		w.toast(locales.DiffNotText())
	}
}

type gitCompareSource struct {
	revision, path, label string
	findRename            bool
}

func (w *Workbench) compareGitFile(target gitFileTarget, revision, label string) {
	switch {
	case target.reason != "":
		w.toast(target.reason)
	case target.directory:
		w.toast(locales.GitCompareFileOnly())
	default:
		w.openWorktreeComparisonFor(target.repo, target.file, gitCompareSource{revision: revision, path: target.rel, label: label, findRename: revision != ""})
	}
}

func (w *Workbench) openWorktreeComparison(file string, source gitCompareSource) {
	w.openWorktreeComparisonFor(w.git.repoState, file, source)
}

func (w *Workbench) openWorktreeComparisonFor(rs *repoState, file string, source gitCompareSource) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil {
		return
	}
	gen := rs.gen
	w.withGitTextTab(file, func(t *docTab) {
		if !w.git.repoValid(rs, gen) || rs.repo == nil {
			return
		}
		t.preview = false
		d := &diffDoc{mode: diffRevisionWorking, file: file, parentHash: source.revision,
			relPath: source.path, revisionLabel: source.label, repo: rs, repoGen: gen, findRename: source.findRename, goLine: t.st.CursorPos().Line}
		path := diffPath(diffRevisionWorking, source.revision+"\x00"+source.path+"\x00"+file)
		w.openDiffDoc(path, d)
	})
}

func worktreeComparisonBlob(ctx context.Context, repo *gitx.Repo, source gitCompareSource) ([]byte, error) {
	data, missing := repo.Show(ctx, source.revision, source.path)
	if !source.findRename || !errors.Is(missing, fs.ErrNotExist) {
		return data, missing
	}
	changes, err := repo.DiffFiles(ctx, source.revision, "")
	if err != nil {
		return nil, err
	}
	for _, change := range changes {
		if change.Path == source.path && change.OrigPath != "" {
			return repo.Show(ctx, source.revision, change.OrigPath)
		}
	}
	return nil, missing
}

func (w *Workbench) finishGitTextLoad(t *docTab) {
	if t.afterGitTextLoad == nil {
		return
	}
	ready := t.afterGitTextLoad
	t.afterGitTextLoad = nil
	if t.kind == kindText && t.st != nil {
		ready(t)
	} else if t.err != nil {
		w.toast(locales.FileReadError(t.name(), t.err.Error()))
	} else {
		w.toast(locales.DiffNotText())
	}
}

func missingDiffBlob(err error, mode diffMode) bool {
	return mode != diffCompareFile && errors.Is(err, fs.ErrNotExist)
}
