package app

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const blameIdle = 350 * time.Millisecond

type blameIdentity struct {
	repo           *repoState
	repoGen        uint64
	rel, head, rev string
	status         gitx.FileStatus
}

type blameKey struct {
	blameIdentity
	buffer                                   *editor.Buffer
	version                                  uint64
	dirty, deleted, ignoreSpace, detectMoves bool
}

type blameViewState struct {
	open, pending, ready        bool
	key                         blameKey
	gen                         uint64
	cancel                      context.CancelFunc
	err                         error
	data                        gitx.Blame
	cursor                      int
	selection, observed, inline bool
	due                         time.Time
	inlay                       *editor.Inlay
	presentation                blamePresentation
	geometry                    []blameGeometry
}

type gitTracking struct {
	identity                           blameIdentity
	pending, known, tracked, committed bool
	err                                error
}

func (w *Workbench) blameIdentity(t *docTab) blameIdentity {
	if rev := t.revision; rev != nil {
		rs := rev.repo
		if rs == nil {
			rs = w.git.repoState
		}
		if rs != nil && w.git.repoValid(rs, rev.repoGen) && rs.repo != nil {
			return blameIdentity{repo: rs, repoGen: rev.repoGen, rel: rev.rel, rev: rev.hash}
		}
		return blameIdentity{}
	}
	rs := w.git.repoFor(t.path)
	if rs == nil || !rs.loaded {
		return blameIdentity{}
	}
	rel, ok := rs.relPath(w.git.discovery.Repos, t.path)
	if !ok || rel == "." {
		return blameIdentity{}
	}
	return blameIdentity{repo: rs, repoGen: rs.gen, rel: rel, head: rs.status.Head, status: rs.byRel[rel]}
}

func (id blameIdentity) headPath() string {
	if id.status.Index == 'R' && id.status.OrigPath != "" {
		return id.status.OrigPath
	}
	return id.rel
}

func (w *Workbench) checkEditorTracking(t *docTab, id blameIdentity) {
	old := t.gitTracking
	if id == old.identity && (old.known || old.pending) {
		return
	}
	t.gitTracking = gitTracking{identity: id, known: true, tracked: id.rev != "", committed: id.rev != ""}
	if id.rel == "" || id.rev != "" || id.status.Index == '?' {
		return
	}
	baseMatches := t.st != nil && t.st.DiffBase != nil && t.baseHead == id.head &&
		(t.baseRepo == id.repo && t.baseRepoGen == id.repoGen || (t.baseRepo == nil && id.repo == w.git.repoState))
	if baseMatches || id.status.Path != "" && !id.status.Conflict && id.status.Index != 'D' && !id.status.Submodule {
		t.gitTracking.tracked = true
		t.gitTracking.committed = id.head != "" && id.status.Index != 'A'
		return
	}
	rs := id.repo
	if rs == nil || rs.repo == nil {
		return
	}
	t.gitTracking.known, t.gitTracking.pending = false, true
	repo, ctx, gen := rs.repo, rs.ctx, rs.gen
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		tracked, committed, err := readGitTracking(ctx, repo, id)
		w.updateRepo(rs, gen, func() {
			if !w.hasTab(t) || id != w.blameIdentity(t) || t.gitTracking.identity != id {
				return
			}
			t.gitTracking = gitTracking{identity: id, known: true, tracked: tracked, committed: committed, err: err}
			if err != nil && !errors.Is(err, context.Canceled) {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("ls-files", gitMessage(err)))
			}
		})
	}()
}

