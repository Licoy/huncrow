package app

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/media"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// Sizes past which a text file opens with less, as M0 measured: without
// highlighting from 10 MiB, read-only from 20 MiB (the document's
// ReadOnly), and read-only in plain text with a line over 5 MiB.
const (
	noHighlightSize = 10 << 20
	longLineSize    = 5 << 20
)

// openLoadWait is how long opening a file into view waits for its read
// before showing the loading state.
const openLoadWait = 60 * time.Millisecond

// longestLine returns the length in bytes of text's longest line.
func longestLine(text string) int {
	n := 0
	for line := range strings.SplitSeq(text, "\n") {
		n = max(n, len(line))
	}
	return n
}

// fallbackEncoding is the encoding the settings give files that are not
// valid UTF-8, "" for none.
func (w *Workbench) fallbackEncoding() document.Encoding {
	enc := document.Encoding(w.set.FilesEncoding)
	if enc != document.UTF8 && slices.Contains(document.Encodings(), enc) {
		return enc
	}
	return ""
}

// newEOL is the line ending of new files, from the settings.
func (w *Workbench) newEOL() document.EOL {
	switch w.set.FilesEOL {
	case "crlf":
		return document.CRLF
	case "lf":
		return document.LF
	}
	if w.goos == "windows" {
		return document.CRLF
	}
	return document.LF
}

// load reads t's file in the background and shows it; keep keeps the
// editor's text, caret and scroll for a file loaded again.
func (w *Workbench) load(t *docTab, keep bool) {
	w.loadWithEncoding(t, keep, "")
}

type reloadSnapshot struct {
	path                       string
	file                       document.File
	st                         *editor.State
	stamp                      document.Stamp
	loadGen, checkGen, pathGen uint64
	version, metaVer           uint64
	deleted, conflict, force   bool
	snippetSession             uint64
	snippetDraftRev            uint64
}

type loadResult struct {
	doc     *document.Doc
	err     error
	long    bool
	preview *preparedPreview
}

func snapshotReload(t *docTab) reloadSnapshot {
	s := reloadSnapshot{
		path: t.path, file: t.documentFile(), st: t.st, stamp: t.stamp, loadGen: t.loadGen, checkGen: t.checkGen, pathGen: t.pathGen,
		metaVer: t.metaVer, deleted: t.deleted, conflict: t.conflict, force: t.force,
	}
	if t.st != nil {
		s.version = t.st.Buffer.Version()
	} else if t.merge != nil {
		s.version = t.merge.buffer().Version()
	} else if t.kind == kindSnippets && t.snippetsPage != nil {
		f := &t.snippetsPage.form
		s.snippetSession = f.sessionID
		s.snippetDraftRev = f.draftRev
		s.version = f.bodyVersion()
	}
	return s
}

// loadWithEncoding reads t's file in the background using enc (or automatic
// detection when enc is empty) and updates t on the UI thread.
func (w *Workbench) loadWithEncoding(t *docTab, keep bool, enc document.Encoding) {
	if keep && w.savingTab(t) != nil {
		return
	}
	playbackReload := t.isPlaybackMedia()
	if playbackReload {
		keep = false
	}
	releaseMedia(t)
	w.gen++
	t.loadGen = w.gen
	if playbackReload {
		t.media.loading = true
	} else if !keep {
		t.resetVim()
		t.kind = kindLoading
	}
	before := snapshotReload(t)
	o := document.LoadOptions{Encoding: enc, Fallback: w.fallbackEncoding()}
	ctx, hasUpdater := w.ctx, w.win != nil || w.updateFn != nil
	// A file opened into view is waited for briefly, so one read in time
	// replaces the previous file in the same frame instead of flashing
	// the empty loading state (and the status bar without its items).
	var handoff chan loadResult
	if !keep && w.openWait > 0 && w.activeTabIn(t.group) == t {
		handoff = make(chan loadResult, 1)
	}
	finish := func(result loadResult) {
		w.finishReload(t, before, result, keep)
	}
	publish := func(result loadResult) {
		if hasUpdater {
			w.update(func() { finish(result) })
		} else {
			result.preview.discardAudio()
		}
	}
	go func() {
		result := readTabDocument(ctx, before.file, o)
		if handoff != nil {
			handoff <- result
		} else {
			publish(result)
		}
	}()
	if handoff == nil {
		return
	}
	timer := time.NewTimer(w.openWait)
	defer timer.Stop()
	select {
	case result := <-handoff:
		if hasUpdater && result.doc != nil && result.doc.Kind == document.Audio {
			publish(result)
		} else {
			finish(result)
		}
	case <-timer.C:
		go func() { publish(<-handoff) }()
	}
}

func readTabDocument(ctx context.Context, file document.File, o document.LoadOptions) loadResult {
	doc, err := file.Load(o)
	result := loadResult{doc: doc, err: err}
	if err != nil {
		return result
	}
	switch doc.Kind {
	case document.Text:
		result.long = longestLine(doc.Text) > longLineSize
	case document.Image:
		result.preview = prepareImagePreview(file.Path, doc)
	case document.Audio:
		if file.ExternalRemote || (file.Workspace != nil && file.Workspace.IsRemote()) {
			return result
		}
		path := file.Path
		if file.Workspace != nil && doc.Stamp.WorkspaceTarget != "" {
			path = filepath.Join(file.Workspace.Root(), doc.Stamp.WorkspaceTarget)
		}
		result.preview, result.err = prepareAudioPreview(ctx, path)
	}
	return result
}

func (w *Workbench) finishReload(t *docTab, before reloadSnapshot, result loadResult, keep bool) {
	defer result.preview.discardAudio()
	if w.shutDown || !w.hasTab(t) || t.path != before.path || t.loadGen != before.loadGen || t.pathGen != before.pathGen {
		return
	}
	if keep {
		now := snapshotReload(t)
		if now.st != before.st || now.stamp != before.stamp || now.checkGen != before.checkGen ||
			now.deleted != before.deleted || now.conflict != before.conflict || now.force != before.force ||
			w.savingTab(t) != nil {
			return
		}
		if now.version != before.version || now.metaVer != before.metaVer {
			if result.doc != nil && result.doc.Stamp != before.stamp {
				w.markDiskConflict(t)
			} else if errors.Is(result.err, fs.ErrNotExist) {
				w.markDiskDeleted(t, true)
			}
			return
		}
	}
	w.loaded(t, result.doc, result.err, result.long, result.preview, keep)
	if !keep {
		w.finishGitTextLoad(t)
	}
}

