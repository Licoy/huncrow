package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// diffMode is what a diff tab compares.
type diffMode int

const (
	// diffWorking compares the index with the working tree, or the editor's
	// text while the file is open.
	diffWorking diffMode = iota
	// diffStaged compares HEAD with the index.
	diffStaged
	// diffDisk compares the file on disk with the editor's text, as the
	// file changed on disk while edited.
	diffDisk
	// diffCommit compares a historical commit against its first parent.
	diffCommit
	diffCompare
	diffStash
	diffCompareFile
	diffRevisionWorking
	// diffInline compares two in-memory text snapshots (e.g. an AI tool diff).
	diffInline
)

// diffPrefix starts the paths of diff tabs, which no file has.
const diffPrefix = "\x00diff"

// diffDoc is what a diff tab compares, and its viewer's state.
type diffDoc struct {
	mode       diffMode
	comparison *gitComparison
	// file is the file compared, as the workbench names it.
	file string
	// Commit metadata for diffCommit tabs.
	commitHash    string
	commitShort   string
	parentHash    string
	relPath       string
	origPath      string
	fileStatus    byte
	revisionLabel string
	findRename    bool
	inlineOld     string
	inlineNew     string
	repo          *repoState
	repoGen       uint64
	st            *editor.DiffState
	err           string
	// notText tells that a side is not text, which the viewer cannot
	// show.
	notText bool
	// format is how the sides are stored differently while their texts are
	// the same, and oldFormat how Old is, for a New linked to the editor;
	// formatHidden tells that the banner telling it was hidden.
	format       document.FormatChange
	oldFormat    document.TextFormat
	oldKnown     bool
	formatHidden bool
	gen          uint64
	// goLine is the line of the new side whose change to go to once the
	// diff is made, -1 for none.
	goLine int
	// linked tells that New is the buffer of the file's editor.
	linked     *editor.Buffer
	newVersion uint64
	modeChoice int
	loading    bool
	blocking   bool
	switching  bool
	drag       diffLineDrag
	lineGen    uint64
	overview   minimapTrack
	toolbar    diffToolbarState
}

type diffToolbarState struct {
	ready     bool
	st        *editor.DiffState
	oldBuf    *editor.Buffer
	newBuf    *editor.Buffer
	oldVer    uint64
	newVer    uint64
	comparing bool
	total     int
	current   int
	inside    bool
	cursor    editor.Pos
}

func bufVersion(b *editor.Buffer) uint64 {
	if b == nil {
		return 0
	}
	return b.Version()
}

func (d *diffDoc) currentToolbar() (diffToolbarState, bool) {
	if d == nil || d.st == nil {
		return diffToolbarState{}, false
	}
	snap := d.toolbar
	if !snap.ready || snap.st != d.st || snap.oldBuf != d.st.Old || snap.newBuf != d.st.New ||
		snap.oldVer != bufVersion(d.st.Old) || snap.newVer != bufVersion(d.st.New) {
		return diffToolbarState{}, false
	}
	return snap, true
}

// diffPath is the path of the diff tab comparing file by mode.
func diffPath(mode diffMode, file string) string {
	return diffPrefix + strconv.Itoa(int(mode)) + "\x00" + file
}

// commitDiffPath is the path of the diff tab showing file in commitHash.
func commitDiffPath(commitHash, relPath string) string {
	return diffPrefix + strconv.Itoa(int(diffCommit)) + "\x00" + commitHash + "\x00" + relPath
}

// diffName is the name of a diff tab.
func diffName(mode diffMode, file string) string {
	name := filepath.Base(file)
	switch mode {
	case diffStash:
		return locales.GitStashDiff(name)
	case diffStaged:
		return locales.DiffStaged(name)
	case diffDisk:
		return locales.DiffDisk(name)
	}
	return locales.DiffWorking(name)
}

// diffTabName is the title of the diff tab d.
func diffTabName(d *diffDoc) string {
	if d == nil {
		return ""
	}
	if d.mode == diffCompare {
		return locales.GitComparisonTitle(d.comparison.left, d.comparison.right)
	}
	if d.mode == diffCommit {
		return locales.DiffCommit(filepath.Base(d.file), d.commitShort)
	}
	if d.mode == diffRevisionWorking {
		return locales.GitComparisonDiffTitle(filepath.Base(d.file), d.revisionLabel, locales.GitLogWorkingTree())
	}
	if d.mode == diffCompareFile {
		left, right := d.parentHash, d.commitHash
		if right == "" {
			return locales.GitComparisonDiffTitle(filepath.Base(d.file), gitLogShort(left), locales.GitLogWorkingTree())
		}
		return locales.GitComparisonDiffTitle(filepath.Base(d.file), left[:min(7, len(left))], right[:min(7, len(right))])
	}
	if d.mode == diffInline {
		return locales.AiDiffTitle(filepath.Base(d.file))
	}
	return diffName(d.mode, d.file)
}