func readGitTracking(ctx context.Context, repo *gitx.Repo, id blameIdentity) (tracked, committed bool, err error) {
	if id.head != "" {
		_, err = repo.Show(ctx, id.head, id.rel)
		if err == nil {
			return true, true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, false, err
		}
	}
	_, err = repo.Show(ctx, "", id.rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	return err == nil, false, err
}

func (w *Workbench) annotateDisabled(t *docTab) string {
	if t == nil {
		return locales.GitFileUnavailable()
	}
	if t.blame.open {
		return ""
	}
	id := w.blameIdentity(t)
	switch {
	case id.rel == "":
		return locales.GitFileOutsideRepo()
	case t.kind != kindText && t.kind != kindRevision || t.st == nil:
		return locales.GitBlameTextOnly()
	case id.rev != "":
		return ""
	case t.gitTracking.identity == id && t.gitTracking.err != nil:
		return locales.GitBlameFailed(gitMessage(t.gitTracking.err))
	case id.status.Index == '?' || t.gitTracking.identity == id && t.gitTracking.known && !t.gitTracking.tracked:
		return locales.GitFileUntracked()
	case t.gitTracking.identity != id || !t.gitTracking.known:
		return locales.GitLoading()
	}
	return ""
}

func (w *Workbench) toggleAnnotate(t *docTab) {
	if reason := w.annotateDisabled(t); reason != "" {
		w.toast(reason)
		return
	}
	t.blame.open = !t.blame.open
	if t.blame.open {
		if t.mdMode == mdModePreview {
			t.mdMode = mdModeEdit
		}
		// A command can explicitly retry a failed inline read.
		if t.blame.err != nil {
			t.blame.reset(blameKey{})
		}
	} else if !w.set.GitBlameInline {
		t.blame.reset(blameKey{})
	}
}

func (b *blameViewState) reset(key blameKey) {
	if b.cancel != nil {
		b.cancel()
	}
	b.gen++
	b.key = key
	b.pending, b.ready, b.observed = false, false, false
	b.cancel, b.err, b.data = nil, nil, gitx.Blame{}
	b.presentation.cells, b.geometry = nil, nil
}

func (w *Workbench) syncEditorBlame(c *ui.Context, t *docTab) {
	id := w.blameIdentity(t)
	w.checkEditorTracking(t, id)
	if id.rel != "" && id.repo != nil {
		w.loadEditorGitHostingFor(id.repo)
	}
	b := &t.blame
	st := t.st
	inline := w.set.GitBlameInline && t.revision == nil
	want := (b.open || inline) && t.gitTracking.tracked && t.gitTracking.identity == id
	if !want {
		if b.key.buffer != nil {
			b.reset(blameKey{})
		}
		t.setBlameInlay(nil)
		return
	}
	key := newEditorBlameKey(t, id, w.git.blame)
	changed := b.key != key
	if changed {
		b.reset(key)
	}
	cursor, selected := st.Cursor(), editorHasNonEmptySelection(st)
	if !b.observed || cursor != b.cursor || selected != b.selection || inline != b.inline {
		b.cursor, b.selection, b.inline, b.observed = cursor, selected, inline, true
		b.due = c.Now().Add(blameIdle)
	}
	wait := b.due.Sub(c.Now())
	if b.open && changed && !key.dirty {
		wait = 0
	}
	if wait > 0 {
		c.After(wait)
	}
	if !b.ready && !b.pending && b.err == nil && (b.open && (changed && !key.dirty || wait <= 0) || inline && !selected && wait <= 0) {
		w.loadEditorBlame(t, key, t.gitTracking.committed)
	}
	if !inline || selected || !b.ready || b.due.After(c.Now()) {
		t.setBlameInlay(nil)
		return
	}
	cursorLine := st.CursorPos().Line
	line, ok := blameAt(b.data.Lines, cursorLine)
	if !ok {
		t.setBlameInlay(nil)
		return
	}
	hint := editor.Inlay{
		Offset:   st.Buffer.Snapshot().LineEnd(cursorLine),
		Text:     theme.BlameInlayGap + blameInlineText(line, b.data.Commits[line.Commit], c.Now()),
		Trailing: true, Ellipsis: "…",
	}
	t.setBlameInlay(&hint)
}

func newEditorBlameKey(t *docTab, id blameIdentity, options session.GitBlame) blameKey {
	return blameKey{
		blameIdentity: id, buffer: t.st.Buffer, version: t.st.Buffer.Version(),
		dirty: t.dirty(), deleted: t.deleted,
		ignoreSpace: options.IgnoreWhitespace, detectMoves: options.DetectMoves,
	}
}

func readEditorBlame(ctx context.Context, repo *gitx.Repo, key blameKey, snapshot editor.Snapshot, committed bool) (gitx.Blame, error) {
	if !committed {
		return uncommittedBlame(snapshot.String()), nil
	}
	options := editorBlameOptions(key)
	path := key.headPath()
	if key.rev == "" && (key.dirty || key.deleted || path != key.rel) {
		options.Contents = []byte(snapshot.String())
	}
	return repo.Blame(ctx, path, options)
}

func (w *Workbench) loadEditorBlame(t *docTab, key blameKey, committed bool) {
	rs := key.repo
	if rs == nil || rs.repo == nil {
		return
	}
	b := &t.blame
	b.gen++
	parentCtx := rs.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	b.cancel, b.pending = cancel, true
	gen, seq, repo := rs.gen, b.gen, rs.repo
	snapshot := key.buffer.Snapshot()
	go func() {
		defer cancel()
		data, err := readEditorBlame(ctx, repo, key, snapshot, committed)
		w.updateRepo(rs, gen, func() {
			if !w.hasTab(t) || b.gen != seq || t.st == nil || t.st.Buffer != key.buffer ||
				key.version != key.buffer.Version() || key.blameIdentity != w.blameIdentity(t) {
				return
			}
			b.cancel, b.pending, b.ready = nil, false, err == nil
			b.err, b.data = err, data
			b.presentation = blamePresentation{}
			if err != nil {
				if b.open {
					w.toast(locales.GitBlameFailed(gitMessage(err)))
				}
				b.open = false
				w.logf(outputGit, true, locales.OutputGitCommandFailed("blame", gitMessage(err)))
			}
		})
	}()
}

func (t *docTab) setBlameInlay(hint *editor.Inlay) {
	prev := t.blame.inlay
	if prev == nil && hint == nil || prev != nil && hint != nil && *prev == *hint {
		return
	}
	t.blame.inlay = hint
	t.syncGitEditorInlays()
}

func (t *docTab) syncGitEditorInlays() {
	if t.st == nil {
		return
	}
	inlays := buildInlineDiagnostics(t.st.Buffer, t.st.Diagnostics())
	if hint := t.blame.inlay; hint != nil {
		for i := range inlays {
			if inlays[i].Trailing && inlays[i].Offset == hint.Offset {
				inlays[i].Text += theme.BlameInlayGap + "•" + hint.Text
				inlays[i].Ellipsis = hint.Ellipsis
				t.st.SetInlays(inlays)
				return
			}
		}
		inlays = append(inlays, *hint)
	}
	t.st.SetInlays(inlays)
}

func (w *Workbench) codeEditorView(c *ui.Context, p *theme.Palette, t *docTab, key string) {
	w.syncEditorBlame(c, t)
	drawEditor := func() {
		t.findBarSeen = false
		t.comp.rendered = nil
		w.configureVimInput(t)
		e := w.editableEditorView(c.Key(key), t).Bind(&t.editorHandle).Grow(1).MinHeight(0).MinWidth(0)
		w.vimReadOnlyInput(t, e)
		if !t.findBarSeen {
			t.findBarWasOpen = false
		}
		t.editorBounds = t.editorHandle.Bounds(c)
		if t.focusEditor {
			t.focusEditor = false
			w.focusControl(c, &t.editorHandle)
		}
	}
	ui.Row(c.Key("annotated-editor")).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
		if t.blame.open {
			w.blameColumn(c, p, t)
		}
		drawEditor()
		if w.set.EditorMinimap {
			w.editorMinimapView(c, p, t)
		} else {
			t.minimap.clear()
		}
	})
}