func (w *Workbench) markDiskDeleted(t *docTab, deleted bool) {
	w.setTabDeleted(t, deleted)
	for _, peer := range w.peerTabs(t) {
		w.setTabDeleted(peer, deleted)
	}
}

func (w *Workbench) setTabDeleted(t *docTab, deleted bool) {
	if deleted && !t.deleted && (t.isPlaybackMedia() || t.kind == kindLoading) {
		releaseMedia(t)
		w.gen++
		t.loadGen = w.gen
		if t.kind == kindLoading {
			t.kind, t.err = kindFailed, fs.ErrNotExist
		}
	}
	t.deleted = deleted
}

func (w *Workbench) markDiskConflict(t *docTab) {
	t.conflict, t.force = true, false
	for _, peer := range w.peerTabs(t) {
		peer.conflict, peer.force = true, false
	}
}

func (w *Workbench) loaded(t *docTab, doc *document.Doc, err error, long bool, preview *preparedPreview, keep bool) {
	releaseMedia(t)
	unsupportedAudio := doc != nil && doc.Kind == document.Audio && errors.Is(err, media.ErrUnsupportedAudio)
	if err != nil && !unsupportedAudio {
		t.manualReloadGen = 0
		if (keep || t.isPlaybackMedia()) && errors.Is(err, fs.ErrNotExist) {
			w.markDiskDeleted(t, true)
			return
		}
		t.err = err
		if !keep || t.st == nil {
			if t.st != nil && !w.hasSurvivingPeer(t, map[int]bool{t.id: true}) {
				w.clearBufferUnnecessary(t.st.Buffer)
				w.clearSemanticTokens(t.st.Buffer)
			}
			t.resetVim()
			t.kind, t.st = kindFailed, nil
		}
		w.logf(outputApp, true, locales.FileReadError(t.name(), err.Error()))
		return
	}
	t.resetVim()
	t.err, t.saveErr = nil, nil
	t.enc, t.eol, t.indent, t.stamp, t.size = doc.Encoding, doc.EOL, doc.Indent, doc.Stamp, doc.Stamp.Size
	t.savedEnc, t.savedEOL, t.metaDirty = doc.Encoding, doc.EOL, false
	t.savedText, t.recovered = nil, false
	t.lossy = doc.Lossy
	t.animated = doc.Animated
	t.metaVer++
	t.deleted, t.conflict, t.force = false, false, false
	if !keep {
		t.indentOverride = false
		t.langOverride = false
		t.customLang = nil
	}
	manualReload := t.manualReloadGen != 0 && t.manualReloadGen == t.loadGen
	t.manualReloadGen = 0
	notifyManualReload := func() {
		if manualReload {
			w.toast(locales.ToastFileReloaded(t.name()))
		}
	}
	switch doc.Kind {
	case document.Text:
	case document.Image, document.Video, document.Audio:
		w.lspCloseTab(t)
		w.cancelTabStructure(t)
		t.st = nil
		w.installMediaPreview(t, doc, preview)
		notifyManualReload()
		return
	case document.TooLarge:
		w.lspCloseTab(t)
		w.cancelTabStructure(t)
		t.kind, t.st = kindTooLarge, nil
		notifyManualReload()
		return
	default:
		w.lspCloseTab(t)
		w.cancelTabStructure(t)
		t.kind, t.st = kindBinary, nil
		notifyManualReload()
		return
	}
	lang := languageForDoc(t.path, doc.Text)
	if keep && t.langOverride {
		lang = t.customLang
	}
	switch {
	case long:
		t.info, lang = infoLongLine, nil
	case doc.ReadOnly && doc.Stamp.Size >= noHighlightSize:
		t.info, lang = infoLarge, nil
	case doc.Stamp.Size >= noHighlightSize:
		t.info, lang = infoNoHighlight, nil
	case t.access == libraryDocument:
		t.info = infoLibrary
	case doc.ReadOnly:
		t.info = infoReadOnly
	default:
		t.info = infoNone
	}
	sharedPeer := (*docTab)(nil)
	isLog := document.IsLogName(t.name())
	if keep && t.st != nil {
		st := t.st
		sels, y := st.Selections(), st.ScrollY()
		// A log view whose caret sits at the end follows what is appended.
		follow := isLog && caretAtEnd(sels, st.Buffer.Len())
		for _, peer := range w.peerTabs(t) {
			if peer.st != nil && peer.st.Buffer == st.Buffer {
				peer.resetVim()
			}
		}
		w.clearBufferUnnecessary(st.Buffer)
		w.forgetSemanticTokens(st.Buffer)
		st.Buffer.Reset(doc.Text)
		st.Buffer.SetLanguage(lang)
		n := st.Buffer.Len()
		if follow {
			st.Select(n, n)
		} else {
			for i := range sels {
				sels[i].Anchor, sels[i].Head = min(sels[i].Anchor, n), min(sels[i].Head, n)
			}
			if len(sels) > 0 {
				st.SetSelections(sels...)
			}
			st.SetScrollY(y)
		}
	} else if peer := w.textPeerTab(t); peer != nil {
		sharedPeer = peer
		t.copyFileState(peer)
		tab := t
		t.st = &editor.State{
			Buffer:  peer.st.Buffer,
			OnInput: func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) },
			Label:   t.name(),
		}
	} else {
		buf := editor.NewBuffer(doc.Text)
		buf.SetLanguage(lang)
		tab := t
		t.st = &editor.State{
			Buffer:  buf,
			OnInput: func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) },
			Label:   t.name(),
		}
	}
	if sharedPeer != nil {
		t.st.ReadOnly = sharedPeer.st.ReadOnly
	} else {
		t.st.ReadOnly = doc.ReadOnly || long || t.access == libraryDocument
	}
	if !keep {
		w.cancelTabStructure(t)
	}
	t.kind = kindText
	w.attachEditorLSP(t)
	if sharedPeer != nil {
		t.lspOpen = sharedPeer.lspOpen
		t.lspLang = sharedPeer.lspLang
		t.lspVer = sharedPeer.lspVer
		t.lspText = sharedPeer.lspText
		t.wordsReady = sharedPeer.wordsReady
		t.wordsVer = sharedPeer.wordsVer
		if sharedPeer.st.DiffBase != nil {
			t.baseRepo = sharedPeer.baseRepo
			t.baseRepoGen = sharedPeer.baseRepoGen
			t.baseHead = sharedPeer.baseHead
			w.setBase(t, sharedPeer.st.DiffBase)
		} else {
			w.loadBase(t)
		}
	} else {
		if lspEligible(t) {
			if keep && t.lspOpen {
				w.syncTabDocument(t)
			} else {
				w.lspOpenTab(t)
			}
		} else {
			w.lspCloseTab(t)
		}
		w.loadBase(t)
	}
	if keep {
		w.syncPeerAfterLoad(t)
	}
	if !keep && isLog && t.goRange == nil && t.goTo == nil && t.cliLocation[0] <= 0 {
		// The newest entries of a log are at its end.
		n := t.st.Buffer.Len()
		t.st.Select(n, n)
	}
	if t.goRange != nil {
		applyByteRange(t.st, *t.goRange)
		t.goRange = nil
	} else if t.goTo != nil {
		if t.goLen > 0 {
			selectRange(t.st, *t.goTo, t.goLen)
		} else {
			t.st.GoTo(*t.goTo)
		}
		t.goTo, t.goLen = nil, 0
	}
	if line, column := t.cliLocation[0], t.cliLocation[1]; line > 0 {
		t.st.GoTo(caretAtLine(t.st, line, column))
		t.cliLocation = [2]int{}
	}
	notifyManualReload()
}