// blobText is the text of a version of the file name as Git holds it,
// decoded as the file loads (fallback is the encoding of text that is not
// UTF-8): its lines ended by line feeds, as the editor holds it; false for
// bytes that are not text, or too large to compare.
func blobText(name string, b []byte, fallback document.Encoding) (string, bool) {
	text, _, ok := blobSide(name, b, fallback)
	return text, ok
}

// blobSide is blobText with how the bytes store the text.
func blobSide(name string, b []byte, fallback document.Encoding) (string, sideFormat, bool) {
	doc, err := document.Decode(name, b, document.LoadOptions{Fallback: fallback})
	if err != nil || doc.Kind != document.Text {
		return "", sideFormat{}, false
	}
	return doc.Text, docSide(doc, b), true
}

// sideFormat is how a side of a diff is stored, as read.
type sideFormat struct {
	format document.TextFormat
	// known tells that format is: the side exists as exactly decoded text.
	known bool
	// raw is the bytes of the side, when read as bytes (hasRaw).
	raw    []byte
	hasRaw bool
}

// docSide is how doc, decoded from raw (nil for not known), is stored.
func docSide(doc *document.Doc, raw []byte) sideFormat {
	format, known := doc.Format()
	return sideFormat{format: format, known: known, raw: raw, hasRaw: raw != nil}
}

// openDiff shows the diff of file by mode in a tab, going to the change at
// line of its new side (the first change for 0).
func (w *Workbench) openDiff(mode diffMode, file string, line int) {
	var rs *repoState
	if mode == diffWorking || mode == diffStaged {
		rs = w.git.repoFor(file)
		if rs == nil && w.git.repoState != nil && w.git.repoState.repo != nil && !w.git.repoState.closed {
			rs = w.git.repoState
		}
	}
	w.openDiffFor(rs, mode, file, line)
}

// openDiffFor shows the diff of file by mode bound to repository rs.
func (w *Workbench) openDiffFor(rs *repoState, mode diffMode, file string, line int) {
	path := diffPath(mode, file)
	if mode == diffStaged {
		path = diffPath(diffWorking, file)
	}
	var repo *repoState
	var repoGen uint64
	if (mode == diffWorking || mode == diffStaged) && rs != nil && rs.repo != nil && !rs.closed {
		repo, repoGen = rs, rs.gen
	}
	d := &diffDoc{mode: mode, file: file, goLine: line, modeChoice: int(mode), repo: repo, repoGen: repoGen}
	w.openDiffDoc(path, d)
}

// diffRepo returns the repository associated with d, reporting closed when d
// was bound to a specific repository that has since been closed.
func (w *Workbench) diffRepo(d *diffDoc) (rs *repoState, closed bool) {
	if d != nil && d.repo != nil {
		if !w.git.repoValid(d.repo, d.repoGen) {
			return nil, true
		}
		return d.repo, false
	}
	return w.git.repoState, false
}

// openCommitDiff shows a file's diff for a historical commit in a read-only
// diff tab, comparing its first parent (if any) with the commit.
func (w *Workbench) openCommitDiff(detail gitx.CommitDetail, file gitx.CommitFile) {
	w.openCommitDiffFor(w.git.repoState, detail, file)
}

func (w *Workbench) openCommitDiffFor(rs *repoState, detail gitx.CommitDetail, file gitx.CommitFile) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || detail.Hash == "" || file.Path == "" {
		return
	}
	abs := rs.absPath(file.Path)
	parent := ""
	if len(detail.Parents) > 0 {
		parent = detail.Parents[0]
	}
	d := &diffDoc{
		mode:        diffCommit,
		file:        abs,
		commitHash:  detail.Hash,
		commitShort: detail.Short,
		parentHash:  parent,
		relPath:     file.Path,
		origPath:    file.OrigPath,
		fileStatus:  file.Status,
		repo:        rs,
		repoGen:     rs.gen,
		goLine:      0,
	}
	w.openDiffDoc(commitDiffPath(detail.Hash, file.Path), d)
}

