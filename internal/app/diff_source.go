package app

import (
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
)

// diffNewLine maps line (0-based) of the old side to the new side by hunks.
func diffNewLine(hunks []editor.DiffHunk, line int) int {
	offset := 0
	for _, h := range hunks {
		if line < h.OldStart {
			continue
		}
		if line < h.OldEnd {
			return max(0, h.NewStart)
		}
		offset += (h.NewEnd - h.NewStart) - (h.OldEnd - h.OldStart)
	}
	return max(0, line+offset)
}

// memRelPath resolves path lexically relative to rs without consulting the
// filesystem (no EvalSymlinks or Stat), matching repoState.relPath/matchPath
// semantics for open repositories held in memory.
func (rs *repoState) memRelPath(discovered []gitx.DiscoveredRepo, ignored []string, path string) (string, int, bool) {
	if rs == nil || rs.repo == nil || path == "" {
		return "", 0, false
	}
	if rs.inChildRepo(discovered, path, false) {
		return "", 0, false
	}
	style := rs.pathStyle()
	rel, ok := "", false
	wsBase, repoBase := rs.pathAnchor()
	if r, matched := relWithinWithStyle(style, wsBase, path); matched {
		switch {
		case repoBase == ".":
			rel = r
		case r == ".":
			rel = repoBase
		default:
			rel = repoBase + "/" + r
		}
		ok = true
	} else {
		realRoot := rs.real
		if realRoot == "" {
			realRoot = rs.repo.Root()
		}
		if r, matched := relWithinWithStyle(style, realRoot, path); matched && r != "." && !rs.relInChildRepo(discovered, r, false) {
			rel, ok = r, true
		}
	}
	if !ok {
		return "", 0, false
	}
	if rs.inUninitializedChildRepo(discovered, path, rel) || rs.inIgnoredChildRepo(ignored, path) {
		return "", 0, false
	}
	root := rs.real
	if root == "" {
		root = rs.repo.Root()
	}
	if root == "" {
		root = wsBase
	}
	return rel, len(style.Clean(root)), true
}

func (g *gitState) memRepoAndRelFor(path string) (*repoState, string, bool) {
	if g == nil || path == "" {
		return nil, "", false
	}
	var best *repoState
	var bestRel string
	bestLen := -1
	for _, rs := range g.openRepoStates() {
		rel, baseLen, ok := rs.memRelPath(g.discovery.Repos, g.ignoredRepos, path)
		if !ok {
			continue
		}
		if best == nil || baseLen > bestLen ||
			(baseLen == bestLen && (rs == g.repoState || (best != g.repoState && rs.key() < best.key()))) {
			best, bestRel, bestLen = rs, rel, baseLen
		}
	}
	if best == nil {
		return nil, "", false
	}
	return best, bestRel, true
}

// diffSourceTarget resolves the open editor tab (when linked) and workspace
// path of t's source file, reporting false when no editable source file can be
// determined or the file is known from in-memory state to be deleted.
func (w *Workbench) diffSourceTarget(t *docTab) (linked *docTab, path string, ok bool) {
	if t == nil || t.diff == nil || t.diff.st == nil || t.diff.mode == diffCompare {
		return nil, "", false
	}
	d := t.diff
	if d.switching || d.err != "" || d.notText {
		return nil, "", false
	}
	if d.linked != nil {
		if src := w.diffEditorSource(d); src != nil && src.st != nil && src.st.Buffer == d.linked {
			return src, src.path, true
		}
	}
	var rs *repoState
	var repoClosed bool
	if d.repo != nil {
		rs, repoClosed = w.diffRepo(d)
	}
	path = d.file
	if path == "" && !repoClosed && rs != nil && d.relPath != "" {
		path = rs.absPath(d.relPath)
	}
	if path == "" {
		return nil, "", false
	}
	style := w.pathStyle()
	if !style.IsAbs(path) && w.ws != nil {
		path = style.Join(w.ws.Root(), style.FromSlash(path))
	}
	path = style.Clean(path)
	if w.ws == nil || !insideWithStyle(style, path, w.ws.Root()) || w.isDir(path) {
		return nil, "", false
	}
	if (d.mode == diffCommit || d.mode == diffCompareFile) && d.fileStatus == 'D' {
		return nil, "", false
	}
	if !repoClosed {
		var rel string
		var inRepo bool
		if rs != nil {
			if d.relPath != "" && rs.absPath(d.relPath) == path {
				rel, inRepo = d.relPath, true
			} else {
				rel, _, inRepo = rs.memRelPath(w.git.discovery.Repos, w.git.ignoredRepos, path)
			}
		} else {
			rs, rel, inRepo = w.git.memRepoAndRelFor(path)
		}
		if inRepo && rs != nil {
			if st, exists := rs.byRel[rel]; exists {
				if st.Submodule {
					return nil, "", false
				}
				if st.Conflict {
					if st.ConflictKind == gitx.BothDeleted {
						return nil, "", false
					}
				} else if !gitChangeHasWorktree(st) {
					return nil, "", false
				}
			}
		}
	}
	if tab := w.tabFor(path); tab != nil && tab.deleted && d.mode != diffDisk {
		return nil, "", false
	}
	return nil, path, true
}