// caretAtEnd reports whether sels is a single caret at offset n, the end
// of the text.
func caretAtEnd(sels []editor.Selection, n int) bool {
	return len(sels) == 1 && sels[0].Anchor == n && sels[0].Head == n
}

// check compares t's file on disk with the one loaded, as the watch says
// it changed: one changed loads again unless t has unsaved changes, which
// the banner asks about, and one deleted strikes the tab through.
func (w *Workbench) check(t *docTab) {
	if t.path == "" || t.kind == kindLoading || t.kind == kindFailed || t.kind == kindSettings || t.kind == kindSnippets || t.kind == kindDiff || t.kind == kindMerge || t.kind == kindRevision || t.kind == kindSelectionHistory {
		return
	}
	if saving := w.savingTab(t); saving != nil {
		saving.recheck = true
		return
	}
	w.gen++
	t.checkGen = w.gen
	checkGen := t.checkGen
	file, path, stamp, gen, pathGen := t.documentFile(), t.path, t.stamp, t.loadGen, t.pathGen
	go func() {
		state, err := file.Check(stamp)
		w.update(func() {
			if !w.hasTab(t) || t.path != path || t.pathGen != pathGen || t.loadGen != gen || t.checkGen != checkGen || t.stamp != stamp {
				return
			}
			if saving := w.savingTab(t); saving != nil {
				saving.recheck = true
				return
			}
			if err != nil {
				if errors.Is(err, workspace.ErrOutsideWorkspace) {
					w.markDiskConflict(t)
					t.err = err
				}
				return
			}
			switch state {
			case document.Deleted:
				w.markDiskDeleted(t, true)
			case document.Modified:
				preserve := t.dirty() || t.conflict || t.deleted && !t.isPlaybackMedia()
				if t.isPlaybackMedia() {
					t.deleted = false
				} else {
					w.markDiskDeleted(t, false)
				}
				if t.force {
					return
				}
				if preserve {
					w.markDiskConflict(t)
				} else {
					w.load(t, true)
				}
			default:
				if t.deleted && t.isPlaybackMedia() {
					t.deleted = false
					w.load(t, true)
				} else if !t.isPlaybackMedia() {
					w.markDiskDeleted(t, false)
				}
			}
		})
	}()
}

func (w *Workbench) savingTab(t *docTab) *docTab {
	if t.saving {
		return t
	}
	for _, peer := range w.peerTabs(t) {
		if peer.saving {
			return peer
		}
	}
	return nil
}

// saveActive saves the active tab.
func (w *Workbench) saveActive() {
	if t := w.activeTab(); t != nil {
		if d := t.diff; d != nil && d.linked != nil {
			if source := w.diffEditorSource(d); source != nil && source.st.Buffer == d.linked {
				w.save(source)
			}
			return
		}
		// Explicit Save also keeps a clean preview open. Background and
		// bulk saves use save directly, without changing clean previews.
		if t.preview && t.canSaveOriginal() && !t.isUntitled() && !t.needsClosePrompt() {
			t.preview = false
			return
		}
		w.save(t)
	}
}

// saveAll saves every tab with unsaved changes.
func (w *Workbench) saveAll() {
	for _, t := range w.dirtyTabs() {
		w.save(t)
	}
}

// save writes t's text to its file in the background, in the file's
// encoding and line endings, unless a save is under way: over the disk's
// changes only once the user kept theirs, and as a new file once it was
// deleted.
func (w *Workbench) save(t *docTab) {
	w.saveTab(t, false)
}

// saveTab writes t to disk in the background. When forceWrite is true, it
// writes even when the buffer has no pending text edits (for example, after
// choosing "Save with Encoding").
func (w *Workbench) saveTab(t *docTab, forceWrite bool) {
	w.saveTabAfter(t, forceWrite, nil)
}

type saveSource uint8

const (
	saveRequested saveSource = iota
	saveAfterDelay
	saveForceWrite
)

func (w *Workbench) saveTabAfter(t *docTab, forceWrite bool, done func(bool)) {
	source := saveRequested
	if forceWrite {
		source = saveForceWrite
	}
	w.saveTabFrom(t, source, done)
}

func (w *Workbench) saveTabFrom(t *docTab, source saveSource, done func(bool)) {
	if source != saveAfterDelay {
		t.vim.flushVimInsert()
	}
	fail := func() {
		if done != nil {
			done(false)
		}
	}
	if t.kind == kindSnippets {
		if !w.canSaveSnippetsPage() {
			fail()
			return
		}
		w.saveSnippetsPage(done)
		return
	}
	if t.isUntitled() {
		w.saveUntitled(t, false, done)
		return
	}
	if t.lossy {
		w.toast(locales.BannerLossyDecode())
		fail()
		return
	}
	saving := w.savingTab(t)
	if !t.canSaveOriginal() || (t.conflict && !t.deleted) ||
		(saving == nil && source != saveForceWrite && !t.dirty() && !t.deleted && !t.force) {
		fail()
		return
	}
	if w.tree.changingPath(t.path) {
		w.toast(locales.FileOperationBusy())
		fail()
		return
	}
	if saving != nil {
		saving.saveAgain = saving.saveAgain || source == saveForceWrite
		saving.addSaveCallback(done)
		return
	}
	t.saving = true
	t.afterSave = done
	w.formatAndWriteTab(t, source)
}