// openInlineDiff shows an in-memory before/after diff for file in a read-only
// diff tab without modifying existing Git or disk diff tabs.
func (w *Workbench) openInlineDiff(file, oldText, newText string) {
	if file == "" {
		return
	}
	d := &diffDoc{
		mode:      diffInline,
		file:      file,
		inlineOld: normalizeBufferText(oldText),
		inlineNew: normalizeBufferText(newText),
		goLine:    0,
	}
	w.openDiffDoc(diffPath(diffInline, file), d)
}

func (w *Workbench) openDiffDoc(path string, d *diffDoc) {
	if t := w.tabForInGroup(path, w.activeGroup); t != nil {
		if d.goLine >= 0 {
			t.diff.goLine = d.goLine
		}
		if d.repo != nil {
			t.diff.repo, t.diff.repoGen = d.repo, d.repoGen
		}
		if d.mode == diffInline {
			t.diff.inlineOld, t.diff.inlineNew = d.inlineOld, d.inlineNew
			w.loadDiff(t)
		} else if t.diff.mode != d.mode {
			w.switchDiff(t, d.mode)
		}
		w.activate(t.id, true)
		return
	}
	w.nav.Visit(w.place())
	var t *docTab
	for _, p := range w.tabs {
		p.pinEditedDiff()
		if p.group == w.activeGroup && p.preview && !p.sticky && !p.needsClosePrompt() && w.savingTab(p) == nil && !w.tree.changingPath(p.path) {
			if p.path == d.file && p.st != nil && (d.mode == diffWorking || d.mode == diffDisk || d.mode == diffRevisionWorking) {
				p.preview = false
				continue
			}
			p.resetVim()
			releaseMedia(p)
			*p = docTab{id: p.id, group: p.group, path: path, preview: true}
			t = p
			break
		}
	}
	if t == nil {
		t = &docTab{id: w.nextID, group: w.activeGroup, path: path, preview: w.previewEnabled()}
		w.nextID++
		at := len(w.tabs)
		if i := slices.Index(w.tabIDs(), w.active); i >= 0 {
			at = i + 1
		}
		w.tabs = slices.Insert(w.tabs, w.afterStickyTabs(at, t.group), t)
	}
	t.kind, t.diff = kindDiff, d
	w.activate(t.id, false)
	w.loadDiff(t)
}

// diffSides is the texts a diff compares, as read in the background: a
// nil New takes the editor's buffer.
type diffSides struct {
	old, new             string
	oldFormat, newFormat sideFormat
	editor               bool
	notText              bool
	err                  error
}

// formatChange is how the sides are stored differently while their texts
// are the same; none when New is the editor's, whose format the editor
// holds.
func (s diffSides) formatChange() document.FormatChange {
	if s.editor || s.notText || s.err != nil || s.old != s.new || !s.oldFormat.known || !s.newFormat.known {
		return document.FormatChange{}
	}
	differ := s.oldFormat.hasRaw && s.newFormat.hasRaw && !bytes.Equal(s.oldFormat.raw, s.newFormat.raw)
	return document.CompareFormats(s.oldFormat.format, s.newFormat.format, differ)
}

func revisionDiffPaths(path, original string, status byte) (left, right string) {
	if status != 'A' {
		left = original
		if left == "" {
			left = path
		}
	}
	if status != 'D' {
		right = path
	}
	return left, right
}

// loadDiff reads the texts t compares in the background, and shows them:
// its viewer keeps its place, as they are read again.
func (w *Workbench) loadDiff(t *docTab) {
	w.loadDiffWith(t, true)
}

