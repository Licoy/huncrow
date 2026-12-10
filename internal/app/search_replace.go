package app

import (
	"context"
	"errors"
	"slices"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/locales"
)

func sameSearchQuery(a, b search.Query) bool {
	sameTrust := a.GitTrust == nil && b.GitTrust == nil ||
		a.GitTrust != nil && b.GitTrust != nil && *a.GitTrust == *b.GitTrust
	return a.Workspace == b.Workspace && a.PathStyle == b.PathStyle && (a.Remote != nil) == (b.Remote != nil) && a.Pattern == b.Pattern &&
		a.Regex == b.Regex && a.CaseSensitive == b.CaseSensitive && a.WholeWord == b.WholeWord &&
		a.UseIgnoreFiles == b.UseIgnoreFiles && a.WorkspaceOnly == b.WorkspaceOnly &&
		a.Git == b.Git && a.Svn == b.Svn && sameTrust && slices.Equal(a.Env, b.Env) &&
		slices.Equal(a.Include, b.Include) && slices.Equal(a.Exclude, b.Exclude) &&
		a.MaxResults == b.MaxResults && a.MaxFileSize == b.MaxFileSize
}

func (w *Workbench) canReplaceSearchResults() bool {
	s := &w.search
	return w.ws != nil && w.wsCtx != nil && w.wsCtx.Err() == nil &&
		s.completed && !s.running && !s.replacing && len(s.files) != 0 &&
		sameSearchQuery(s.resultQuery, w.searchQuery())
}

func (w *Workbench) stopReplacement() {
	s := &w.search
	s.replaceGen++
	if s.replaceCancel != nil {
		s.replaceCancel()
		s.replaceCancel = nil
	}
	s.replacing = false
}

// replaceResults acts on the completed result set and its original query.
// Open buffers are editable while a disk job runs, with disk changes checked
// on completion using the editor's normal conflict handling.
func (w *Workbench) replaceResults(f *searchFile) {
	s := &w.search
	if !w.canReplaceSearchResults() || f != nil && !slices.Contains(s.files, f) {
		return
	}
	files := s.files
	if f != nil {
		files = []*searchFile{f}
	}
	q, repl := s.resultQuery, s.replace
	var targets []search.ReplaceTarget
	var local search.ReplaceSummary
	for _, file := range files {
		if !w.replaceInOpenFile(q, repl, file.res, &local) {
			targets = append(targets, search.ReplaceTarget{Path: file.res.Path, Stamp: file.res.Stamp})
		}
	}
	s.replacing = true
	ctx, cancel := context.WithCancel(w.wsCtx)
	s.replaceCancel = cancel
	s.replaceGen++
	gen := s.replaceGen
	root := w.ws.Root()
	go func() {
		defer cancel()
		sum, err := search.Replace(ctx, root, q, repl, targets)
		w.update(func() {
			if gen != w.search.replaceGen {
				return
			}
			w.stopReplacement()
			sum.Files += local.Files
			sum.Replacements += local.Replacements
			sum.Skipped = append(sum.Skipped, local.Skipped...)
			w.reportReplacement(sum, err)
			for _, target := range targets {
				if tab := w.scopedTab(target.Path, -1, workspaceDocument); tab != nil {
					w.check(tab)
				}
			}
			w.runSearch()
		})
	}()
}

// replaceInOpenFile handles results found in an editor snapshot. A newly dirty,
// closed, or changed buffer invalidates that file's results.
func (w *Workbench) replaceInOpenFile(q search.Query, repl string, file search.FileResult, sum *search.ReplaceSummary) bool {
	tab := w.scopedTab(file.Path, -1, workspaceDocument)
	before, overlay := q.Overlay[file.Path]
	if !overlay && (tab == nil || !tab.dirty() && w.savingTab(tab) == nil) {
		return false
	}
	skip := func(err error) {
		sum.Skipped = append(sum.Skipped, search.Skipped{Path: file.Path, Reason: err})
	}
	if !overlay || tab == nil || tab.st == nil || tab.st.Buffer.String() != before || w.savingTab(tab) != nil ||
		file.Stamp.WorkspaceTarget != "" && tab.stamp.WorkspaceTarget != file.Stamp.WorkspaceTarget {
		skip(document.ErrConflict)
		return true
	}
	if tab.st.ReadOnly {
		skip(document.ErrReadOnly)
		return true
	}
	if tab.lossy {
		skip(document.ErrLossy)
		return true
	}
	out, n, err := search.ReplaceText(q, repl, before)
	if err != nil {
		skip(err)
	} else if n != 0 {
		tab.st.Buffer.Edit(textEdit(before, out))
		tab.preview = false
		sum.Files++
		sum.Replacements += n
	}
	return true
}

func replacementCounts(sum search.ReplaceSummary) (changed, failed int) {
	for _, skipped := range sum.Skipped {
		if errors.Is(skipped.Reason, document.ErrConflict) {
			changed++
		} else {
			failed++
		}
	}
	return changed, failed
}

func (w *Workbench) reportReplacement(sum search.ReplaceSummary, err error) {
	changed, failed := replacementCounts(sum)
	msg := locales.ReplaceDone(sum.Replacements, sum.Files)
	if changed != 0 || failed != 0 {
		msg = locales.ReplaceDonePartial(sum.Replacements, sum.Files, changed, failed)
	}
	for _, skipped := range sum.Skipped {
		w.logf(outputApp, true, locales.ReplaceFileFailed(w.relPath(skipped.Path), skipped.Reason.Error()))
	}
	if err != nil {
		msg = locales.ReplaceStopped(msg, err.Error())
		w.logf(outputApp, true, msg)
	}
	w.toast(msg)
}