func (w *Workbench) formatAndWriteTab(t *docTab, source saveSource) {
	before := snapshotReload(t)
	if source == saveRequested && w.set.EditorFormatOnSave && t.dirty() && formatEligible(t) {
		resolution, _ := w.formatResolution(t)
		if !resolution.Off && resolution.Chosen != nil {
			w.startFormat(t, *resolution.Chosen, nil, func() { w.writeAfterFormat(t, before) })
			return
		}
		if resolution.Err != nil {
			w.reportFormatResolutionError(t, resolution, true)
		}
	}
	t.preview = false
	w.writeTab(t, before)
}

func (w *Workbench) writeAfterFormat(t *docTab, before reloadSnapshot) {
	if w.shutDown || !w.isSameDocument(t, before) || t.loadGen != before.loadGen || t.stamp != before.stamp ||
		!t.canSaveOriginal() || t.conflict && !t.deleted || w.tree.changingPath(t.path) {
		w.cancelTabSave(t)
		return
	}
	w.writeTab(t, snapshotReload(t))
}

func (w *Workbench) writeTab(t *docTab, before reloadSnapshot) {
	// The snapshot incorporates any encoding requested while formatting.
	t.saveAgain = false
	result := w.prepareSave(t, before)
	expect := before.stamp
	if t.deleted && before.file.Workspace == nil {
		expect = document.Stamp{}
	}
	o := document.SaveOptions{
		TrimTrailingSpace: w.set.FilesTrimTrailing, FinalNewline: w.set.FilesFinalNewline,
		Force: t.force && !t.deleted, SourceEncoding: t.savedEnc, Recreate: t.deleted,
	}
	go func() {
		result = result.writeFile(before.file, expect, o)
		w.update(func() { w.saved(t, result) })
	}()
}

func (w *Workbench) prepareSave(t *docTab, before reloadSnapshot) saveResult {
	enc, eol := effectiveEncoding(t.enc), t.eol
	if eol == "" {
		eol = w.newEOL()
	}
	return saveResult{before: before, text: t.st.Buffer.String(), enc: enc, eol: eol}
}

type saveResult struct {
	before        reloadSnapshot
	text, written string
	enc           document.Encoding
	eol           document.EOL
	stamp         document.Stamp
	diskState     document.State
	err           error
	verifyErr     error
	destWS        *workspace.Workspace
	destWSGen     uint64
}

func (result saveResult) write(path string, expect document.Stamp, opts document.SaveOptions) saveResult {
	return result.writeFile(document.File{Path: path}, expect, opts)
}

func (result saveResult) writeFile(file document.File, expect document.Stamp, opts document.SaveOptions) saveResult {
	result.stamp, result.err = file.Save(result.text, result.enc, result.eol, expect, opts)
	result.written = document.PrepareText(result.text, opts)
	if result.err == nil {
		result.diskState, result.verifyErr = file.Check(result.stamp)
	}
	return result
}

func (w *Workbench) isSameDocument(t *docTab, before reloadSnapshot) bool {
	return w.hasTab(t) && t.path == before.path && t.pathGen == before.pathGen && t.st == before.st
}

func (w *Workbench) cancelTabSave(t *docTab) {
	done := t.finishSave()
	w.abortClose(t)
	if !w.shutDown && w.hasTab(t) {
		w.check(t)
	}
	if done != nil {
		done(false)
	}
}

func (w *Workbench) saved(t *docTab, result saveResult) {
	before := result.before
	if !w.isSameDocument(t, before) {
		w.cancelTabSave(t)
		return
	}
	if t.recheck && result.err == nil && result.verifyErr == nil && result.diskState == document.Unchanged {
		t.recheck = false
		go func() {
			result.diskState, result.verifyErr = before.file.Check(result.stamp)
			w.update(func() { w.saved(t, result) })
		}()
		return
	}
	again, recheck := t.saveAgain, t.recheck
	done := t.finishSave()
	saved := false
	defer func() {
		if done != nil {
			done(saved)
		}
	}()
	if result.err != nil {
		w.saveFailed(t, result.err)
		if recheck {
			w.check(t)
		}
		return
	}
	w.noteVimSaveCompletion(t, before)
	w.applySavedDocument(t, result)
	if result.verifyErr != nil {
		w.markDiskConflict(t)
		w.saveFailed(t, result.verifyErr)
		return
	}
	switch result.diskState {
	case document.Deleted:
		w.markDiskDeleted(t, true)
	case document.Modified:
		w.markDiskConflict(t)
	default:
		if again && t.dirty() {
			w.saveTabAfter(t, true, done)
			done = nil
		} else {
			saved = !t.dirty()
		}
	}
	w.continueClose()
}

func (w *Workbench) applySavedDocument(t *docTab, result saveResult) {
	t.stamp, t.size = result.stamp, result.stamp.Size
	t.saveErr = nil
	t.deleted, t.conflict, t.force, t.recovered = false, false, false, false
	t.savedMetadata(result.before.metaVer, result.enc, result.eol)
	if t.st.Buffer.Version() == result.before.version {
		if result.written != result.text {
			t.st.Buffer.Edit(textEdit(result.text, result.written))
		}
		t.st.Buffer.MarkSaved()
		t.savedText = nil
	} else {
		t.savedText = &result.written
	}
	w.syncPeerAfterSave(t, result.before.path, result.before.metaVer, result.enc, result.eol, result.stamp)
	if result.diskState == document.Unchanged && result.verifyErr == nil {
		w.lspSaveTab(t, result.written)
	}
	if w.ws != nil && !w.ws.IsRemote() && w.ws.WorkspaceFile() != "" && t.path != "" && sameFolder(t.path, w.ws.WorkspaceFile()) {
		w.reloadWorkspaceFromConfigFile()
	}
}

func (w *Workbench) saveFailed(t *docTab, err error) {
	if errors.Is(err, document.ErrConflict) {
		w.markDiskConflict(t)
	} else {
		t.saveErr = err
		for _, peer := range w.peerTabs(t) {
			peer.saveErr = err
		}
		msg := locales.SaveFailed(t.name(), err.Error())
		w.logf(outputApp, true, msg)
		w.toast(msg)
	}
	w.abortClose(t)
}