func (w *Workbench) loadDiffWith(t *docTab, blocking bool) {
	d := t.diff
	w.gen++
	gen := w.gen
	d.gen = gen
	if d.mode == diffInline {
		w.diffLoaded(t, diffSides{old: d.inlineOld, new: d.inlineNew}, nil)
		return
	}
	d.loading = true
	if blocking || d.st == nil {
		d.blocking = true
	}
	var buf *editor.Buffer
	diskFile := document.File{Path: d.file, Workspace: w.ws}
	if ft := w.diffEditorSource(d); ft != nil {
		buf = ft.st.Buffer
		if d.mode == diffDisk {
			diskFile = ft.documentFile()
		}
	}
	rs, repoClosed := w.diffRepo(d)
	if repoClosed {
		d.loading, d.blocking = false, false
		d.err = locales.GitNotRepoTitle()
		return
	}
	repo, repoGen := rs.repo, rs.gen
	rel, inRepo := rs.relPath(w.git.discovery.Repos, d.file)
	inWorkspace := w.ws != nil && w.ws.Contains(d.file)
	mode, file, originRepoGen := d.mode, d.file, d.repoGen
	boundRepo := d.repo != nil
	commitHash, parentHash, commitRel, commitOrig, fileStatus := d.commitHash, d.parentHash, d.relPath, d.origPath, d.fileStatus
	if mode == diffDisk && buf == nil {
		d.loading, d.blocking = false, false
		d.err = locales.FileReadMissing()
		return
	}
	ctx := rs.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	fallback := w.fallbackEncoding()
	fileStatusSnapshot := rs.byRel[rel]
	compareSource := gitCompareSource{revision: parentHash, path: commitRel, findRename: d.findRename}
	if parentHash == "HEAD" && rs.status.Head == "" {
		compareSource.findRename = false
	}
	origRel := fileStatusSnapshot.OrigPath
	go func() {
		var s diffSides
		blobAt := func(rev, repoRel string) (string, sideFormat) {
			if repo == nil || repoRel == "" || s.err != nil || s.notText {
				return "", sideFormat{}
			}
			b, err := repo.Show(ctx, rev, repoRel)
			if err != nil {
				if !missingDiffBlob(err, mode) {
					s.err = err
				}
				return "", sideFormat{}
			}
			text, format, ok := blobSide(file, b, fallback)
			s.notText = s.notText || !ok
			return text, format
		}
		disk := func() (string, sideFormat) {
			doc, err := diskFile.Load(document.LoadOptions{Fallback: fallback})
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return "", sideFormat{}
			case err != nil:
				s.err = err
				return "", sideFormat{}
			case doc.Kind != document.Text:
				s.notText = true
			}
			return doc.Text, docSide(doc, nil)
		}
		switch mode {
		case diffStash:
			if repo == nil {
				s.err = fs.ErrNotExist
				break
			}
			s = readStashDiff(ctx, repo, commitHash, commitRel, commitOrig, file, fallback)
		case diffCommit, diffCompareFile:
			if repo == nil {
				s.err = fs.ErrNotExist
				break
			}
			left, right := revisionDiffPaths(commitRel, commitOrig, fileStatus)
			if parentHash != "" {
				s.old, s.oldFormat = blobAt(parentHash, left)
			}
			if mode == diffCompareFile && commitHash == "" && right != "" {
				if inWorkspace {
					s.new, s.newFormat = disk()
					break
				}
				versions, err := repo.FileVersions(ctx, right)
				if err != nil {
					s.err = err
					break
				}
				if versions.InWorktree {
					var ok bool
					s.new, s.newFormat, ok = blobSide(file, versions.Worktree, fallback)
					s.notText = s.notText || !ok
				}
			} else {
				s.new, s.newFormat = blobAt(commitHash, right)
			}
		case diffRevisionWorking:
			if repo == nil || repoGen != originRepoGen {
				s.err = gitx.ErrNotRepo
				break
			}
			if parentHash == "" && fileStatusSnapshot.Conflict {
				s.err = errors.New(locales.GitCommitConflicted())
				break
			}
			b, err := worktreeComparisonBlob(ctx, repo, compareSource)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.err = err
				break
			}
			if err == nil {
				var ok bool
				s.old, s.oldFormat, ok = blobSide(file, b, fallback)
				s.notText = !ok
			}
			s.editor = buf != nil
			if !s.editor && !s.notText {
				s.new, s.newFormat = disk()
			}
		case diffDisk:
			s.old, s.oldFormat = disk()
			s.editor = true
		default:
			if repo == nil || !inRepo {
				s.err = fs.ErrNotExist
				break
			}
			if mode == diffWorking && fileStatusSnapshot.Conflict {
				s.old, s.oldFormat = blobAt("HEAD", rel)
				if buf == nil {
					s.new, s.newFormat = disk()
				} else {
					s.editor = true
				}
				break
			}
			versions, err := repo.FileVersions(ctx, rel)
			if err != nil {
				s.err = err
				break
			}
			s = decodeGitDiff(mode, file, versions, fallback, buf != nil)
			if mode == diffStaged && origRel != "" {
				s.old, s.oldFormat = blobAt("HEAD", origRel)
			}
		}
		w.update(func() {
			if !w.hasTab(t) || t.diff != d || d.gen != gen {
				return
			}
			if mode == diffCompareFile || mode == diffRevisionWorking {
				if boundRepo {
					if !w.git.repoValid(rs, repoGen) {
						d.loading, d.blocking = false, false
						d.err = locales.GitNotRepoTitle()
						return
					}
				} else if !w.git.repoIsCurrent(rs, repoGen) {
					return
				}
			}
			if boundRepo && !w.git.repoValid(rs, repoGen) {
				d.loading, d.blocking = false, false
				d.err = locales.GitNotRepoTitle()
				return
			}
			if d.mode == diffWorking || d.mode == diffDisk || d.mode == diffRevisionWorking {
				var current *editor.Buffer
				if source := w.diffEditorSource(d); source != nil {
					current = source.st.Buffer
				}
				if current != buf {
					w.loadDiff(t)
					return
				}
			}
			w.diffLoaded(t, s, buf)
		})
	}()
}