func (w *Workbench) diffOldSidePending(t *docTab) bool {
	if t == nil || t.diff == nil || t.diff.st == nil {
		return false
	}
	st := t.diff.st
	if st.ActiveSide() != editor.DiffOld {
		return false
	}
	if snap, ready := t.diff.currentToolbar(); ready {
		return snap.comparing
	}
	if !smallDiffBuffers(st) {
		return true
	}
	return st.Comparing()
}

func smallDiffBuffers(st *editor.DiffState) bool {
	if st == nil {
		return false
	}
	var lines, bytes int
	if st.Old != nil {
		lines += st.Old.LineCount()
		bytes += st.Old.Len()
	}
	if st.New != nil {
		lines += st.New.LineCount()
		bytes += st.New.Len()
	}
	return lines <= 10000 && bytes <= 1<<20
}

func (w *Workbench) canEditDiffSource(t *docTab) bool {
	if w.diffOldSidePending(t) {
		return false
	}
	_, _, ok := w.diffSourceTarget(t)
	return ok
}

func (w *Workbench) editDiffSource() {
	w.editDiffSourceTab(w.activeTab())
}

func (w *Workbench) editDiffSourceTab(t *docTab) {
	linked, path, ok := w.diffSourceTarget(t)
	if !ok {
		return
	}
	st := t.diff.st
	side := st.ActiveSide()
	if side == editor.DiffOld && (w.diffOldSidePending(t) || st.Comparing()) {
		return
	}
	pos := st.CursorPos()
	if side == editor.DiffOld {
		pos.Line = diffNewLine(st.Hunks(), pos.Line)
	}
	pos.Line = max(0, pos.Line)
	pos.Col = max(0, pos.Col)

	target := linked
	if target == nil {
		target = w.scopedTab(path, w.activeGroup, workspaceDocument)
	}
	if target == nil {
		target = w.scopedTab(path, -1, workspaceDocument)
	}
	alreadyOpen := target != nil
	if alreadyOpen {
		target.preview = false
		w.activate(target.id, true)
	} else {
		if w.activeTab() != t {
			w.activate(t.id, true)
		}
		target = w.openFile(path, false)
	}
	if target == nil {
		return
	}
	if target.mdMode == mdModePreview {
		target.mdMode = mdModeEdit
	}
	target.focusEditor = true
	if target.kind == kindText && target.st != nil {
		nextPos := clampEditorPos(target.st.Buffer, pos)
		if alreadyOpen && nextPos != target.st.CursorPos() {
			w.nav.Visit(w.place())
		}
		target.st.GoTo(nextPos)
		return
	}
	if target.kind == kindLoading {
		target.goTo = &pos
		target.goLen = 0
	}
}

func clampEditorPos(buf *editor.Buffer, pos editor.Pos) editor.Pos {
	if buf == nil {
		return pos
	}
	n := max(buf.LineCount(), 1)
	pos.Line = min(max(pos.Line, 0), n-1)
	text := buf.Line(pos.Line)
	pos.Col = min(max(pos.Col, 0), len(text))
	for pos.Col > 0 && pos.Col < len(text) && !utf8.RuneStart(text[pos.Col]) {
		pos.Col--
	}
	return pos
}