// useDisk loads t's file again, dropping the unsaved changes.
func (w *Workbench) useDisk(t *docTab) {
	w.load(t, true)
}

// keepMine keeps t's unsaved changes, which the next save writes over the
// disk's.
func (w *Workbench) keepMine(t *docTab) {
	if w.savingTab(t) != nil {
		return
	}
	t.conflict, t.force = false, true
	for _, peer := range w.peerTabs(t) {
		peer.conflict, peer.force = false, true
	}
}

// configure gives t's editor the settings and the palette as it builds.
func (w *Workbench) configure(t *docTab, p *theme.Palette) {
	st := t.st
	st.Font = w.codeFont()
	st.TabSize, st.Indent = w.indentOf(t)
	st.LineNumbers = editor.LineNumbersOn
	if !w.set.EditorLineNumbers {
		st.LineNumbers = editor.LineNumbersOff
	}
	applyEditorOptions(st, w.set, w.wrap, w.vimStatus(w.vimViewID(t)))
	if !editorSelectionModeIsColumn(w.set.EditorSelectionMode) {
		t.colSel.reset()
	}
	st.Theme = w.editorThemeFor(p, st.Buffer)
	if st.RenderFindBar == nil {
		st.RenderFindBar = func(c *ui.Context, bar ui.Element, f *editor.FindBar) {
			t.findBarSeen = true
			bar.Bind(&t.findBarHandle)
			if !t.findBarWasOpen {
				t.findBarWasOpen = true
				w.cancelVimPromptForTab(t)
				if t.vim != nil {
					t.vim.clearTransientMessage()
				}
				w.pendingFocus = t.findBarHandle
			}
			editor.DefaultFindBar(c, bar, f)
		}
	}
	w.syncEditorDiagBackgrounds(t, p)
}

// codeFont is the editor's font, from the settings.
func (w *Workbench) codeFont() ui.Font {
	family := theme.CodeFont
	if f := strings.TrimSpace(w.set.EditorFontFamily); f != "" {
		family = f + ", " + theme.CodeFont
	}
	size := w.set.EditorFontSize
	if size <= 0 {
		size = theme.FontCode
	}
	return ui.Font{Family: family, Size: size}
}

// indentOf is how t's editor indents: using the tab's explicit status bar
// override first, then the file's detected indent when enabled, else the
// user's settings.
func (w *Workbench) indentOf(t *docTab) (int, editor.IndentStyle) {
	size := w.set.EditorTabSize
	if size <= 0 {
		size = 4
	}
	style := editor.IndentTabs
	if w.set.EditorInsertSpaces {
		style = editor.IndentSpaces
	}
	if t.indentOverride {
		if t.indent.Size > 0 {
			size = t.indent.Size
		}
		if t.indent.Tabs {
			style = editor.IndentTabs
		} else {
			style = editor.IndentSpaces
		}
		return size, style
	}
	if w.set.EditorDetectIndent {
		switch {
		case t.indent.Tabs:
			style = editor.IndentTabs
			if t.indent.Size > 0 {
				size = t.indent.Size
			}
		case t.indent.Size > 0:
			style, size = editor.IndentSpaces, t.indent.Size
		}
	}
	return size, style
}

// MyGo reveals the caret during the first paint and requests a new frame
// when the viewport gets its height. Apply the saved scroll once after that
// reveal, including a saved position at the top of the file.
func (t *docTab) restoreEditorScroll() {
	if !t.hasScroll || t.mdMode == mdModePreview || t.st.ViewportHeight() <= 0 {
		return
	}
	t.st.SetScrollY(float64(t.goScroll))
	t.hasScroll, t.goScroll = false, 0
}

// editorArea renders group 0's editor area.
func (w *Workbench) editorArea(c *ui.Context, p *theme.Palette) {
	w.editorAreaFor(c, p, 0)
}

// editorAreaFor is what editor group gi shows of its active tab: its text, its
// image, or a page telling why it cannot.
func (w *Workbench) editorAreaFor(c *ui.Context, p *theme.Palette, gi int) {
	gs := strconv.Itoa(gi)
	t := w.activeTabIn(gi)
	if t == nil {
		if w.focusGroupPending == gi+1 {
			w.focusGroupPending = 0
		}
		w.welcome(c, p)
		return
	}
	if t.conflict {
		w.conflictBanner(c.Key("banner-conflict-"+gs), p, t, gs)
	}
	w.fileStateBanner(c, p, t, gs)
	if t.recovered {
		banner(c.Key("banner-draft-"+gs), p, icons.Warning, p.Warning, locales.BannerRecoveredDraft(), func() {
			textButton(c.Key("save-draft-as"), p, locales.ActionFileSaveAs(), buttonSmall).
				OnClick(func() { w.saveAs(t) })
		})
	}
	if t.lossy {
		banner(c.Key("banner-lossy-"+gs), p, icons.Warning, p.Warning, locales.BannerLossyDecode(), nil)
	}
	if t.info != infoNone && t.kind == kindText {
		infoBanner(c.Key("banner-info-"+gs), p, t.info)
	}
	switch t.kind {
	case kindLoading:
		ui.Box(c).Grow(1).MinHeight(0)
	case kindRevision:
		w.gitRevisionView(c, p, t)
	case kindSelectionHistory:
		w.selectionHistoryView(c, p, t)
	case kindText:
		w.gitMarkerBanner(c, p, t)
		w.configure(t, p)
		w.syncColumnDrag(t)
		if t.preview && t.dirty() {
			t.preview = false
		}
		if !isPreviewTab(t) {
			t.mdMode = mdModeEdit
		}
		switch t.mdMode {
		case mdModeSplit:
			if isSVGTab(t) {
				w.svgSplitView(c, p, t)
			} else if isCSVTab(t) {
				w.csvSplitView(c, p, t)
			} else {
				w.markdownSplitView(c, p, t)
			}
			if w.focusGroupPending == gi+1 {
				w.focusGroupPending = 0
				w.focusControl(c, &t.editorHandle)
			}
		case mdModePreview:
			t.focusEditor = false
			t.findBarWasOpen = false
			if isSVGTab(t) {
				w.svgPreviewPane(c, p, t, true)
			} else if isCSVTab(t) {
				w.csvPreviewPane(c, p, t)
			} else {
				w.markdownPreviewPane(c, p, t, true)
			}
		default:
			w.codeEditorView(c, p, t, "editor-"+strconv.Itoa(t.id))
			if w.focusGroupPending == gi+1 {
				w.focusGroupPending = 0
				w.focusControl(c, &t.editorHandle)
			}
		}
		w.syncTabDocument(t)
		w.syncSemanticTokens(t)
		t.restoreEditorScroll()
	case kindImage:
		w.imagePreview(c, p, t)
	case kindVideo:
		w.videoPreview(c, p, t)
	case kindAudio:
		w.audioPreview(c, p, t)
	case kindBinary:
		notice(c, p, icons.Binary, locales.NoticeBinaryTitle(), locales.NoticeBinaryHint(), func() {
			w.openExternally(c, p, t)
		})
	case kindTooLarge:
		notice(c, p, icons.TooLarge, locales.NoticeTooLargeTitle(), locales.NoticeTooLargeHint(), func() {
			w.openExternally(c, p, t)
		})
	case kindFailed:
		w.fileReadNotice(c, p, t, gs)
	case kindSettings:
		w.settingsViewFor(c, p, t)
	case kindSnippets:
		w.snippetsPageView(c, p, t)
	case kindDiff:
		w.diffArea(c, p, t)
	case kindMerge:
		w.gitMergeView(c, p, t)
	}
	if w.focusGroupPending == gi+1 && t.kind != kindLoading && !(t.kind == kindRevision && t.st == nil && t.err == nil && t.info == infoNone) {
		w.focusGroupPending = 0
	}
}