// diffLoaded shows the texts read for t's diff: Reset keeps the viewer's
// place where the texts are as they were.
func (w *Workbench) diffLoaded(t *docTab, s diffSides, buf *editor.Buffer) {
	d := t.diff
	d.err, d.notText, d.loading, d.blocking, d.switching = "", s.notText, false, false, false
	d.format, d.oldFormat, d.oldKnown = s.formatChange(), s.oldFormat.format, s.oldFormat.known
	if s.err != nil {
		d.err = locales.DiffFailed(gitMessage(s.err))
		return
	}
	if s.notText {
		return
	}
	lang := languageFor(d.file)
	if d.st != nil && (d.st.Old.String() != s.old ||
		(s.editor && d.linked != buf || !s.editor && d.st.New.String() != s.new)) {
		d.st.SetSelectedLines(editor.DiffLineRange{}, false)
	}
	if d.st == nil {
		d.st = &editor.DiffState{Old: editor.NewBuffer(s.old), ScrollPastEnd: true}
		d.st.Old.SetLanguage(lang)
	} else if d.st.Old.String() != s.old {
		d.st.Old.Reset(s.old)
	}
	switch {
	case s.editor:
		d.st.New = buf
		if d.linked != buf {
			d.newVersion = buf.Version()
		}
		d.linked = buf
	case d.st.New == nil || d.linked != nil:
		d.st.New, d.linked = editor.NewBuffer(s.new), nil
		d.st.New.SetLanguage(lang)
	case d.st.New.String() != s.new:
		d.st.New.Reset(s.new)
	}
	d.st.Editable = d.linked != nil && !w.readOnly(d.file)
}

// readOnly tells whether the editor of file is read-only.
func (w *Workbench) diffEditorSource(d *diffDoc) *docTab {
	t := w.tabFor(d.file)
	if t == nil || t.kind != kindText || t.st == nil || t.deleted && d.mode != diffDisk {
		return nil
	}
	return t
}

func (w *Workbench) readOnly(file string) bool {
	t := w.tabFor(file)
	return t != nil && t.st != nil && t.st.ReadOnly
}

// refreshDiffs reads the texts of the diff tabs for the active repository
// again, as its status changes. Historical commit diffs are immutable and
// skipped.
func (w *Workbench) refreshDiffs() {
	w.refreshDiffsFor(w.git.repoState)
}

// refreshDiffsFor refreshes open diff tabs belonging to rs.
func (w *Workbench) refreshDiffsFor(rs *repoState) {
	if rs == nil {
		return
	}
	active := w.git.isActiveRepoState(rs)
	for _, t := range w.tabs {
		if t.diff == nil {
			continue
		}
		switch t.diff.mode {
		case diffWorking, diffStaged:
			if t.diff.repo == rs || (t.diff.repo == nil && active) {
				w.loadDiffWith(t, false)
			}
		case diffDisk:
			if active {
				w.loadDiffWith(t, false)
			}
		case diffRevisionWorking:
			if (t.diff.repo == rs || (t.diff.repo == nil && active)) && (t.diff.parentHash == "" || t.diff.parentHash == "HEAD") {
				w.loadDiffWith(t, false)
			}
		}
	}
}