func (w *Workbench) fileReadNotice(c *ui.Context, p *theme.Palette, t *docTab, gs string) {
	notice(c, p, icons.Warning, locales.NoticeFailedTitle(), readFailureHint(t.err), func() {
		textButton(c.Key("notice-retry-"+gs), p, locales.ActionRetry(), buttonNormal).
			OnClick(func() { w.load(t, false) })
	})
}

func readFailureHint(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return locales.FileReadPermission()
	case errors.Is(err, fs.ErrNotExist):
		return locales.FileReadMissing()
	default:
		return locales.FileReadHint()
	}
}

func saveFailureHint(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return locales.SavePermissionHint()
	}
	return locales.SaveRetryHint()
}

func (w *Workbench) fileStateBanner(c *ui.Context, p *theme.Palette, t *docTab, gs string) {
	switch {
	case t.saveErr != nil && !t.conflict:
		banner(c.Key("banner-save-"+gs), p, icons.Warning, p.Deleted, saveFailureHint(t.saveErr), func() {
			setButtonDisabled(textButton(c.Key("retry-save"), p, locales.ActionRetry(), buttonSmall), t.saving).
				OnClick(func() { w.saveTab(t, true) })
		})
	case t.deleted:
		banner(c.Key("banner-deleted-"+gs), p, icons.Warning, p.Warning, locales.BannerDeletedOnDisk(), func() {
			if t.canSaveOriginal() {
				setButtonDisabled(textButton(c.Key("recreate"), p, locales.ActionRecreateFile(), buttonSmall), t.saving).
					OnClick(func() { w.save(t) })
			} else {
				textButton(c.Key("close-deleted"), p, locales.ActionCloseTab(), buttonSmall).
					OnClick(func() { w.askClose([]int{t.id}, nil) })
			}
		})
	case t.err != nil && t.kind != kindFailed:
		banner(c.Key("banner-read-"+gs), p, icons.Warning, p.Deleted, readFailureHint(t.err), func() {
			textButton(c.Key("retry-load"), p, locales.ActionRetry(), buttonSmall).
				OnClick(func() { w.load(t, true) })
		})
	}
}

// openExternally is a page's button opening the file in the app the
// system gives it.
func (w *Workbench) openExternally(c *ui.Context, p *theme.Palette, t *docTab) {
	file, name, stamp := t.documentFile(), t.name(), t.stamp
	textButton(c.Key("notice-open-"+strconv.Itoa(t.id)), p, locales.ActionOpenExternally(), buttonNormal).OnClick(func() {
		go func() {
			if err := openDocumentExternally(file, stamp); err != nil {
				w.update(func() {
					msg := locales.FileReadError(name, err.Error())
					w.logf(outputApp, true, msg)
					w.toast(msg)
				})
			}
		}()
	})
}

// imagePreview shows an image in the middle of the editor, as large as
// fits, with its size in pixels; one MyGo cannot decode offers to open
// it in another app.
func (w *Workbench) imagePreview(c *ui.Context, p *theme.Palette, t *docTab) {
	if t.img == nil && t.media.animation == nil {
		notice(c, p, icons.Image, locales.NoticeImageTitle(), locales.NoticeImageHint(), func() {
			w.openExternally(c, p, t)
		})
		return
	}
	iw, ih := t.imgW, t.imgH
	if iw <= 0 || ih <= 0 {
		fw, fh := ui.ImageSize(t.img)
		iw, ih = int(fw), int(fh)
	}
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Gap(theme.Space12).Padding(theme.Space24).Clip().
		Children(func() {
			w.imageSurface(c, p, t)
			switch {
			case t.media.animation != nil:
				ui.Row(c).Justify(ui.Center).Gap(theme.Space6).Children(func() {
					mediaPlayButton(c.Key("animation-play"), t.media.animation)
					ui.Text(c, locales.ImageSize(iw, ih)).FontSize(theme.FontSmall).TextColor(p.Text3)
				})
			case t.img != nil:
				ui.Text(c, locales.ImageSize(iw, ih)).FontSize(theme.FontSmall).TextColor(p.Text3).
					TextAlign(ui.Center)
			}
		})
}

// notice is a page in place of the editor: an icon, what happened, and
// what to do, with actions under them.
func notice(c *ui.Context, p *theme.Palette, icon *ui.SVG, title, hint string, actions func()) {
	ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space6).Padding(theme.Space24).Clip().Children(func() {
		ui.Icon(c, icon).FontSize(theme.EmptyIconSize).TextColor(p.Text3).Margin(0, 0, theme.Space4, 0)
		ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text2).
			TextAlign(ui.Center)
		if hint != "" {
			ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center).
				MaxWidth(theme.WelcomeWidth)
		}
		if actions != nil {
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space10, 0, 0, 0).Children(actions)
		}
	})
}

// conflictBanner asks what to do with a file changed on disk while it has
// unsaved changes, under the path bar.
func (w *Workbench) conflictBanner(c *ui.Context, p *theme.Palette, t *docTab, gs string) {
	banner(c, p, icons.Warning, p.Warning, locales.BannerChangedOnDisk(), func() {
		textButton(c.Key("banner-compare-"+gs), p, locales.ActionCompare(), buttonSmall).
			OnClick(func() { w.openDiff(diffDisk, t.path, 0) })
		textButton(c.Key("banner-use-disk-"+gs), p, locales.ActionUseDisk(), buttonSmall).
			OnClick(func() { w.askUseDisk(t) })
		textButton(c.Key("banner-keep-mine-"+gs), p, locales.ActionKeepMine(), buttonSmallPrimary).
			OnClick(func() { w.keepMine(t) })
	})
}

func (w *Workbench) askUseDisk(t *docTab) {
	path := t.path
	w.ask = &askRequest{
		title: locales.ConfirmUseDisk(t.name()), body: locales.ConfirmReopenEncodingBody(),
		confirm: locales.ActionUseDisk(), danger: true, open: true,
		do: func() {
			if w.hasTab(t) && t.path == path && t.conflict {
				w.useDisk(t)
			}
		},
	}
}

// infoBanner tells how a text file opened, under the path bar.
func infoBanner(c *ui.Context, p *theme.Palette, info tabInfo) {
	var msg string
	switch info {
	case infoLongLine:
		msg = locales.BannerLongLine()
	case infoLarge:
		msg = locales.BannerLarge()
	case infoNoHighlight:
		msg = locales.BannerNoHighlight()
	case infoReadOnly:
		msg = locales.BannerReadOnly()
	case infoLibrary:
		msg = locales.BannerLibrary()
	}
	banner(c, p, icons.Info, p.Text3, msg, nil)
}

func banner(c *ui.Context, p *theme.Palette, icon *ui.SVG, iconColor ui.Color, msg string, actions func()) {
	ui.Row(c).Height(theme.BannerHeight).Shrink(0).Padding(0, theme.Space8, 0, theme.Space14).Gap(theme.Space8).
		Background(p.InsetChrome()).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Role(ui.RoleAlert).
		Children(func() {
			ui.Icon(c, icon).FontSize(theme.IconSize).TextColor(iconColor)
			ui.Text(c, msg).FontSize(theme.FontUI).TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			if actions != nil {
				ui.Row(c).Gap(theme.Space6).Children(actions)
			}
		})
}

// pathBar renders group 0's path bar.
func (w *Workbench) pathBar(c *ui.Context, p *theme.Palette) {
	w.pathBarFor(c, p, 0)
}

// pathBarFor is the path of editor group gi's active tab file, relative to the
// folder, whose parts reveal themselves in the tree, with the editor's tools at
// its end.
func (w *Workbench) pathBarFor(c *ui.Context, p *theme.Palette, gi int) {
	gs := strconv.Itoa(gi)
	t := w.activeTabIn(gi)
	ui.Row(c).Height(theme.PathBarHeight).Shrink(0).Padding(0, theme.Space8, 0, theme.Space14).Gap(theme.Space3).
		Background(p.CanvasFill()).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).FontSize(theme.FontSmall).TextColor(p.Text3).
		Role(ui.RoleNavigation).Label(locales.PathBar()).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space3).Clip().Children(func() {
			w.crumbsFor(c, p, t, gs)
		})
		if t != nil && t.kind == kindSettings {
			w.closeMarkdownWidthPopover(gi)
			w.settingsBarTools(c, p)
			return
		}
		text := t != nil && t.kind == kindText
		if isPreviewTab(t) {
			tab := t
			IconButton{Icon: icons.SplitEditor, Label: locales.ActionMarkdownSplit(), On: tab.mdMode == mdModeSplit}.
				Build(c.Key("md-split-btn-" + gs)).OnClick(func() {
				w.setActiveGroup(gi)
				w.toggleMarkdownSplit(tab)
			})
			previewIcon, previewLabel := icons.Preview, locales.ActionMarkdownPreview()
			if tab.mdMode == mdModePreview {
				previewIcon, previewLabel = icons.Code, locales.ActionMarkdownEdit()
			}
			IconButton{Icon: previewIcon, Label: previewLabel, On: tab.mdMode == mdModePreview}.
				Build(c.Key("md-preview-btn-" + gs)).OnClick(func() {
				w.setActiveGroup(gi)
				w.toggleMarkdownPreview(tab)
			})
			if tab.mdMode == mdModePreview && isMarkdownTab(tab) {
				w.markdownWidthButton(c, p, gi)
			} else {
				w.closeMarkdownWidthPopover(gi)
			}
			separator(c, p)
		} else {
			w.closeMarkdownWidthPopover(gi)
		}
		if isPythonTab(t) {
			tab := t
			IconButton{
				Icon:     icons.Play,
				Label:    locales.ActionPythonRunFile(),
				Tooltip:  w.pythonRunTooltip(),
				Keys:     w.shortcut(actionPythonRunFile),
				Disabled: w.pythonRunDisabled(tab),
			}.Build(c.Key("python-run-btn-" + gs)).OnClick(func() {
				w.setActiveGroup(gi)
				w.runPythonTab(tab)
			})
			separator(c, p)
		}
		editorVisible := text && t.mdMode != mdModePreview
		IconButton{Icon: icons.Search, Label: locales.ActionFind(), Keys: w.shortcut("editor.find"), Disabled: !editorVisible}.
			Build(c.Key("editor-find-" + gs)).OnClick(func() {
			w.setActiveGroup(gi)
			if tab := w.activeTabIn(gi); tab != nil && tab.st != nil {
				w.runEditorCommand(tab, editor.Find)
			}
		})
		IconButton{Icon: icons.WordWrap, Label: locales.ActionWordWrap(), On: w.wrap, Disabled: !editorVisible}.
			Build(c.Key("editor-wrap-" + gs)).OnClick(func() {
			w.setActiveGroup(gi)
			w.wrap = !w.wrap
		})
		IconButton{Icon: icons.ListTree, Label: locales.ActionViewStructure(), Keys: w.shortcut("view.structure"), On: *w.structureOpenFor(t)}.
			Build(c.Key("editor-structure-" + gs)).OnClick(func() {
			w.setActiveGroup(gi)
			w.toggleStructure()
		})
		canReload := w.canReloadTab(t)
		IconButton{Icon: icons.Refresh, Label: locales.ActionReloadFile(), Keys: w.shortcut(actionFileReload), Disabled: !canReload}.
			Build(c.Key("editor-reload-" + gs)).OnClick(func() {
			w.setActiveGroup(gi)
			if tab := w.activeTabIn(gi); tab != nil {
				w.requestReloadTab(tab)
			}
		})
		hasFileMenu := t != nil && (t.file() != "" || t.kind == kindRevision) && t.kind != kindMerge
		more := IconButton{Icon: icons.More, Label: locales.ActionMore(), Disabled: !hasFileMenu}.
			Build(c.Key("editor-tools-" + gs))
		if hasFileMenu {
			tab := t
			w.popupMenu(c, p, more, popupMenuOptions{
				ID:        "editor-more-" + gs,
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
			}, func() []menuEntry { return w.fileMenuEntries(tab) })
		}
	})
}