// pinEditedDiff keeps the preview tab once its linked text has changed.
func (t *docTab) pinEditedDiff() {
	if d := t.diff; d != nil && d.linked != nil && d.linked.Version() != d.newVersion {
		t.preview = false
		d.newVersion = d.linked.Version()
	}
}

// diffArea is the viewer of t's diff, or a page telling why it cannot
// show.
func (w *Workbench) diffArea(c *ui.Context, p *theme.Palette, t *docTab) {
	d := t.diff
	if d.mode == diffCompare {
		w.gitComparisonView(c, p, d.comparison)
		return
	}
	t.pinEditedDiff()
	rs, repoClosed := w.diffRepo(d)
	if d.mode == diffRevisionWorking && (repoClosed || rs == nil || d.repoGen != rs.gen) {
		notice(c, p, icons.Warning, locales.GitNotRepoTitle(), "", nil)
		return
	}
	if repoClosed {
		notice(c, p, icons.Warning, locales.GitNotRepoTitle(), "", nil)
		return
	}
	w.syncDiffEditorSource(t)
	d.resolveDiffSelectionPress()
	showViewer := !d.switching && d.err == "" && !d.notText && d.st != nil
	if showViewer || d.mode == diffWorking || d.mode == diffStaged {
		w.diffToolbar(c, p, t, showViewer)
	}

	switch {
	case d.switching:
		ui.Box(c).Grow(1).MinHeight(0)
		return
	case d.err != "":
		notice(c, p, icons.Warning, locales.NoticeFailedTitle(), d.err, func() {
			textButton(c.Key("diff-retry"), p, locales.ActionRetry(), buttonNormal).
				OnClick(func() { w.loadDiff(t) })
		})
		return
	case d.notText:
		var action func()
		if d.mode == diffWorking {
			action = func() {
				setButtonDisabled(textButton(c.Key("diff-stage-file"), p, locales.GitStageWholeFile(), buttonNormal), rs.busy).
					OnClick(func() { w.stageDiffFileFor(rs, d.file) })
			}
		}
		notice(c, p, icons.Binary, locales.DiffNotText(), "", action)
		return
	case d.st == nil:
		ui.Box(c).Grow(1).MinHeight(0)
		return
	}
	w.diffFormatBanner(c, p, t)
	w.diffEditor(c, p, t)
}

func (w *Workbench) syncDiffEditorSource(t *docTab) {
	d := t.diff
	source := w.diffEditorSource(d)
	if d.linked == nil {
		if d.mode == diffRevisionWorking && d.st != nil && source != nil && !d.loading && d.err == "" {
			w.loadDiff(t)
		}
		return
	}
	if source == nil || source.st.Buffer != d.linked {
		// Preserve the old link until diffLoaded has replaced New. Resetting New
		// in place here would overwrite the original editor and its Undo history.
		d.st.Editable = false
		if !d.loading && d.err == "" {
			w.loadDiff(t)
		}
	}
}

func (w *Workbench) diffEditor(c *ui.Context, p *theme.Palette, t *docTab) {
	d := t.diff
	st := d.st
	st.Font = w.codeFont()
	st.TabSize, _ = w.indentOf(t)
	st.Wrap = w.wrap
	st.Theme = w.editorThemeFor(p, st.New)
	gitDiff := d.mode == diffWorking || d.mode == diffStaged
	rs, repoClosed := w.diffRepo(d)
	rel := ""
	if rs != nil {
		rel, _ = rs.relPath(w.git.discovery.Repos, d.file)
	}
	lineOps := gitDiff && !repoClosed && rs != nil && !d.blocking && !rs.byRel[rel].Conflict
	st.HunkActions, st.LineSelection = lineOps, lineOps
	if lineOps {
		st.OnLineSelection = d.drag.selectLines
	}
	if gitDiff {
		st.RenderHunkActions = func(c *ui.Context, bar ui.Element, a *editor.DiffHunkActions) {
			h := a.Hunk
			bar.Row().Gap(theme.Space4).Children(func() {
				w.gitLineButtons(c, p, t, hunkSelection(h), &h)
			})
		}
	}
	key := "diff-" + strconv.Itoa(t.id)
	if d.mode == diffStash {
		w.stashDiffView(c.Key(key), p, st, &d.overview)
	} else {
		ui.Row(c.Key(key + "-row")).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			view := editor.DiffView(c.Key(key), st).Grow(1).MinHeight(0).MinWidth(0)
			if st.LineSelection {
				d.trackLineSelection(view, c.Services().Invalidate)
			}
			w.diffOverviewStrip(c, p, st, &d.overview, key+"-overview")
		})
	}
	if d.goLine >= 0 && !st.Comparing() {
		if i := hunkAt(st.Hunks(), d.goLine); i >= 0 {
			st.GoToHunk(i)
			st.Focus()
		}
		d.goLine = -1
	}
	snap := diffToolbarState{
		ready:     true,
		st:        st,
		oldBuf:    st.Old,
		newBuf:    st.New,
		oldVer:    bufVersion(st.Old),
		newVer:    bufVersion(st.New),
		comparing: st.Comparing(),
		cursor:    st.CursorPos(),
	}
	if !snap.comparing {
		snap.total = len(st.Hunks())
		snap.current, snap.inside = st.CurrentHunk()
	}
	if d.toolbar != snap {
		d.toolbar = snap
		c.Services().Invalidate()
	}
}