// crumbsFor renders the parts of the path bar for group gs: the folder, the
// folders down to the file, and the file.
func (w *Workbench) crumbsFor(c *ui.Context, p *theme.Palette, t *docTab, gs string) {
	if t == nil {
		if name := w.projectName(); name != "" {
			ui.Text(c, name).TextColor(p.Text2).SingleLine()
			ui.Icon(c, icons.ChevronRight).FontSize(theme.PathIconSize)
		}
		ui.Text(c, locales.TabWelcome()).TextColor(p.Text).SingleLine()
		return
	}
	style := w.pathStyle()
	var parts []string
	base := ""
	if file := t.file(); w.ws != nil && file != "" {
		if folder, rel, ok := w.ws.RelPath(file); ok {
			base = folder.Root
			rootLabel := folder.Name
			if !w.ws.IsMultiRoot() {
				rootLabel = w.projectName()
			}
			if rel == "." || rel == "" {
				parts = []string{rootLabel}
			} else {
				parts = append([]string{rootLabel}, strings.Split(rel, "/")...)
			}
		}
	}
	if len(parts) == 0 && t.access == libraryDocument && t.path != "" {
		// The folder of a library file names its package and version,
		// as in ~/go/pkg/mod/golang.org/x/text@v0.43.0/cases.
		dir := style.Dir(t.path)
		if !t.isRemoteTab() {
			dir = tildePath(dir, w.opts.HomeDir)
		}
		parts = []string{dir, t.name()}
	}
	if len(parts) == 0 {
		parts = []string{t.name()}
	}
	for i, part := range parts {
		if i > 0 {
			ui.Icon(c, icons.ChevronRight).FontSize(theme.PathIconSize).Shrink(0)
		}
		last := i == len(parts)-1
		path := base
		if base != "" {
			path = style.Join(append([]string{base}, parts[1:i+1]...)...)
		}
		b := ui.ButtonBase(c.Key("crumb-"+gs+"-"+strconv.Itoa(i))).Padding(0, theme.Space3).Radius(theme.RadiusS).
			MinWidth(0).Shrink(1).Label(part)
		setButtonDisabled(b, base == "").DimDisabled(false)
		if b.Hovered() {
			b.Background(p.Hover)
		}
		color := p.Text2
		if last {
			color = p.Text
		}
		b.Children(func() { ui.Text(c, part).TextColor(color).SingleLine().MinWidth(0) })
		if b.Clicked() && base != "" {
			if i == 0 {
				w.showView(viewFiles)
				if w.ws != nil && w.ws.IsMultiRoot() {
					w.tree.state.Open.Add(base)
					w.tree.reveal = base
					w.tree.revealExtra = nil
				}
			} else {
				w.revealPath(path)
			}
		}
	}
}

// fileMenuEntries builds the menu of the path bar's More button, for t's file.
func (w *Workbench) fileMenuEntries(t *docTab) []menuEntry {
	if t.revision != nil {
		return []menuEntry{w.annotateEntry(t)}
	}
	file := t.file()
	remoteTab := t.isRemoteTab()
	copyLabel := locales.ActionCopyPath()
	if remoteTab {
		copyLabel = locales.ActionCopyRemotePath()
	}
	entries := []menuEntry{
		w.annotateEntry(t),
	}
	if w.canReloadTab(t) {
		entries = append(entries, menuEntry{
			Icon:     icons.Refresh,
			Label:    actionName(actionFileReload),
			Shortcut: w.shortcut(actionFileReload).Text,
			Do:       func() { w.requestReloadTab(t) },
		})
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:     icons.Focus,
			Label:    locales.ActionRevealInFiles(),
			Disabled: w.ws == nil || !w.ws.Contains(file),
			Do:       func() { w.revealPath(file) },
		},
	)
	if !remoteTab {
		entries = append(entries, menuEntry{
			Icon:  icons.FolderOpen,
			Label: w.revealLabel(),
			Do:    func() { mygo.Shell.ShowItemInFolder(file) },
		})
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:  icons.Copy,
			Label: copyLabel,
			Do:    func() { w.services.WriteClipboard(file) },
		},
		menuEntry{
			Icon:  icons.Copy,
			Label: locales.ActionCopyRelativePath(),
			Do:    func() { w.services.WriteClipboard(w.relPath(file)) },
		},
	)
	return entries
}

// openSettings opens settings.json in a tab, writing the settings there
// first when it is not there yet.
func (w *Workbench) openSettings() {
	if w.opts.UserData == "" {
		return
	}
	path := w.settingsPath()
	if t := w.tabFor(path); t != nil {
		w.activate(t.id, true)
		return
	}
	if w.ws == nil && !w.ensureStandaloneDrafts(w.openSettings, nil) {
		return
	}
	s := w.set
	go func() {
		if _, err := document.Stat(path); errors.Is(err, fs.ErrNotExist) {
			_ = settings.Save(path, s)
		}
		w.updateLive(func() {
			w.watchSettings()
			w.openExternalFile(path, false)
		})
	}()
}

// textEdit is the edit turning old into new: the bytes between what they
// begin and end with alike, so that the carets outside it stay put.
func textEdit(old, new string) editor.Edit {
	start := 0
	for start < len(old) && start < len(new) && old[start] == new[start] {
		start++
	}
	for start > 0 && (start < len(old) && !utf8.RuneStart(old[start]) || start < len(new) && !utf8.RuneStart(new[start])) {
		start--
	}
	end := 0
	for end < len(old)-start && end < len(new)-start && old[len(old)-1-end] == new[len(new)-1-end] {
		end++
	}
	for end > 0 && !utf8.RuneStart(old[len(old)-end]) {
		end--
	}
	return editor.Edit{Start: start, End: len(old) - end, Text: new[start : len(new)-end]}
}