// hunkAt is the index of the change of hunks at line of the new side, or
// the first after it, else the last; -1 for none.
func hunkAt(hunks []editor.DiffHunk, line int) int {
	for i, h := range hunks {
		if line < max(h.NewEnd, h.NewStart+1) {
			return i
		}
	}
	return len(hunks) - 1
}

// loadBase reads the HEAD version of t's file in the background, which the
// editor's gutter marks its changes against: none for a file Git does not
// track, or not as text.
func (w *Workbench) loadBase(t *docTab) {
	if t.kind != kindText || t.st == nil {
		return
	}
	w.gen++
	gen := w.gen
	t.baseGen = gen
	rs := w.git.repoFor(t.path)
	if rs == nil || rs.repo == nil {
		w.clearTabBase(t)
		return
	}
	repo, ctx, repoGen := rs.repo, rs.ctx, rs.gen
	rel, ok := rs.relPath(w.git.discovery.Repos, t.path)
	if !ok {
		w.clearTabBase(t)
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, head, fallback := t.path, rs.status.Head, w.fallbackEncoding()
	go func() {
		b, err := repo.Show(ctx, "HEAD", rel)
		text, isText := blobText(path, b, fallback)
		w.updateRepo(rs, repoGen, func() {
			if !w.hasTab(t) || t.baseGen != gen || t.st == nil || w.git.repoFor(t.path) != rs {
				return
			}
			if err != nil || !isText {
				w.clearTabBase(t)
				return
			}
			t.baseRepo, t.baseRepoGen, t.baseHead = rs, repoGen, head
			if base := t.st.DiffBase; base != nil {
				if base.String() != text {
					base.Reset(text)
				}
				return
			}
			w.setBase(t, editor.NewBuffer(text))
		})
	}()
}

// clearTabBase removes the gutter diff base and its owning repository metadata
// from t.
func (w *Workbench) clearTabBase(t *docTab) {
	if t.st != nil {
		w.setBase(t, nil)
	}
	t.baseRepo = nil
	t.baseRepoGen = 0
	t.baseHead = ""
}

// reloadBasesForRepo reloads gutter diff bases for open text tabs belonging to
// rs (or previously backed by rs).
func (w *Workbench) reloadBasesForRepo(rs *repoState) {
	if rs == nil {
		return
	}
	for _, t := range w.tabs {
		if t.kind != kindText || t.st == nil {
			continue
		}
		if w.git.repoFor(t.path) == rs || t.baseRepo == rs {
			w.loadBase(t)
		}
	}
}

// setBase makes base what t's gutter marks changes against: a click on
// a mark opens the actions for that change.
func (w *Workbench) setBase(t *docTab, base *editor.Buffer) {
	t.st.DiffBase = base
	t.st.OnGutterClick = nil
	if base != nil {
		t.st.OnGutterClick = func(line int) { w.gutterClick(t, line) }
	}
}

// lineChanged tells whether the gutter marks line as changed: in an added
// or modified range, or where lines were deleted.
func lineChanged(hunks []gitx.Hunk, line int) bool {
	for _, h := range hunks {
		if h.Count == 0 {
			if line == h.Start || line == h.Start-1 {
				return true
			}
			continue
		}
		if line >= h.Start && line < h.Start+h.Count {
			return true
		}
	}
	return false
}
