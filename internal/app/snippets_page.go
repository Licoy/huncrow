package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionSnippetsManage = "snippets.manage"
	snippetsPagePath     = "\x00snippets"
)

type snippetLevelFilter = int

const (
	snippetFilterAll snippetLevelFilter = iota
	snippetFilterUser
	snippetFilterProject
	snippetFilterBuiltin
)

type snippetFormMode int

const (
	snippetFormEmpty snippetFormMode = iota
	snippetFormEdit
	snippetFormNew
)

type snippetTarget struct {
	level snippets.Level
	file  string
	name  string
}

type snippetPageRow struct {
	key        string
	trigger    string
	name       string
	levelLabel string
	snippet    snippets.Snippet
}

type snippetFormValidation struct {
	nameErr   string
	prefixErr string
	levelErr  string
	bodyErr   string
}

func (v snippetFormValidation) valid() bool {
	return v.nameErr == "" && v.prefixErr == "" && v.levelErr == "" && v.bodyErr == ""
}

type snippetUnsavedPrompt struct {
	open      bool
	sessionID uint64
	next      func()
}

type snippetConflictState struct {
	open      bool
	isDelete  bool
	sessionID uint64
	original  snippets.Snippet
}

type snippetFormDraftSnapshot struct {
	sessionID   uint64
	draftRev    uint64
	bodyVersion uint64
	name        string
	prefixes    []string
	prefixInput string
	level       snippets.Level
	languages   []string
	description string
	body        string
}

type pendingSnippetSelect struct {
	target    snippetTarget
	sessionID uint64
	snapshot  *snippetFormDraftSnapshot
}

type pendingDeleteSelect struct {
	sessionID uint64
}

type snippetPreviewCache struct {
	valid         bool
	bodyBuf       *editor.Buffer
	bodyVer       uint64
	langKey       string
	wsRoot        string
	filePath      string
	refBuf        *editor.Buffer
	refBufVer     uint64
	refLang       *editor.Language
	refAnchor     int
	refHead       int
	usesClipboard bool
	text          string
	syntaxErr     error
}

// snippetFormState holds the shared draft state for the snippets management page.
// Per-view handles, list state, and editor view states live on snippetsViewState
// so split views can render simultaneously without sharing control bindings.
type snippetFormState struct {
	mode          snippetFormMode
	original      *snippets.Snippet
	sourceMissing bool
	duplicated    bool
	sessionID     uint64
	draftRev      uint64
	name          string
	prefixes      []string
	prefixInput   string
	level         snippets.Level
	levelSeg      int
	languages     []string
	description   string
	bodyBuf       *editor.Buffer
	bodyState     *editor.State // default/headless editor state backed by bodyBuf
	bodyResetGen  uint64
	bodyLangID    string
	attempted     bool
	nameTouched   bool
	prefixTouched bool

	rawBodyBuf   *editor.Buffer
	rawBodyVer   uint64
	rawBody      string
	rawBodyValid bool

	syntaxErrBuf   *editor.Buffer
	syntaxErrVer   uint64
	syntaxErr      error
	syntaxErrValid bool

	nameExistsErr   string
	nameExistsName  string
	nameExistsLevel snippets.Level
	nameExistsLangs []string
	nameExistsFile  string
}

// snippetsViewState holds per-tab UI control identity and view state so multiple
// split groups showing kindSnippets never bind the same Handle, ListState, or
// editor.State in one build pass.
type snippetsViewState struct {
	rootHandle   ui.Handle
	searchHandle ui.Handle
	listHandle   ui.Handle
	list         ui.ListState

	nameHandle   ui.Handle
	prefixHandle ui.Handle
	descHandle   ui.Handle
	bodyHandle   ui.Handle
	bodyState    *editor.State
	bodyResetGen uint64

	scrollGen        uint64
	narrowShowForm   bool
	focusNamePending bool
	focusBodyPending bool
}

type snippetsPageState struct {
	query            string
	levelFilter      snippetLevelFilter
	langFilter       string
	langFilterSearch string
	langPickerSearch string
	varSearch        string
	problemsExpanded bool

	selectedKey       string
	scrollSelectedKey string
	scrollSelectedGen uint64
	previewTab        *docTab
	preview           snippetPreviewCache
	form              snippetFormState

	opGen             uint64
	opCancel          context.CancelFunc
	saving            bool
	pendingSelect     *pendingSnippetSelect
	reloadSelect      *pendingSnippetSelect
	selectAfterDelete *pendingDeleteSelect

	unsaved  *snippetUnsavedPrompt
	conflict *snippetConflictState
	importer *snippetImportDialog
}

func (pg *snippetsPageState) hasModalDialog() bool {
	return (pg.unsaved != nil && pg.unsaved.open) || (pg.conflict != nil && pg.conflict.open) || pg.importer != nil
}

func (pg *snippetsPageState) dirty() bool {
	return pg.form.dirty()
}

func (pg *snippetsPageState) setScrollSelected(key string) {
	pg.scrollSelectedKey = key
	pg.scrollSelectedGen++
}

func bufferRawText(b *editor.Buffer) string {
	if b == nil {
		return ""
	}
	var sb strings.Builder
	_, _ = b.WriteTo(&sb)
	return sb.String()
}

func (f *snippetFormState) ensureBodyBuf() *editor.Buffer {
	if f.bodyBuf == nil {
		if f.bodyState != nil && f.bodyState.Buffer != nil {
			f.bodyBuf = f.bodyState.Buffer
		} else {
			f.bodyBuf = editor.NewBuffer("")
		}
	}
	return f.bodyBuf
}

func (f *snippetFormState) ensureBodyState(onInput func(ui.InputEvent) bool) *editor.State {
	buf := f.ensureBodyBuf()
	if f.bodyState == nil {
		f.bodyState = &editor.State{
			Buffer: buf,
			Label:  locales.SnippetsFieldBody(),
		}
	} else if f.bodyState.Buffer != buf {
		f.bodyState.Buffer = buf
	}
	if onInput != nil {
		f.bodyState.OnInput = onInput
	}
	return f.bodyState
}

func (v *snippetsViewState) ensureBodyState(f *snippetFormState, onInput func(ui.InputEvent) bool) *editor.State {
	buf := f.ensureBodyBuf()
	if v.bodyState == nil {
		v.bodyState = &editor.State{
			Buffer: buf,
			Label:  locales.SnippetsFieldBody(),
		}
		v.bodyResetGen = f.bodyResetGen
	} else if v.bodyState.Buffer != buf {
		v.bodyState.Buffer = buf
		v.bodyResetGen = f.bodyResetGen
	}
	if v.bodyResetGen != f.bodyResetGen {
		v.bodyState.Select(0, 0)
		v.bodyState.SetScrollY(0)
		v.bodyResetGen = f.bodyResetGen
	}
	if onInput != nil {
		v.bodyState.OnInput = onInput
	}
	return v.bodyState
}

func (f *snippetFormState) bodyVersion() uint64 {
	if f.bodyBuf != nil {
		return f.bodyBuf.Version()
	}
	if f.bodyState != nil && f.bodyState.Buffer != nil {
		return f.bodyState.Buffer.Version()
	}
	return 0
}

func (f *snippetFormState) bodyText() string {
	if f.bodyBuf == nil {
		if f.bodyState != nil && f.bodyState.Buffer != nil {
			f.bodyBuf = f.bodyState.Buffer
		} else {
			return ""
		}
	}
	ver := f.bodyBuf.Version()
	if f.rawBodyValid && f.rawBodyBuf == f.bodyBuf && f.rawBodyVer == ver {
		return f.rawBody
	}
	raw := bufferRawText(f.bodyBuf)
	f.rawBodyBuf = f.bodyBuf
	f.rawBodyVer = ver
	f.rawBody = raw
	f.rawBodyValid = true
	return raw
}

func (f *snippetFormState) bodySyntaxErr() error {
	if f.bodyBuf == nil {
		if f.bodyState != nil && f.bodyState.Buffer != nil {
			f.bodyBuf = f.bodyState.Buffer
		} else {
			return nil
		}
	}
	ver := f.bodyBuf.Version()
	if f.syntaxErrValid && f.syntaxErrBuf == f.bodyBuf && f.syntaxErrVer == ver {
		return f.syntaxErr
	}
	err := snippets.Validate(f.bodyText())
	f.syntaxErrBuf = f.bodyBuf
	f.syntaxErrVer = ver
	f.syntaxErr = err
	f.syntaxErrValid = true
	return err
}

func (f *snippetFormState) setBodyText(text string) {
	buf := f.ensureBodyBuf()
	buf.Reset(text)
	f.rawBodyValid = false
	f.syntaxErrValid = false
	f.bodyResetGen++
	st := f.ensureBodyState(nil)
	st.Select(0, 0)
	st.SetScrollY(0)
	f.syncBodyLanguage()
}

func (f *snippetFormState) syncBodyLanguage() {
	if f.bodyBuf == nil {
		return
	}
	lang, langID := firstEditorLanguage(f.languages)
	if f.bodyLangID != langID || (lang == nil) != (f.bodyBuf.Language() == nil) {
		f.bodyLangID = langID
		f.bodyBuf.SetLanguage(lang)
	}
}

func (f *snippetFormState) isBuiltin() bool {
	return f.mode == snippetFormEdit && f.original != nil && f.original.Level == snippets.LevelBuiltin
}

func snippetLevelToSeg(level snippets.Level) int {
	if level == snippets.LevelProject {
		return 1
	}
	return 0
}

func (f *snippetFormState) setLevel(level snippets.Level) {
	if f.level != level {
		f.draftRev++
	}
	f.level = level
	f.levelSeg = snippetLevelToSeg(level)
}

func (f *snippetFormState) clear() {
	f.sessionID++
	f.draftRev++
	f.mode = snippetFormEmpty
	f.original = nil
	f.sourceMissing = false
	f.duplicated = false
	f.name = ""
	f.prefixes = nil
	f.prefixInput = ""
	f.level = snippets.LevelUser
	f.levelSeg = snippetLevelToSeg(snippets.LevelUser)
	f.languages = nil
	f.description = ""
	f.attempted = false
	f.nameTouched = false
	f.prefixTouched = false
	f.clearNameExistsErr()
	f.setBodyText("")
}

func (f *snippetFormState) loadSnippet(s snippets.Snippet) {
	orig := cloneSnippet(s)
	f.sessionID++
	f.draftRev++
	f.mode = snippetFormEdit
	f.original = &orig
	f.sourceMissing = false
	f.duplicated = false
	f.name = orig.Name
	f.prefixes = slices.Clone(orig.Prefixes)
	f.prefixInput = ""
	f.level = orig.Level
	f.levelSeg = snippetLevelToSeg(orig.Level)
	f.languages = slices.Clone(orig.Languages)
	f.description = orig.Description
	f.attempted = false
	f.nameTouched = false
	f.prefixTouched = false
	f.clearNameExistsErr()
	f.setBodyText(orig.Body)
}

func sameSnippetIdentity(a, b snippets.Snippet) bool {
	if a.Level != b.Level {
		return false
	}
	if a.Level == snippets.LevelBuiltin {
		return snippetItemKey(a) == snippetItemKey(b)
	}
	return a.Name == b.Name && a.File != "" && b.File != "" && filepath.Clean(a.File) == filepath.Clean(b.File)
}

// refreshCleanSnippet refreshes a clean edit form from a reloaded snapshot of
// the same snippet. When the body text is unchanged, it updates metadata and
// the saved baseline in place without calling Buffer.Reset, preserving undo
// history as well as each split view's caret and scroll position.
func (f *snippetFormState) refreshCleanSnippet(s snippets.Snippet) {
	if f.mode != snippetFormEdit || f.original == nil || !sameSnippetIdentity(*f.original, s) {
		f.loadSnippet(s)
		return
	}
	if f.bodyBuf == nil || f.bodyText() != s.Body {
		f.loadSnippet(s)
		return
	}
	orig := cloneSnippet(s)
	metaChanged := f.original.Name != orig.Name ||
		!slices.Equal(f.original.Prefixes, orig.Prefixes) ||
		f.original.Level != orig.Level ||
		!slices.Equal(f.original.Languages, orig.Languages) ||
		f.original.Description != orig.Description ||
		f.original.File != orig.File ||
		f.name != orig.Name ||
		f.prefixInput != "" ||
		!slices.Equal(f.prefixes, orig.Prefixes) ||
		f.level != orig.Level ||
		!slices.Equal(f.languages, orig.Languages) ||
		f.description != orig.Description ||
		f.sourceMissing
	f.original = &orig
	f.sourceMissing = false
	f.duplicated = false
	f.name = orig.Name
	f.prefixes = slices.Clone(orig.Prefixes)
	f.prefixInput = ""
	f.level = orig.Level
	f.levelSeg = snippetLevelToSeg(orig.Level)
	f.languages = slices.Clone(orig.Languages)
	f.description = orig.Description
	f.attempted = false
	f.nameTouched = false
	f.prefixTouched = false
	f.clearNameExistsErr()
	if metaChanged {
		f.draftRev++
	}
	f.syncBodyLanguage()
	f.bodyBuf.MarkSaved()
}

func (f *snippetFormState) startNew(level snippets.Level) {
	if level != snippets.LevelProject {
		level = snippets.LevelUser
	}
	f.sessionID++
	f.draftRev++
	f.mode = snippetFormNew
	f.original = nil
	f.sourceMissing = false
	f.duplicated = false
	f.name = ""
	f.prefixes = nil
	f.prefixInput = ""
	f.level = level
	f.levelSeg = snippetLevelToSeg(level)
	f.languages = nil
	f.description = ""
	f.attempted = false
	f.nameTouched = false
	f.prefixTouched = false
	f.clearNameExistsErr()
	f.setBodyText("")
}

func (f *snippetFormState) startDuplicate(src snippets.Snippet, level snippets.Level, addSuffix bool) {
	if level != snippets.LevelProject {
		level = snippets.LevelUser
	}
	name := src.Name
	if addSuffix {
		name = appendCopySuffix(name)
	}
	f.sessionID++
	f.draftRev++
	f.mode = snippetFormNew
	f.original = nil
	f.sourceMissing = false
	f.duplicated = true
	f.name = name
	f.prefixes = slices.Clone(src.Prefixes)
	f.prefixInput = ""
	f.level = level
	f.levelSeg = snippetLevelToSeg(level)
	f.languages = slices.Clone(src.Languages)
	f.description = src.Description
	f.attempted = false
	f.nameTouched = false
	f.prefixTouched = false
	f.clearNameExistsErr()
	f.setBodyText(src.Body)
}

func (f *snippetFormState) revert() {
	if f.mode == snippetFormEdit && f.original != nil {
		f.loadSnippet(*f.original)
		return
	}
	if f.mode == snippetFormNew {
		level := f.level
		f.startNew(level)
	}
}

func (f *snippetFormState) draftSnapshot() snippetFormDraftSnapshot {
	return snippetFormDraftSnapshot{
		sessionID:   f.sessionID,
		draftRev:    f.draftRev,
		bodyVersion: f.bodyVersion(),
		name:        f.name,
		prefixes:    slices.Clone(f.prefixes),
		prefixInput: f.prefixInput,
		level:       f.level,
		languages:   slices.Clone(f.languages),
		description: f.description,
		body:        f.bodyText(),
	}
}

func (f *snippetFormState) matchesDraftSnapshot(snap snippetFormDraftSnapshot) bool {
	if f.sessionID != snap.sessionID {
		return false
	}
	if f.draftRev != snap.draftRev || f.bodyVersion() != snap.bodyVersion {
		return false
	}
	return f.name == snap.name &&
		f.prefixInput == snap.prefixInput &&
		slices.Equal(f.prefixes, snap.prefixes) &&
		f.level == snap.level &&
		slices.Equal(f.languages, snap.languages) &&
		f.description == snap.description &&
		f.bodyText() == snap.body
}

// applySavedBaseline updates the form's saved baseline after an async Save
// succeeds. When unchanged is true, canonicalized fields (such as trimmed name
// and normalized languages) are synchronized without resetting sessionID; when
// unchanged is false, user edits typed while the save was in flight are
// preserved intact on top of the updated disk baseline.
func (f *snippetFormState) applySavedBaseline(saved snippets.Snippet, unchanged bool) {
	orig := cloneSnippet(saved)
	f.mode = snippetFormEdit
	f.original = &orig
	f.sourceMissing = false
	f.duplicated = false
	f.draftRev++
	f.clearNameExistsErr()
	if !unchanged {
		return
	}
	f.name = orig.Name
	f.prefixes = slices.Clone(orig.Prefixes)
	f.prefixInput = ""
	f.level = orig.Level
	f.levelSeg = snippetLevelToSeg(orig.Level)
	f.languages = slices.Clone(orig.Languages)
	f.description = orig.Description
	f.attempted = false
	f.nameTouched = false
	f.prefixTouched = false
	f.syncBodyLanguage()
	if f.bodyBuf != nil {
		if f.bodyText() != orig.Body {
			f.setBodyText(orig.Body)
		} else {
			f.bodyBuf.MarkSaved()
		}
	}
}

func (f *snippetFormState) clearNameExistsErr() {
	f.nameExistsErr = ""
	f.nameExistsName = ""
	f.nameExistsLevel = 0
	f.nameExistsLangs = nil
	f.nameExistsFile = ""
}

func (f *snippetFormState) activeNameExistsErr() string {
	if f.nameExistsErr == "" {
		return ""
	}
	if strings.TrimSpace(f.name) != f.nameExistsName || f.level != f.nameExistsLevel || !slices.Equal(f.languages, f.nameExistsLangs) {
		return ""
	}
	return f.nameExistsErr
}

func (f *snippetFormState) dirty() bool {
	switch f.mode {
	case snippetFormEmpty:
		return false
	case snippetFormEdit:
		if f.original == nil || f.original.Level == snippets.LevelBuiltin {
			return false
		}
		if f.sourceMissing {
			return true
		}
		o := f.original
		return f.name != o.Name ||
			f.prefixInput != "" ||
			!slices.Equal(f.prefixes, o.Prefixes) ||
			f.level != o.Level ||
			!slices.Equal(f.languages, o.Languages) ||
			f.description != o.Description ||
			f.bodyText() != o.Body
	case snippetFormNew:
		return f.duplicated ||
			f.name != "" ||
			len(f.prefixes) > 0 ||
			f.prefixInput != "" ||
			len(f.languages) > 0 ||
			f.description != "" ||
			f.bodyText() != ""
	default:
		return false
	}
}

func containsWhitespace(s string) bool {
	return strings.IndexFunc(s, unicode.IsSpace) >= 0
}

func (f *snippetFormState) addPrefixToken(tok string) bool {
	if tok == "" || containsWhitespace(tok) {
		return false
	}
	if !slices.Contains(f.prefixes, tok) {
		f.prefixes = append(f.prefixes, tok)
		f.draftRev++
	}
	return true
}

func (f *snippetFormState) commitPrefixInput() bool {
	if f.prefixInput == "" {
		return false
	}
	if containsWhitespace(f.prefixInput) {
		f.prefixTouched = true
		return false
	}
	f.addPrefixToken(f.prefixInput)
	f.prefixInput = ""
	f.draftRev++
	return true
}

func (f *snippetFormState) consumePrefixComma() {
	oldInput := f.prefixInput
	prevRev := f.draftRev
	parts := strings.Split(f.prefixInput, ",")
	var kept []string
	for i := 0; i < len(parts)-1; i++ {
		tok := parts[i]
		if tok == "" {
			continue
		}
		if containsWhitespace(tok) {
			f.prefixTouched = true
			kept = append(kept, tok)
			continue
		}
		f.addPrefixToken(tok)
	}
	tail := parts[len(parts)-1]
	nextInput := tail
	if len(kept) > 0 {
		if tail != "" {
			kept = append(kept, tail)
		}
		nextInput = strings.Join(kept, ",")
	}
	f.prefixInput = nextInput
	if f.prefixInput != oldInput && f.draftRev == prevRev {
		f.draftRev++
	}
}

func (f *snippetFormState) removePrefix(tok string) {
	if idx := slices.Index(f.prefixes, tok); idx >= 0 {
		f.removePrefixAt(idx)
	}
}

func (f *snippetFormState) removePrefixAt(idx int) {
	if idx >= 0 && idx < len(f.prefixes) {
		f.prefixes = slices.Delete(f.prefixes, idx, idx+1)
		f.prefixTouched = true
		f.draftRev++
	}
}

func (f *snippetFormState) toggleLanguage(id string) {
	if slices.Contains(f.languages, id) {
		f.languages = slices.DeleteFunc(f.languages, func(cur string) bool { return cur == id })
	} else {
		f.languages = append(f.languages, id)
	}
	f.draftRev++
	f.syncBodyLanguage()
}

func (f *snippetFormState) removeLanguage(id string) {
	if idx := slices.Index(f.languages, id); idx >= 0 {
		f.removeLanguageAt(idx)
	}
}

func (f *snippetFormState) removeLanguageAt(idx int) {
	if idx >= 0 && idx < len(f.languages) {
		f.languages = slices.Delete(f.languages, idx, idx+1)
		f.draftRev++
		f.syncBodyLanguage()
	}
}

func (f *snippetFormState) effectivePrefixes() ([]string, bool) {
	out := slices.Clone(f.prefixes)
	for _, p := range out {
		if p == "" || containsWhitespace(p) {
			return out, true
		}
	}
	if f.prefixInput != "" {
		if containsWhitespace(f.prefixInput) {
			return out, true
		}
		if !slices.Contains(out, f.prefixInput) {
			out = append(out, f.prefixInput)
		}
	}
	return out, false
}

func (f *snippetFormState) validate(dirs snippets.Dirs) snippetFormValidation {
	var v snippetFormValidation
	if f.mode == snippetFormEmpty || f.isBuiltin() {
		return v
	}
	if strings.TrimSpace(f.name) == "" {
		v.nameErr = locales.SnippetsErrNameRequired()
	} else if errMsg := f.activeNameExistsErr(); errMsg != "" {
		v.nameErr = errMsg
	}
	prefixes, hasWS := f.effectivePrefixes()
	switch {
	case hasWS:
		v.prefixErr = locales.SnippetsErrPrefixWhitespace()
	case len(prefixes) == 0:
		v.prefixErr = locales.SnippetsErrPrefixRequired()
	}
	switch f.level {
	case snippets.LevelProject:
		if dirs.ProjectRoot == "" {
			v.levelErr = locales.SnippetsProjectNeedWorkspace()
		}
	case snippets.LevelUser:
		if dirs.User == "" {
			v.levelErr = locales.SnippetsErrUserDirUnavailable()
		}
	default:
		v.levelErr = locales.SnippetsErrUserDirUnavailable()
	}
	if err := f.bodySyntaxErr(); err != nil {
		v.bodyErr = locales.SnippetsSyntaxError(err.Error())
	}
	return v
}

func (f *snippetFormState) toSnippet() snippets.Snippet {
	prefixes, _ := f.effectivePrefixes()
	return snippets.Snippet{
		Name:        strings.TrimSpace(f.name),
		Prefixes:    prefixes,
		Body:        f.bodyText(),
		Description: f.description,
		Languages:   slices.Clone(f.languages),
		Level:       f.level,
	}
}

func (f *snippetFormState) prevSnapshot() *snippets.Snippet {
	if f.mode != snippetFormEdit || f.original == nil {
		return nil
	}
	c := cloneSnippet(*f.original)
	return &c
}

func (f *snippetFormState) insertPlaceholder() {
	f.insertPlaceholderIn(f.ensureBodyState(nil))
}

func (f *snippetFormState) insertPlaceholderIn(st *editor.State) {
	if f.isBuiltin() || st == nil {
		return
	}
	n := nextPlaceholderNumber(f.bodyText())
	token := fmt.Sprintf("${%d:}", n)
	st.Insert(token)
	caret := max(0, st.Cursor()-1)
	st.Select(caret, caret)
	f.draftRev++
}

func (f *snippetFormState) insertVariable(name string) {
	f.insertVariableIn(f.ensureBodyState(nil), name)
}

func (f *snippetFormState) insertVariableIn(st *editor.State, name string) {
	if f.isBuiltin() || name == "" || st == nil {
		return
	}
	st.Insert("${" + name + "}")
	f.draftRev++
}

func (f *snippetFormState) insertFinalCursor() {
	f.insertFinalCursorIn(f.ensureBodyState(nil))
}

func (f *snippetFormState) insertFinalCursorIn(st *editor.State) {
	if f.isBuiltin() || st == nil {
		return
	}
	if bodyHasFinalCursor(f.bodyText()) {
		return
	}
	st.Insert("$0")
	f.draftRev++
}

func cloneSnippet(s snippets.Snippet) snippets.Snippet {
	s.Prefixes = slices.Clone(s.Prefixes)
	s.Languages = slices.Clone(s.Languages)
	return s
}

func appendCopySuffix(name string) string {
	suffix := locales.SnippetsCopySuffix()
	base := strings.TrimSpace(name)
	if base == "" {
		return suffix
	}
	return base + " (" + suffix + ")"
}

func uniqueCopyName(baseName string, lib *snippets.Library, level snippets.Level) string {
	return uniqueCopyNameAvoiding(baseName, lib, level, "")
}

func uniqueCopyNameAvoiding(baseName string, lib *snippets.Library, level snippets.Level, avoid string) string {
	existing := make(map[string]bool)
	if lib != nil {
		for _, s := range lib.All() {
			if s.Level == level {
				existing[s.Name] = true
			}
		}
	}
	if avoid != "" {
		existing[avoid] = true
	}
	name := strings.TrimSpace(baseName)
	if name == "" {
		name = locales.SnippetsCopySuffix()
	}
	if !existing[name] {
		return name
	}
	suffix := locales.SnippetsCopySuffix()
	cand := name + " (" + suffix + ")"
	if !existing[cand] {
		return cand
	}
	for n := 2; ; n++ {
		cand = fmt.Sprintf("%s (%s %d)", name, suffix, n)
		if !existing[cand] {
			return cand
		}
	}
}

func snippetItemKey(s snippets.Snippet) string {
	if s.Level == snippets.LevelBuiltin {
		return fmt.Sprintf("b:%s\x00%s\x00%s\x00%s", s.Name, strings.Join(s.Languages, ","), strings.Join(s.Prefixes, ","), s.Body)
	}
	file := s.File
	if file != "" {
		file = filepath.Clean(file)
	}
	return fmt.Sprintf("%d:%s\x00%s", s.Level, file, s.Name)
}

func snippetMatchesTarget(s snippets.Snippet, target snippetTarget) bool {
	if s.Level != target.level || s.Name != target.name {
		return false
	}
	if target.file != "" && (s.File == "" || filepath.Clean(s.File) != filepath.Clean(target.file)) {
		return false
	}
	return true
}

func snippetMatchesCurrentFilters(s snippets.Snippet, level snippetLevelFilter, lang, query string) bool {
	return snippetMatchesLevelFilter(s.Level, level) &&
		snippetMatchesLanguage(s, lang) &&
		snippetMatchesQuery(s, strings.TrimSpace(strings.ToLower(query)))
}

func snippetLevelRank(level snippets.Level) int {
	switch level {
	case snippets.LevelProject:
		return 0
	case snippets.LevelUser:
		return 1
	default:
		return 2
	}
}

func snippetMatchesLevelFilter(level snippets.Level, filter snippetLevelFilter) bool {
	switch filter {
	case snippetFilterUser:
		return level == snippets.LevelUser
	case snippetFilterProject:
		return level == snippets.LevelProject
	case snippetFilterBuiltin:
		return level == snippets.LevelBuiltin
	default:
		return true
	}
}

func snippetMatchesLanguage(s snippets.Snippet, lang string) bool {
	if lang == "" || len(s.Languages) == 0 {
		return true
	}
	if lang == "shell" || lang == "shellscript" {
		return slices.Contains(s.Languages, "shell") || slices.Contains(s.Languages, "shellscript")
	}
	return slices.Contains(s.Languages, lang)
}

func snippetHasExplicitLanguage(s snippets.Snippet, lang string) bool {
	if lang == "" || len(s.Languages) == 0 {
		return false
	}
	return snippetMatchesLanguage(s, lang)
}

func filterSnippetPageItems(lib *snippets.Library, level snippetLevelFilter, lang, query string) []snippetPageRow {
	if lib == nil {
		return nil
	}
	all := lib.All()
	q := strings.TrimSpace(strings.ToLower(query))
	rows := make([]snippetPageRow, 0, len(all))
	for _, s := range all {
		if !snippetMatchesLevelFilter(s.Level, level) {
			continue
		}
		if !snippetMatchesLanguage(s, lang) {
			continue
		}
		if !snippetMatchesQuery(s, q) {
			continue
		}
		trigger := strings.Join(s.Prefixes, ", ")
		if trigger == "" {
			trigger = s.Name
		}
		rows = append(rows, snippetPageRow{
			key:        snippetItemKey(s),
			trigger:    trigger,
			name:       s.Name,
			levelLabel: snippetLevelLabel(s.Level),
			snippet:    s,
		})
	}
	slices.SortFunc(rows, func(a, b snippetPageRow) int {
		if c := cmp.Compare(snippetLevelRank(a.snippet.Level), snippetLevelRank(b.snippet.Level)); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.trigger), strings.ToLower(b.trigger)); c != 0 {
			return c
		}
		if c := strings.Compare(a.trigger, b.trigger); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)); c != 0 {
			return c
		}
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return strings.Compare(a.snippet.File, b.snippet.File)
	})
	return rows
}

func hasCustomSnippets(lib *snippets.Library, level snippetLevelFilter) bool {
	if lib == nil {
		return false
	}
	for _, s := range lib.All() {
		switch level {
		case snippetFilterUser:
			if s.Level == snippets.LevelUser {
				return true
			}
		case snippetFilterProject:
			if s.Level == snippets.LevelProject {
				return true
			}
		default:
			if s.Level == snippets.LevelUser || s.Level == snippets.LevelProject {
				return true
			}
		}
	}
	return false
}

func shouldShowFirstUseBanner(lib *snippets.Library, level snippetLevelFilter, query string, rowCount int) bool {
	if rowCount == 0 || level == snippetFilterBuiltin || strings.TrimSpace(query) != "" {
		return false
	}
	return !hasCustomSnippets(lib, snippetFilterAll)
}

func snippetLanguageName(id string) string {
	for _, lang := range snippets.Languages() {
		if lang.ID == id {
			return lang.Name
		}
	}
	return id
}

func snippetLanguageKnown(id string) bool {
	for _, lang := range snippets.Languages() {
		if lang.ID == id {
			return true
		}
	}
	return false
}

func countSnippetsForLanguage(lib *snippets.Library, level snippetLevelFilter, query, lang string) int {
	if lib == nil {
		return 0
	}
	q := strings.TrimSpace(strings.ToLower(query))
	n := 0
	for _, s := range lib.All() {
		if !snippetMatchesLevelFilter(s.Level, level) || !snippetMatchesQuery(s, q) {
			continue
		}
		if snippetMatchesLanguage(s, lang) {
			n++
		}
	}
	return n
}

// snippetLanguageCounts returns the snippet count matching the active level and
// search query, and for each language with at least one matching explicit
// snippet (merging shell/shellscript), the exact number of snippets that match
// when filtering by that language (including all-language snippets).
func snippetLanguageCounts(lib *snippets.Library, level snippetLevelFilter, query string) (map[string]int, int) {
	counts := make(map[string]int)
	if lib == nil {
		return counts, 0
	}
	q := strings.TrimSpace(strings.ToLower(query))
	all := lib.All()
	base := make([]snippets.Snippet, 0, len(all))
	for _, s := range all {
		if snippetMatchesLevelFilter(s.Level, level) && snippetMatchesQuery(s, q) {
			base = append(base, s)
		}
	}
	for _, lang := range snippets.Languages() {
		hasExplicit := false
		matched := 0
		for _, s := range base {
			if snippetMatchesLanguage(s, lang.ID) {
				matched++
				if snippetHasExplicitLanguage(s, lang.ID) {
					hasExplicit = true
				}
			}
		}
		if hasExplicit {
			counts[lang.ID] = matched
		}
	}
	return counts, len(base)
}

func countProblemFiles(problems []snippets.Problem) int {
	if len(problems) == 0 {
		return 0
	}
	files := make(map[string]struct{}, len(problems))
	unnamed := 0
	for _, p := range problems {
		if p.File == "" {
			unnamed++
			continue
		}
		files[repoStateKey(p.File)] = struct{}{}
	}
	return len(files) + unnamed
}

func snippetLanguageForEditorLanguage(lang *editor.Language) string {
	if lang == nil {
		return "plaintext"
	}
	lower := strings.ToLower(strings.TrimSpace(lang.Name))
	switch lower {
	case "c++":
		return "cpp"
	case "c#":
		return "csharp"
	case "hcl":
		return "terraform"
	case "shell":
		return "shellscript"
	}
	if snippetLanguageKnown(lower) {
		return lower
	}
	for _, ext := range lang.Extensions {
		if id := snippets.LanguageForPath("x" + ext); id != "" {
			return id
		}
	}
	for _, fn := range lang.Filenames {
		if id := snippets.LanguageForPath(fn); id != "" {
			return id
		}
	}
	return lower
}

func editorLanguageForSnippetID(id string) *editor.Language {
	id = strings.ToLower(strings.TrimSpace(id))
	switch id {
	case "", "plaintext":
		return nil
	case "arkts":
		return arkTSLanguage()
	case "astro":
		return astroLanguage
	case "javascriptreact":
		return editor.LanguageFor("x.jsx")
	case "typescriptreact":
		return editor.LanguageFor("x.tsx")
	case "objective-cpp":
		return editor.LanguageNamed("c++")
	case "snippets":
		return editor.LanguageNamed("json")
	}
	return editor.LanguageNamed(id)
}

func firstEditorLanguage(langIDs []string) (*editor.Language, string) {
	for _, id := range langIDs {
		if l := editorLanguageForSnippetID(id); l != nil {
			return l, id
		}
	}
	return nil, ""
}

func sampleFileNameForLanguages(langIDs []string) string {
	for _, id := range langIDs {
		switch strings.ToLower(strings.TrimSpace(id)) {
		case "arkts":
			return "example.ets"
		case "astro":
			return "example.astro"
		case "bat":
			return "example.bat"
		case "c":
			return "example.c"
		case "cpp":
			return "example.cpp"
		case "csharp":
			return "example.cs"
		case "clojure":
			return "example.clj"
		case "css":
			return "example.css"
		case "dart":
			return "example.dart"
		case "dockerfile":
			return "Dockerfile"
		case "elixir":
			return "example.ex"
		case "erlang":
			return "example.erl"
		case "go":
			return "example.go"
		case "haskell":
			return "example.hs"
		case "html":
			return "example.html"
		case "java":
			return "Example.java"
		case "javascript":
			return "example.js"
		case "javascriptreact":
			return "example.jsx"
		case "json":
			return "example.json"
		case "jsonc":
			return "example.jsonc"
		case "kotlin":
			return "Example.kt"
		case "less":
			return "example.less"
		case "lua":
			return "example.lua"
		case "makefile":
			return "Makefile"
		case "markdown":
			return "example.md"
		case "objective-c":
			return "example.m"
		case "objective-cpp":
			return "example.mm"
		case "ocaml":
			return "example.ml"
		case "perl":
			return "example.pl"
		case "php":
			return "example.php"
		case "plaintext":
			return "example.txt"
		case "powershell":
			return "example.ps1"
		case "python":
			return "example.py"
		case "r":
			return "example.r"
		case "ruby":
			return "example.rb"
		case "rust":
			return "example.rs"
		case "scala":
			return "Example.scala"
		case "scss":
			return "example.scss"
		case "shell", "shellscript":
			return "example.sh"
		case "snippets":
			return "default.code-snippets"
		case "sql":
			return "example.sql"
		case "svelte":
			return "Example.svelte"
		case "swift":
			return "Example.swift"
		case "terraform":
			return "main.tf"
		case "toml":
			return "example.toml"
		case "typescript":
			return "example.ts"
		case "typescriptreact":
			return "Example.tsx"
		case "vue":
			return "Example.vue"
		case "xml":
			return "example.xml"
		case "xsl":
			return "example.xsl"
		case "yaml":
			return "example.yaml"
		case "zig":
			return "example.zig"
		}
	}
	return "example.ts"
}

// scanSnippetTabStops collects all numbered tab stop IDs referenced in a VS Code
// snippet body while respecting escapes, choices, variable names, and full
// ${VAR/pattern/format/flags} / ${1/pattern/format/flags} transforms.
func scanSnippetTabStops(body string) map[int]bool {
	used := make(map[int]bool)
	for i := 0; i < len(body); {
		if body[i] == '\\' && i+1 < len(body) && strings.IndexByte(`$}\`, body[i+1]) >= 0 {
			i += 2
			continue
		}
		if body[i] != '$' {
			i++
			continue
		}
		i++
		if i >= len(body) {
			break
		}
		braced := body[i] == '{'
		if braced {
			i++
		}
		if i >= len(body) {
			break
		}
		if body[i] >= '0' && body[i] <= '9' {
			start := i
			for i < len(body) && body[i] >= '0' && body[i] <= '9' {
				i++
			}
			id, err := strconv.ParseUint(body[start:i], 10, 31)
			if err != nil {
				continue
			}
			if !braced {
				used[int(id)] = true
				continue
			}
			if i >= len(body) {
				break
			}
			switch body[i] {
			case '}':
				used[int(id)] = true
				i++
			case ':':
				used[int(id)] = true
				i++ // Continue scanning inside placeholder default for nested tab stops.
			case '|':
				used[int(id)] = true
				i = skipSnippetChoice(body, i+1)
			case '/':
				used[int(id)] = true
				i = skipSnippetTransform(body, i+1)
			}
			continue
		}
		if isSnippetIdentStart(body[i]) {
			for i < len(body) && (isSnippetIdentStart(body[i]) || (body[i] >= '0' && body[i] <= '9')) {
				i++
			}
			if braced && i < len(body) {
				switch body[i] {
				case '}':
					i++
				case ':':
					i++ // Continue scanning variable default for nested tab stops.
				case '/':
					i = skipSnippetTransform(body, i+1)
				}
			}
		}
	}
	return used
}

func isSnippetIdentStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func skipSnippetChoice(body string, start int) int {
	for i := start; i < len(body); i++ {
		if body[i] == '\\' && i+1 < len(body) && strings.IndexByte(`,|\`, body[i+1]) >= 0 {
			i++
			continue
		}
		if body[i] == '|' && i+1 < len(body) && body[i+1] == '}' {
			return i + 2
		}
	}
	return len(body)
}

func skipSnippetTransform(body string, start int) int {
	if end, ok := skipValidSnippetTransform(body, start); ok {
		return end
	}
	return skipBalancedSnippetBrace(body, start)
}

// skipValidSnippetTransform skips pattern/format/flags} starting after the
// opening '/'. Nested capture expressions like ${1}, ${1:/upcase}, and
// ${1:?a/b:c} inside format are skipped cleanly without closing early.
func skipValidSnippetTransform(body string, start int) (int, bool) {
	// 1. Pattern up to unescaped '/'.
	i := start
	foundPatternEnd := false
	for i < len(body) {
		if body[i] == '\\' && i+1 < len(body) && (body[i+1] == '/' || body[i+1] == '\\') {
			i += 2
			continue
		}
		if body[i] == '/' {
			i++
			foundPatternEnd = true
			break
		}
		i++
	}
	if !foundPatternEnd {
		return 0, false
	}

	// 2. Format up to unescaped '/', skipping ${N...} capture expressions.
	foundFormatEnd := false
	for i < len(body) {
		if body[i] == '\\' && i+1 < len(body) && strings.IndexByte(`\/$}:`, body[i+1]) >= 0 {
			i += 2
			continue
		}
		if body[i] == '/' {
			i++
			foundFormatEnd = true
			break
		}
		if body[i] == '$' && i+2 < len(body) && body[i+1] == '{' && body[i+2] >= '0' && body[i+2] <= '9' {
			end, ok := skipTransformCapture(body, i+2)
			if !ok {
				return 0, false
			}
			i = end
			continue
		}
		i++
	}
	if !foundFormatEnd {
		return 0, false
	}

	// 3. Flags up to closing '}'.
	for i < len(body) && strings.IndexByte("dgimsuvy", body[i]) >= 0 {
		i++
	}
	if i < len(body) && body[i] == '}' {
		return i + 1, true
	}
	return 0, false
}

func skipTransformCapture(body string, digitStart int) (int, bool) {
	i := digitStart
	for i < len(body) && body[i] >= '0' && body[i] <= '9' {
		i++
	}
	if i >= len(body) {
		return 0, false
	}
	if body[i] == '}' {
		return i + 1, true
	}
	if body[i] != ':' {
		return 0, false
	}
	i++
	for i < len(body) {
		if body[i] == '\\' && i+1 < len(body) && strings.IndexByte(`\/$}:`, body[i+1]) >= 0 {
			i += 2
			continue
		}
		if body[i] == '}' {
			return i + 1, true
		}
		i++
	}
	return 0, false
}

func skipBalancedSnippetBrace(body string, start int) int {
	depth := 1
	for i := start; i < len(body); i++ {
		if body[i] == '\\' && i+1 < len(body) && strings.IndexByte(`$}\`, body[i+1]) >= 0 {
			i++
			continue
		}
		if body[i] == '$' && i+1 < len(body) && body[i+1] == '{' {
			depth++
			i++
		} else if body[i] == '}' {
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(body)
}

func nextPlaceholderNumber(body string) int {
	used := scanSnippetTabStops(body)
	for n := 1; ; n++ {
		if !used[n] {
			return n
		}
	}
}

func bodyHasFinalCursor(body string) bool {
	return scanSnippetTabStops(body)[0]
}

// --- Settings entry ---

func snippetsSettingsSearchTexts(cat settingsCategory) []string {
	return []string{
		categoryName(cat),
		locales.SnippetsPageTitle(),
		locales.SettingEditorSnippetsHint(),
		locales.ActionSnippetsManage(),
		"snippets",
		"code snippets",
		"代码片段",
		"程式碼片段",
	}
}

func (w *Workbench) snippetsSettingsRow(c *ui.Context, p *theme.Palette) {
	ui.Row(c).Padding(theme.Space12, 0).Gap(theme.Space16).AlignItems(ui.Center).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space3).Children(func() {
			ui.Text(c, locales.SnippetsPageTitle()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			ui.Text(c, locales.SettingEditorSnippetsHint()).FontSize(theme.FontSmall).TextColor(p.Text2)
		})
		textButton(c.Key("manage"), p, locales.ActionSnippetsManage(), buttonNormal).Shrink(0).
			OnClick(w.openSnippetsPage)
	})
}

// --- Tab lifecycle & actions ---

func (w *Workbench) activeSnippetsView() *snippetsViewState {
	if cur := w.activeTab(); cur != nil && cur.kind == kindSnippets {
		if cur.snippetsView == nil {
			cur.snippetsView = &snippetsViewState{}
		}
		return cur.snippetsView
	}
	for _, t := range w.tabs {
		if t.kind == kindSnippets {
			if t.snippetsView == nil {
				t.snippetsView = &snippetsViewState{}
			}
			return t.snippetsView
		}
	}
	return nil
}

// initialSnippetsPageLanguageForTab resolves the initial language filter when
// opening the snippets management page from a text tab, honoring manual editor
// language overrides without altering normal editor completion or snippet
// picker resolution.
func (w *Workbench) initialSnippetsPageLanguageForTab(t *docTab) string {
	if t == nil {
		return ""
	}
	if t.langOverride {
		return snippetLanguageForEditorLanguage(t.customLang)
	}
	if lang := w.snippetLanguageForTab(t); lang != "" {
		return lang
	}
	if t.st != nil && t.st.Buffer != nil {
		if lang := t.st.Buffer.Language(); lang != nil {
			return snippetLanguageForEditorLanguage(lang)
		}
	}
	return ""
}

func (w *Workbench) openSnippetsPage() {
	w.openSnippetsPageWithRecord(true)
}

func (w *Workbench) openSnippetsPageWithRecord(record bool) {
	var activeLang string
	var activeTextTab *docTab
	if cur := w.activeTab(); cur != nil && cur.kind == kindText {
		activeTextTab = cur
		activeLang = w.initialSnippetsPageLanguageForTab(cur)
	}
	pg := &w.snippets.page
	if activeTextTab != nil {
		pg.previewTab = activeTextTab
	}
	if w.snippetLibrary() == nil {
		w.reloadSnippets()
	}
	if t := w.tabFor(snippetsPagePath); t != nil {
		w.activate(t.id, record)
		if record && !pg.dirty() && activeLang != "" && snippetLanguageKnown(activeLang) {
			pg.langFilter = activeLang
			w.ensureSnippetsPageSelection()
		}
		return
	}
	gi := w.activeGroup
	if gi < 0 || gi > 1 || (gi == 1 && !w.splitOpen) {
		gi = 0
	}
	t := &docTab{
		id:           w.nextID,
		group:        gi,
		path:         snippetsPagePath,
		kind:         kindSnippets,
		snippetsPage: pg,
		snippetsView: &snippetsViewState{},
	}
	w.nextID++
	at := w.insertIndexForGroup(gi)
	w.tabs = slices.Insert(w.tabs, at, t)
	w.activate(t.id, record)
	w.tabGroup[gi].tabRevealID = t.id

	pg.query = ""
	pg.levelFilter = snippetFilterAll
	pg.langFilter = ""
	if activeLang != "" && snippetLanguageKnown(activeLang) {
		pg.langFilter = activeLang
	}
	pg.problemsExpanded = false
	pg.selectedKey = ""
	pg.form.clear()
	w.ensureSnippetsPageSelection()
}

func (w *Workbench) stopSnippetsPage() {
	pg := &w.snippets.page
	w.clearSnippetImport()
	wasSaving := pg.saving
	oldGen := pg.opGen
	pg.opGen++
	if pg.opCancel != nil {
		pg.opCancel()
		pg.opCancel = nil
	}
	pg.saving = false
	pg.unsaved = nil
	pg.conflict = nil
	pg.pendingSelect = nil
	pg.reloadSelect = nil
	pg.selectAfterDelete = nil
	pg.previewTab = nil
	pg.preview = snippetPreviewCache{}
	if wasSaving && !w.shutDown {
		w.abortSnippetsClose(oldGen, false)
	}
}

func (w *Workbench) onSnippetsTabClosed() {
	pg := &w.snippets.page
	w.clearSnippetImport()
	pg.unsaved = nil
	pg.conflict = nil
	pg.pendingSelect = nil
	pg.reloadSelect = nil
	pg.selectAfterDelete = nil
	pg.selectedKey = ""
	pg.previewTab = nil
	pg.preview = snippetPreviewCache{}
	pg.form.clear()
}

func (w *Workbench) abortSnippetsClose(opGen uint64, forClose bool) {
	req := w.closing
	if req == nil {
		return
	}
	if opGen != 0 && req.waitSnippetsOpGen == opGen {
		w.closing = nil
		req.cancelClose()
		return
	}
	if forClose && req.waitSnippetsOpGen == 0 && w.closeRequestHasSnippets(req) {
		w.closing = nil
		req.cancelClose()
	}
}

func (w *Workbench) canSaveSnippetsPage() bool {
	pg := &w.snippets.page
	if pg.saving || !pg.dirty() {
		return false
	}
	return pg.form.validate(w.snippetDirs()).valid()
}

func (w *Workbench) openSnippetSourceFile(path string) {
	if path == "" {
		return
	}
	if w.ws != nil && insideWithStyle(w.pathStyle(), path, w.ws.Root()) {
		w.openFile(path, false)
		return
	}
	if w.ws == nil && !w.ensureStandaloneDrafts(func() { w.openSnippetSourceFile(path) }, nil) {
		return
	}
	w.openExternalFile(path, false)
}

func (w *Workbench) ensureSnippetsPageSelection() {
	pg := &w.snippets.page
	if pg.levelFilter == snippetFilterProject && w.ws == nil {
		pg.levelFilter = snippetFilterAll
	}
	rows := filterSnippetPageItems(w.snippetLibrary(), pg.levelFilter, pg.langFilter, pg.query)
	w.reconcileCleanSnippetsSelection(rows)
}

// reconcileCleanSnippetsSelection keeps a clean (or empty) right-hand form in
// sync with the currently visible filtered list. Dirty forms, new drafts,
// forms with in-flight I/O, and sessions awaiting an immediate post-operation
// library reload are never overwritten from the stale library snapshot.
func (w *Workbench) reconcileCleanSnippetsSelection(rows []snippetPageRow) {
	pg := &w.snippets.page
	if pg.dirty() || pg.saving || pg.form.mode == snippetFormNew {
		return
	}
	if pg.pendingSelect != nil && pg.pendingSelect.sessionID == pg.form.sessionID {
		return
	}
	if pg.reloadSelect != nil && pg.reloadSelect.sessionID == pg.form.sessionID {
		return
	}
	if pg.selectAfterDelete != nil && pg.selectAfterDelete.sessionID == pg.form.sessionID {
		return
	}
	if pg.form.mode == snippetFormEdit && pg.selectedKey != "" {
		for _, r := range rows {
			if r.key == pg.selectedKey {
				return
			}
		}
		if holdCleanSnippetOnSourceProblem(pg, w.snippetProblems()) {
			return
		}
	}
	if len(rows) > 0 {
		pg.selectedKey = rows[0].key
		pg.form.loadSnippet(rows[0].snippet)
		return
	}
	if pg.selectedKey != "" || pg.form.mode != snippetFormEmpty {
		pg.selectedKey = ""
		pg.form.clear()
	}
}

// snippetLoadProblem returns the first parse/read problem indicating that orig's
// source file, directory, or entry failed to load, meaning its absence from the
// loaded library must NOT be treated as confirmed external deletion.
func snippetLoadProblem(orig snippets.Snippet, problems []snippets.Problem) (snippets.Problem, bool) {
	if orig.File == "" {
		return snippets.Problem{}, false
	}
	origFile := filepath.Clean(orig.File)
	origDir := filepath.Dir(origFile)
	for _, prob := range problems {
		if prob.File == "" {
			if prob.Err != nil {
				return prob, true
			}
			continue
		}
		probPath := filepath.Clean(prob.File)
		if probPath == origDir && prob.Name == "" {
			return prob, true
		}
		if probPath == origFile && (prob.Name == "" || prob.Name == orig.Name) {
			return prob, true
		}
	}
	return snippets.Problem{}, false
}

// snippetLoadFailedInProblems reports whether problems indicate that orig's
// source file, directory, or entry failed to load/parse, meaning its absence
// from the loaded library must NOT be treated as confirmed external deletion.
func snippetLoadFailedInProblems(orig snippets.Snippet, problems []snippets.Problem) bool {
	_, ok := snippetLoadProblem(orig, problems)
	return ok
}

func holdCleanSnippetOnSourceProblem(pg *snippetsPageState, problems []snippets.Problem) bool {
	if pg == nil || pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Level == snippets.LevelBuiltin {
		return false
	}
	orig := *pg.form.original
	return snippetLoadFailedInProblems(orig, problems) &&
		snippetMatchesCurrentFilters(orig, pg.levelFilter, pg.langFilter, pg.query)
}

func expectedSnippetSaveFile(dirs snippets.Dirs, prev *snippets.Snippet, next snippets.Snippet) string {
	dir := dirs.LevelDir(next.Level)
	if dir == "" {
		return ""
	}
	if next.Level == snippets.LevelProject && dirs.Workspace != nil && dirs.Workspace.IsRemote() {
		style := dirs.Workspace.Style()
		dir = style.Clean(dir)
		target := style.Join(dir, "default.code-snippets")
		if prev != nil && prev.File != "" && next.Level == prev.Level {
			ext := style.Ext(prev.File)
			if ext == ".code-snippets" || (ext == ".json" && slices.Equal(next.Languages, prev.Languages)) {
				target = style.Clean(prev.File)
			}
		}
		return target
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	target := filepath.Join(dir, "default.code-snippets")
	if prev != nil && prev.File != "" && next.Level == prev.Level {
		ext := filepath.Ext(prev.File)
		if ext == ".code-snippets" || (ext == ".json" && slices.Equal(next.Languages, prev.Languages)) {
			target = filepath.Clean(prev.File)
		}
	}
	return target
}

func snippetNameStillExists(lib *snippets.Library, problems []snippets.Problem, level snippets.Level, file, name string) bool {
	if name == "" {
		return false
	}
	if _, ok := findSnippetByTarget(lib, snippetTarget{level: level, file: file, name: name}); ok {
		return true
	}
	if file != "" && snippetLoadFailedInProblems(snippets.Snippet{Level: level, File: file, Name: name}, problems) {
		return true
	}
	return false
}

// isEditedSnippetHiddenByFilter reports whether the right-hand form is editing
// an existing snippet that still exists in the library but is currently hidden
// by the active search/level/language filters in the left list.
func isEditedSnippetHiddenByFilter(lib *snippets.Library, pg *snippetsPageState, rows []snippetPageRow) bool {
	if pg == nil || pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.sourceMissing {
		return false
	}
	if pg.pendingSelect != nil && pg.pendingSelect.sessionID == pg.form.sessionID {
		return false
	}
	if pg.reloadSelect != nil && pg.reloadSelect.sessionID == pg.form.sessionID {
		return false
	}
	for _, r := range rows {
		if r.key == pg.selectedKey {
			return false
		}
	}
	orig := *pg.form.original
	if orig.Level == snippets.LevelBuiltin {
		if lib == nil {
			return false
		}
		for _, s := range lib.All() {
			if snippetItemKey(s) == pg.selectedKey {
				return true
			}
		}
		return false
	}
	_, inLib := findSnippetByTarget(lib, snippetTarget{level: orig.Level, file: orig.File, name: orig.Name})
	return inLib
}

func (w *Workbench) reconcileSnippetNameExistsErr(lib *snippets.Library, problems []snippets.Problem) {
	pg := &w.snippets.page
	if pg.form.nameExistsErr == "" {
		return
	}
	if pg.form.mode == snippetFormEmpty || pg.form.isBuiltin() {
		pg.form.clearNameExistsErr()
		return
	}
	var prev *snippets.Snippet
	if !pg.form.sourceMissing {
		prev = pg.form.prevSnapshot()
	}
	targetFile := expectedSnippetSaveFile(w.snippetDirs(), prev, snippets.Snippet{
		Name:      pg.form.nameExistsName,
		Level:     pg.form.nameExistsLevel,
		Languages: pg.form.nameExistsLangs,
	})
	if targetFile == "" {
		targetFile = pg.form.nameExistsFile
	}
	if !snippetNameStillExists(lib, problems, pg.form.nameExistsLevel, targetFile, pg.form.nameExistsName) {
		pg.form.clearNameExistsErr()
		return
	}
	pg.form.nameExistsFile = targetFile
}

func (w *Workbench) onSnippetsLibraryReloaded() {
	pg := &w.snippets.page
	if pg.levelFilter == snippetFilterProject && w.ws == nil {
		pg.levelFilter = snippetFilterAll
	}
	lib := w.snippetLibrary()
	problems := w.snippetProblems()
	defer w.reconcileSnippetNameExistsErr(lib, problems)

	if ps := pg.pendingSelect; ps != nil {
		pg.pendingSelect = nil
		if pg.form.sessionID == ps.sessionID {
			canLoad := !pg.dirty() && (ps.snapshot == nil || pg.form.matchesDraftSnapshot(*ps.snapshot))
			if canLoad {
				if w.selectSnippetTarget(lib, ps.target, true) {
					return
				}
			} else if found, ok := findSnippetByTarget(lib, ps.target); ok {
				// User kept typing after the save completed: keep the saved
				// entry visible and highlighted without overwriting newer edits.
				pg.relaxFiltersFor(found)
				pg.selectedKey = snippetItemKey(found)
				pg.setScrollSelected(pg.selectedKey)
				return
			}
		}
	}

	if rs := pg.reloadSelect; rs != nil {
		pg.reloadSelect = nil
		sameReloadDraft := rs.snapshot == nil && !pg.dirty() || rs.snapshot != nil && pg.form.matchesDraftSnapshot(*rs.snapshot)
		if pg.form.sessionID == rs.sessionID && sameReloadDraft {
			if w.selectSnippetTarget(lib, rs.target, false) {
				return
			}
			if rs.target.file != "" {
				if prob, failed := snippetLoadProblem(snippets.Snippet{Level: rs.target.level, File: rs.target.file, Name: rs.target.name}, problems); failed {
					errDetail := prob.File
					if prob.Err != nil {
						errDetail = prob.Err.Error()
					}
					msg := locales.SnippetsReloadFailed(errDetail)
					w.logf(outputApp, true, msg)
					w.toast(msg)
					if pg.form.sourceMissing {
						pg.form.sourceMissing = false
						pg.form.draftRev++
					}
					return
				}
			}
			pg.selectedKey = ""
			pg.form.clear()
			w.ensureSnippetsPageSelection()
			return
		}
	}

	if del := pg.selectAfterDelete; del != nil {
		pg.selectAfterDelete = nil
		if pg.form.sessionID == del.sessionID && pg.form.mode == snippetFormEmpty && !pg.dirty() {
			w.ensureSnippetsPageSelection()
			return
		}
	}

	// If editing a dirty non-built-in snippet whose source entry disappeared on
	// disk, retain the local draft and flag sourceMissing so the form warns clearly.
	// Temporary parse/read errors pointing to the source file are NOT treated as
	// deletion so the original prev and conflict checking remain intact.
	if pg.dirty() && pg.form.mode == snippetFormEdit && pg.form.original != nil && pg.form.original.Level != snippets.LevelBuiltin {
		orig := *pg.form.original
		found, exists := findSnippetByTarget(lib, snippetTarget{level: orig.Level, file: orig.File, name: orig.Name})
		if exists {
			pg.selectedKey = snippetItemKey(found)
		}
		nextMissing := !exists && !snippetLoadFailedInProblems(orig, problems)
		if pg.form.sourceMissing != nextMissing {
			pg.form.sourceMissing = nextMissing
			pg.form.draftRev++
		}
		return
	}

	if pg.dirty() || pg.saving || pg.form.mode == snippetFormNew {
		return
	}

	rows := filterSnippetPageItems(lib, pg.levelFilter, pg.langFilter, pg.query)
	if pg.form.mode == snippetFormEdit && pg.form.original != nil {
		orig := *pg.form.original
		if orig.Level == snippets.LevelBuiltin {
			for _, r := range rows {
				if r.key == pg.selectedKey {
					pg.form.refreshCleanSnippet(r.snippet)
					return
				}
			}
		} else {
			target := snippetTarget{level: orig.Level, file: orig.File, name: orig.Name}
			for _, r := range rows {
				if snippetMatchesTarget(r.snippet, target) {
					pg.selectedKey = r.key
					pg.form.refreshCleanSnippet(r.snippet)
					return
				}
			}
			if holdCleanSnippetOnSourceProblem(pg, problems) {
				return
			}
		}
		// Clean item was removed externally or no longer matches the active filters.
		pg.selectedKey = ""
		pg.form.clear()
		w.reconcileCleanSnippetsSelection(rows)
		return
	}

	if pg.form.mode == snippetFormEmpty && w.tabFor(snippetsPagePath) != nil {
		w.reconcileCleanSnippetsSelection(rows)
	}
}

func findSnippetByTarget(lib *snippets.Library, target snippetTarget) (snippets.Snippet, bool) {
	if lib == nil {
		return snippets.Snippet{}, false
	}
	for _, s := range lib.All() {
		if snippetMatchesTarget(s, target) {
			return s, true
		}
	}
	return snippets.Snippet{}, false
}

func findSnippetByIdentity(lib *snippets.Library, target snippetTarget, builtinKey string) (snippets.Snippet, bool) {
	if lib == nil {
		return snippets.Snippet{}, false
	}
	if target.level == snippets.LevelBuiltin {
		for _, s := range lib.All() {
			if s.Level == snippets.LevelBuiltin && snippetItemKey(s) == builtinKey {
				return s, true
			}
		}
		return snippets.Snippet{}, false
	}
	return findSnippetByTarget(lib, target)
}

func (pg *snippetsPageState) relaxFiltersFor(s snippets.Snippet) {
	if !snippetMatchesLevelFilter(s.Level, pg.levelFilter) {
		pg.levelFilter = snippetFilterAll
	}
	if !snippetMatchesLanguage(s, pg.langFilter) {
		pg.langFilter = ""
	}
	if !snippetMatchesQuery(s, strings.TrimSpace(strings.ToLower(pg.query))) {
		pg.query = ""
	}
}

func (w *Workbench) selectSnippetTarget(lib *snippets.Library, target snippetTarget, relaxFilters bool) bool {
	found, ok := findSnippetByTarget(lib, target)
	if !ok {
		return false
	}
	pg := &w.snippets.page
	if relaxFilters {
		pg.relaxFiltersFor(found)
	}
	pg.selectedKey = snippetItemKey(found)
	pg.setScrollSelected(pg.selectedKey)
	if pg.form.mode == snippetFormEdit && pg.form.original != nil && sameSnippetIdentity(*pg.form.original, found) {
		pg.form.refreshCleanSnippet(found)
	} else {
		pg.form.loadSnippet(found)
	}
	return true
}

func (w *Workbench) guardSnippetsUnsaved(action func()) {
	pg := &w.snippets.page
	if !pg.dirty() {
		action()
		return
	}
	pg.unsaved = &snippetUnsavedPrompt{
		open:      true,
		sessionID: pg.form.sessionID,
		next:      action,
	}
}

func (w *Workbench) requestSelectSnippet(s snippets.Snippet) {
	w.requestSelectSnippetIn(w.activeSnippetsView(), s)
}

func (w *Workbench) requestSelectSnippetIn(view *snippetsViewState, s snippets.Snippet) {
	pg := &w.snippets.page
	key := snippetItemKey(s)
	if pg.form.mode == snippetFormEdit && pg.selectedKey == key {
		if view != nil {
			view.narrowShowForm = true
		}
		return
	}
	target := snippetTarget{level: s.Level, file: s.File, name: s.Name}
	builtinKey := ""
	if s.Level == snippets.LevelBuiltin {
		builtinKey = key
	}
	w.guardSnippetsUnsaved(func() {
		found, ok := findSnippetByIdentity(w.snippetLibrary(), target, builtinKey)
		if !ok {
			pg.selectedKey = ""
			pg.form.clear()
			w.ensureSnippetsPageSelection()
			return
		}
		pg.selectedKey = snippetItemKey(found)
		pg.setScrollSelected(pg.selectedKey)
		pg.form.loadSnippet(found)
		if view != nil {
			view.narrowShowForm = true
		}
	})
}

func (w *Workbench) requestNewSnippet() {
	w.requestNewSnippetIn(w.activeSnippetsView())
}

func (w *Workbench) requestNewSnippetIn(view *snippetsViewState) {
	pg := &w.snippets.page
	w.guardSnippetsUnsaved(func() {
		level := snippets.LevelUser
		if pg.levelFilter == snippetFilterProject && w.ws != nil {
			level = snippets.LevelProject
		}
		pg.selectedKey = ""
		pg.form.startNew(level)
		if view != nil {
			view.narrowShowForm = true
			view.focusNamePending = true
		}
	})
}

func (w *Workbench) requestDuplicateSnippet() {
	w.requestDuplicateSnippetIn(w.activeSnippetsView())
}

func (w *Workbench) requestDuplicateSnippetIn(view *snippetsViewState) {
	pg := &w.snippets.page
	if pg.saving || pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.sourceMissing {
		return
	}
	w.guardSnippetsUnsaved(func() {
		if pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.sourceMissing {
			return
		}
		src := cloneSnippet(*pg.form.original)
		level := src.Level
		if level != snippets.LevelProject || w.ws == nil {
			level = snippets.LevelUser
		}
		pg.selectedKey = ""
		pg.form.startDuplicate(src, level, true)
		if view != nil {
			view.narrowShowForm = true
			view.focusNamePending = true
		}
	})
}

func (w *Workbench) copyBuiltinAsUserSnippet() {
	w.copyBuiltinAsUserSnippetIn(w.activeSnippetsView())
}

func (w *Workbench) copyBuiltinAsUserSnippetIn(view *snippetsViewState) {
	pg := &w.snippets.page
	if !pg.form.isBuiltin() || pg.form.original == nil {
		return
	}
	src := cloneSnippet(*pg.form.original)
	pg.selectedKey = ""
	pg.form.startDuplicate(src, snippets.LevelUser, false)
	if view != nil {
		view.narrowShowForm = true
		view.focusNamePending = true
	}
}

func (w *Workbench) revertSnippetsForm() {
	pg := &w.snippets.page
	missing := pg.form.sourceMissing
	pg.form.revert()
	if missing {
		pg.selectedKey = ""
		pg.form.clear()
		w.ensureSnippetsPageSelection()
	}
}

func (w *Workbench) askDeleteSnippet() {
	pg := &w.snippets.page
	if pg.saving || pg.form.mode != snippetFormEdit || pg.form.original == nil || pg.form.original.Level == snippets.LevelBuiltin || pg.form.sourceMissing {
		return
	}
	target := cloneSnippet(*pg.form.original)
	w.ask = &askRequest{
		title:   locales.SnippetsConfirmDeleteTitle(target.Name),
		body:    locales.SnippetsConfirmDeleteBody(),
		confirm: locales.ActionDelete(),
		danger:  true,
		open:    true,
		do: func() {
			w.deleteSnippet(target)
		},
	}
}

func (w *Workbench) saveSnippetsPage(onDone func(bool)) {
	w.saveSnippetsPageInternal(false, true, false, false, onDone)
}

func (w *Workbench) saveSnippetsPageForClose(t *docTab) {
	pg := &w.snippets.page
	if pg.saving {
		return
	}
	w.saveSnippetsPageInternal(false, false, true, true, nil)
}

// saveSnippetsPageAsNew saves the current form draft as a brand-new snippet
// (prev=nil) after a save or delete conflict. It validates the live draft of
// the same form session before changing any form state, preserving user input
// intact for correction when validation fails.
func (w *Workbench) saveSnippetsPageAsNew() {
	pg := &w.snippets.page
	cf := pg.conflict
	pg.conflict = nil
	if cf != nil && pg.form.sessionID != cf.sessionID {
		return
	}
	if w.shutDown || pg.saving || pg.form.mode == snippetFormEmpty || pg.form.isBuiltin() {
		return
	}
	pg.form.attempted = true
	pg.form.commitPrefixInput()
	pg.form.clearNameExistsErr()
	dirs := w.snippetDirs()
	if !pg.form.validate(dirs).valid() {
		return
	}
	avoidName := ""
	if cf != nil && cf.original.Level == pg.form.level {
		avoidName = cf.original.Name
	} else if pg.form.original != nil && pg.form.original.Level == pg.form.level {
		avoidName = pg.form.original.Name
	}
	newName := uniqueCopyNameAvoiding(pg.form.name, w.snippetLibrary(), pg.form.level, avoidName)
	pg.selectedKey = ""
	pg.form.mode = snippetFormNew
	pg.form.original = nil
	pg.form.sourceMissing = false
	pg.form.duplicated = true
	pg.form.name = newName
	pg.form.draftRev++
	w.saveSnippetsPageInternal(true, true, false, false, nil)
}

func (w *Workbench) saveSnippetsPageInternal(forceNew, selectSaved, deferSyncContinueClose, forClose bool, onDone func(bool)) {
	pg := &w.snippets.page
	fail := func(opGen uint64, abortClose bool) {
		if abortClose {
			w.abortSnippetsClose(opGen, forClose)
		}
		if onDone != nil {
			onDone(false)
		}
	}
	if w.shutDown {
		fail(0, true)
		return
	}
	if pg.saving {
		// Another write is already in flight and will resolve any pending close.
		fail(0, false)
		return
	}
	if pg.form.mode == snippetFormEmpty || pg.form.isBuiltin() {
		fail(0, true)
		return
	}
	pg.form.attempted = true
	pg.form.commitPrefixInput()
	dirs := w.snippetDirs()
	if !pg.form.validate(dirs).valid() {
		fail(0, true)
		return
	}
	var prev *snippets.Snippet
	if !forceNew && !pg.form.sourceMissing {
		prev = pg.form.prevSnapshot()
	}
	next := pg.form.toSnippet()
	submitted := pg.form.draftSnapshot()

	pg.opGen++
	gen := pg.opGen
	if pg.opCancel != nil {
		pg.opCancel()
		pg.opCancel = nil
	}
	pg.saving = true
	if w.closing != nil && (forClose || w.closeRequestHasSnippets(w.closing)) {
		w.closing.waitSnippetsOpGen = gen
	}
	async := w.win != nil || w.updateFn != nil

	applyResult := func(saved snippets.Snippet, err error) {
		if gen != pg.opGen || w.shutDown {
			return
		}
		pg.saving = false
		pg.opCancel = nil
		sameSession := pg.form.sessionID == submitted.sessionID
		if err != nil {
			switch {
			case errors.Is(err, snippets.ErrNameExists):
				if sameSession {
					pg.form.nameExistsErr = locales.SnippetsErrNameExists()
					pg.form.nameExistsName = next.Name
					pg.form.nameExistsLevel = next.Level
					pg.form.nameExistsLangs = slices.Clone(next.Languages)
					pg.form.nameExistsFile = expectedSnippetSaveFile(dirs, prev, next)
				}
			case errors.Is(err, snippets.ErrConflict):
				if sameSession {
					var orig snippets.Snippet
					if prev != nil {
						orig = *prev
					}
					pg.conflict = &snippetConflictState{
						open:      true,
						isDelete:  false,
						sessionID: submitted.sessionID,
						original:  orig,
					}
				}
			default:
				msg := locales.SnippetsSaveFailed(err.Error())
				w.logf(outputApp, true, msg)
				w.toast(msg)
			}
			fail(gen, true)
			return
		}
		if sameSession {
			pg.conflict = nil
			unchanged := pg.form.matchesDraftSnapshot(submitted)
			pg.form.applySavedBaseline(saved, unchanged)
			if selectSaved {
				pg.selectedKey = snippetItemKey(saved)
				pg.setScrollSelected(pg.selectedKey)
				postSnap := pg.form.draftSnapshot()
				pg.pendingSelect = &pendingSnippetSelect{
					target:    snippetTarget{level: saved.Level, file: saved.File, name: saved.Name},
					sessionID: submitted.sessionID,
					snapshot:  &postSnap,
				}
			}
		}
		if onDone != nil {
			onDone(true)
		}
		w.reloadSnippets()
		if async || !deferSyncContinueClose {
			w.continueClose()
		}
	}

	if !async {
		saved, err := snippets.Save(context.Background(), dirs, prev, next)
		applyResult(saved, err)
		return
	}

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	pg.opCancel = cancel
	w.snippets.jobs.Add(1)
	go func() {
		defer w.snippets.jobs.Done()
		defer cancel()
		saved, err := snippets.Save(ctx, dirs, prev, next)
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() { applyResult(saved, err) })
	}()
}

func (w *Workbench) deleteSnippet(target snippets.Snippet) {
	pg := &w.snippets.page
	if w.shutDown || pg.saving || target.Level == snippets.LevelBuiltin {
		return
	}
	dirs := w.snippetDirs()
	delSessionID := pg.form.sessionID
	delTarget := snippetTarget{level: target.Level, file: target.File, name: target.Name}
	delSnap := pg.form.draftSnapshot()

	pg.opGen++
	gen := pg.opGen
	if pg.opCancel != nil {
		pg.opCancel()
		pg.opCancel = nil
	}
	pg.saving = true
	if w.closing != nil && w.closeRequestHasSnippets(w.closing) {
		w.closing.waitSnippetsOpGen = gen
	}

	applyResult := func(err error) {
		if gen != pg.opGen || w.shutDown {
			return
		}
		pg.saving = false
		pg.opCancel = nil
		sameSession := pg.form.sessionID == delSessionID &&
			pg.form.mode == snippetFormEdit &&
			pg.form.original != nil &&
			snippetMatchesTarget(*pg.form.original, delTarget)
		if err != nil {
			if errors.Is(err, snippets.ErrConflict) {
				if sameSession {
					pg.conflict = &snippetConflictState{
						open:      true,
						isDelete:  true,
						sessionID: delSessionID,
						original:  cloneSnippet(target),
					}
				}
				w.abortSnippetsClose(gen, false)
				return
			}
			msg := locales.SnippetsDeleteFailed(err.Error())
			w.logf(outputApp, true, msg)
			w.toast(msg)
			w.abortSnippetsClose(gen, false)
			return
		}
		if sameSession {
			pg.conflict = nil
			if pg.form.matchesDraftSnapshot(delSnap) {
				pg.selectedKey = ""
				pg.form.clear()
				pg.selectAfterDelete = &pendingDeleteSelect{sessionID: pg.form.sessionID}
			} else {
				pg.selectedKey = ""
				pg.form.sourceMissing = true
				pg.form.draftRev++
			}
		}
		w.reloadSnippets()
		w.continueClose()
	}

	if w.win == nil && w.updateFn == nil {
		applyResult(snippets.Delete(context.Background(), dirs, target))
		return
	}

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	pg.opCancel = cancel
	w.snippets.jobs.Add(1)
	go func() {
		defer w.snippets.jobs.Done()
		defer cancel()
		err := snippets.Delete(ctx, dirs, target)
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() { applyResult(err) })
	}()
}

// --- Preview calculation ---

func (w *Workbench) snippetPreviewRefTab() *docTab {
	pg := &w.snippets.page
	if pg.previewTab != nil {
		if w.hasTab(pg.previewTab) && pg.previewTab.kind == kindText {
			return pg.previewTab
		}
		pg.previewTab = nil
	}
	for i := len(w.tabs) - 1; i >= 0; i-- {
		if w.tabs[i].kind == kindText {
			return w.tabs[i]
		}
	}
	return nil
}

func (w *Workbench) snippetsPageFocused() {
	pg := &w.snippets.page
	if pg.preview.valid && pg.preview.usesClipboard {
		pg.preview.valid = false
	}
}

func (w *Workbench) snippetPreviewResult() (string, error) {
	pg := &w.snippets.page
	bodyBuf := pg.form.bodyBuf
	if bodyBuf == nil && pg.form.bodyState != nil {
		bodyBuf = pg.form.bodyState.Buffer
	}
	var bodyVer uint64
	if bodyBuf != nil {
		bodyVer = bodyBuf.Version()
	}
	langKey := strings.Join(pg.form.languages, ",")
	wsRoot := ""
	if w.ws != nil {
		wsRoot = w.ws.Root()
	}
	var filePath string
	var refBuf *editor.Buffer
	var refBufVer uint64
	var refLang *editor.Language
	var refAnchor, refHead int
	ref := w.snippetPreviewRefTab()
	if ref != nil {
		filePath = ref.path
		if ref.st != nil && ref.st.Buffer != nil {
			refBuf = ref.st.Buffer
			refBufVer = refBuf.Version()
			refLang = refBuf.Language()
			sel := ref.st.Selection()
			refAnchor, refHead = sel.Anchor, sel.Head
		}
	}

	cache := &pg.preview
	if cache.valid &&
		cache.bodyBuf == bodyBuf &&
		cache.bodyVer == bodyVer &&
		cache.langKey == langKey &&
		cache.wsRoot == wsRoot &&
		cache.filePath == filePath &&
		cache.refBuf == refBuf &&
		cache.refBufVer == refBufVer &&
		cache.refLang == refLang &&
		cache.refAnchor == refAnchor &&
		cache.refHead == refHead {
		return cache.text, cache.syntaxErr
	}

	body := pg.form.bodyText()
	syntaxErr := pg.form.bodySyntaxErr()

	var currentLine, currentWord, selected string
	lineIdx := 0
	if refBuf != nil {
		needSel := snippets.UsesSelection(body)
		needLine := snippets.BodyUsesVariable(body, "TM_CURRENT_LINE")
		needWord := snippets.BodyUsesVariable(body, "TM_CURRENT_WORD")
		needLineNum := snippets.BodyUsesVariable(body, "TM_LINE_INDEX") || snippets.BodyUsesVariable(body, "TM_LINE_NUMBER")
		if needSel || needLine || needWord || needLineNum {
			snap := refBuf.Snapshot()
			if needSel {
				low, high := min(refAnchor, refHead), max(refAnchor, refHead)
				selected = snap.Slice(low, high)
			}
			if needLine || needWord || needLineNum {
				headPos := snap.Pos(refHead)
				lineIdx = headPos.Line
				if needLine || needWord {
					currentLine = snap.Line(headPos.Line)
					if needWord {
						currentWord = wordAtOffset(currentLine, headPos.Col, editorWordRuneFunc(refBuf.Language()))
					}
				}
			}
		}
	}

	effWSRoot := wsRoot
	if effWSRoot == "" {
		effWSRoot = filepath.FromSlash("/workspace/project")
	}
	effFilePath := filePath
	if effFilePath == "" {
		effFilePath = filepath.Join(effWSRoot, sampleFileNameForLanguages(pg.form.languages))
	}
	effLine := currentLine
	if effLine == "" {
		effLine = "const value = example();"
	}
	effWord := currentWord
	if effWord == "" {
		effWord = "example"
	}
	effSelected := selected
	if effSelected == "" {
		effSelected = "selectedText"
	}
	usesClipboard := snippets.BodyUsesVariable(body, "CLIPBOARD")
	clipboard := ""
	if usesClipboard {
		clipboard = w.readClipboard()
		if clipboard == "" {
			clipboard = "clipboardText"
		}
	}
	var lineComment string
	var blockComment [2]string
	if refLang != nil {
		lineComment = refLang.LineComment
		blockComment = refLang.BlockComment
	} else {
		lineComment = "//"
		blockComment = [2]string{"/*", "*/"}
		if edLang, _ := firstEditorLanguage(pg.form.languages); edLang != nil {
			if edLang.LineComment != "" {
				lineComment = edLang.LineComment
			}
			if edLang.BlockComment[0] != "" {
				blockComment = edLang.BlockComment
			}
		}
	}

	vars := snippets.Vars{
		FilePath:      effFilePath,
		WorkspaceRoot: effWSRoot,
		PathStyle:     w.pathStyle(),
		CurrentLine:   effLine,
		CurrentWord:   effWord,
		LineIndex:     lineIdx,
		SelectedText:  effSelected,
		Clipboard:     clipboard,
		LineComment:   lineComment,
		BlockComment:  blockComment,
		Now:           time.Now(),
	}
	expanded := snippets.Expand(body, vars)
	previewText := expanded
	if parsed, err := editor.ParseSnippet(expanded); err == nil {
		previewText = parsed.Text()
	} else {
		previewText = stripSnippetFallback(expanded)
	}

	*cache = snippetPreviewCache{
		valid:         true,
		bodyBuf:       bodyBuf,
		bodyVer:       bodyVer,
		langKey:       langKey,
		wsRoot:        wsRoot,
		filePath:      filePath,
		refBuf:        refBuf,
		refBufVer:     refBufVer,
		refLang:       refLang,
		refAnchor:     refAnchor,
		refHead:       refHead,
		usesClipboard: usesClipboard,
		text:          previewText,
		syntaxErr:     syntaxErr,
	}
	return cache.text, cache.syntaxErr
}

// --- Views ---

type snippetsLayoutMode struct {
	singleCol bool
	narrow    bool
	leftW     float32
}

func computeSnippetsLayout(pageW float32) snippetsLayoutMode {
	if pageW > 0 && pageW < theme.SetupDialogWidth {
		return snippetsLayoutMode{singleCol: true, narrow: true}
	}
	if pageW > 0 && pageW < theme.SettingsContentMax {
		return snippetsLayoutMode{narrow: true, leftW: theme.LeftPanelMin}
	}
	return snippetsLayoutMode{leftW: theme.LeftPanelWidth}
}

func (w *Workbench) snippetsPageView(c *ui.Context, p *theme.Palette, t *docTab) {
	pg := &w.snippets.page
	if t.snippetsView == nil {
		t.snippetsView = &snippetsViewState{}
	}
	view := t.snippetsView
	viewID := strconv.Itoa(t.id)

	if pg.levelFilter == snippetFilterProject && w.ws == nil {
		pg.levelFilter = snippetFilterAll
	}
	lib := w.snippetLibrary()
	rows := filterSnippetPageItems(lib, pg.levelFilter, pg.langFilter, pg.query)
	w.reconcileCleanSnippetsSelection(rows)
	hiddenByFilter := isEditedSnippetHiddenByFilter(lib, pg, rows)

	pageW := view.rootHandle.Bounds(c).W
	layout := computeSnippetsLayout(pageW)

	ui.Row(c.Key("snippets-page-" + viewID)).Bind(&view.rootHandle).Grow(1).MinWidth(0).MinHeight(0).
		AlignItems(ui.Stretch).Background(p.InsetFill()).Children(func() {
		if layout.singleCol {
			showForm := view.narrowShowForm && pg.form.mode != snippetFormEmpty
			if showForm {
				w.snippetsRightPane(c.Key("snippets-right"), p, view, viewID, layout, hiddenByFilter)
			} else {
				w.snippetsLeftPane(c.Key("snippets-left"), p, view, viewID, layout, pageW, rows)
			}
			return
		}
		w.snippetsLeftPane(c.Key("snippets-left"), p, view, viewID, layout, pageW, rows)
		w.snippetsRightPane(c.Key("snippets-right"), p, view, viewID, layout, hiddenByFilter)
	})
}

func (w *Workbench) snippetsLeftPane(c *ui.Context, p *theme.Palette, view *snippetsViewState, viewID string, layout snippetsLayoutMode, pageW float32, rows []snippetPageRow) {
	pg := &w.snippets.page
	padX := theme.Space12
	if layout.narrow {
		padX = theme.Space8
	}
	compactSeg := !layout.singleCol && layout.narrow || (layout.singleCol && pageW > 0 && pageW < theme.AIPanelWidth)

	col := ui.Column(c).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Background(p.InsetFill())
	if layout.singleCol {
		col.Grow(1)
	} else {
		col.Width(layout.leftW).Shrink(0).BorderWidth(0, theme.Hairline, 0, 0).BorderColor(p.Line)
	}
	col.Children(func() {
		ui.Column(c).Padding(theme.Space12, padX, theme.Space8, padX).Gap(theme.Space8).AlignItems(ui.Stretch).Children(func() {
			// Search, import and create snippets.
			ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				searchBox := ui.Row(c).Grow(1).MinWidth(0).Height(theme.SettingsSearchH).
					Padding(0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusM).
					Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Center)
				if view.searchHandle.Focused(c) {
					searchBox.BorderColor(p.Accent)
				}
				searchBox.Children(func() {
					ui.Icon(c, icons.Search).FontSize(theme.SearchInputIcon).TextColor(p.Text3).Shrink(0)
					in := ui.TextInputBase(c.Key("search-input"), &pg.query).Bind(&view.searchHandle).
						Grow(1).MinWidth(0).FontSize(theme.FontUI).TextColor(p.Text).
						Placeholder(locales.SnippetsPageSearchPlaceholder()).PlaceholderColor(p.Text3).
						Label(locales.SnippetsPageSearchPlaceholder())
					if pg.query != "" {
						IconButton{Icon: icons.Close, Label: locales.ActionClearResults(), Size: Compact, Quiet: true}.
							Build(c.Key("search-clear")).OnClick(func() {
							pg.query = ""
							view.searchHandle.Focus(c)
						})
					}
					if len(rows) > 0 {
						in.OnShortcut(0, ui.KeyDown, func() { w.stepSnippetSelection(view, rows, 1) })
						in.OnShortcut(0, ui.KeyUp, func() { w.stepSnippetSelection(view, rows, -1) })
					}
				})
				IconButton{
					Icon:     icons.RemoteUpload,
					Label:    locales.SnippetsImportTitle(),
					Framed:   true,
					Disabled: pg.saving || pg.importer != nil,
				}.Build(c.Key("snippets-import-btn")).OnClick(w.pickSnippetImportFile)
				IconButton{
					Icon:   icons.Add,
					Label:  locales.SnippetsPageNew(),
					Framed: true,
				}.Build(c.Key("snippets-new-btn")).OnClick(func() { w.requestNewSnippetIn(view) })
			})

			// Level segmented filter.
			w.snippetsLevelFilterControl(c.Key("level-filter"), p, compactSeg)

			// Language filter dropdown.
			w.snippetsLangFilterControl(c.Key("lang-filter"), p, viewID)

			// Problems collapsible warning banner.
			w.snippetsProblemsBanner(c.Key("problems"), p)

			// In narrow single-column mode, offer a direct return to an active unsaved draft.
			if layout.singleCol && (pg.dirty() || pg.form.mode == snippetFormNew) {
				draftBtn := ui.ButtonBase(c.Key("return-to-draft")).FillWidth().MinHeight(theme.PillHeight).
					Padding(theme.Space4, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).
					Justify(ui.Start).AlignItems(ui.Center).Background(p.Select).
					Label(locales.SnippetsReturnToDraft()).Cursor(ui.CursorPointer)
				if draftBtn.Hovered() || draftBtn.Pressed() {
					draftBtn.Background(p.Hover.Over(p.Select))
				}
				draftBtn.Children(func() {
					ui.Icon(c, icons.Edit).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
					ui.Text(c, locales.SnippetsReturnToDraft()).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).
						TextColor(p.AccentText).Grow(1).MinWidth(0).SingleLine()
					ui.Icon(c, icons.ChevronRight).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
				})
				draftBtn.OnClick(func() { view.narrowShowForm = true })
			}
		})

		ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)

		// Snippet list or empty state.
		w.snippetsListSection(c.Key("list-section"), p, view, rows, compactSeg, padX)
	})
}

type snippetSegment struct {
	text     string
	disabled bool
	tooltip  string
}

func snippetSegmented(c *ui.Context, p *theme.Palette, label string, selected *int, items []snippetSegment, compact bool, fillEqually bool, onSelect func(int)) ui.Element {
	parts := ui.SegmentedBase(c, selected, len(items))
	parts.Track.Label(label).Gap(theme.Space2).Padding(theme.Space2).
		Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line)
	if fillEqually {
		parts.Track.FillWidth()
	}
	padX := theme.Space10
	fontSize := theme.FontSmall
	if compact {
		padX = theme.Space4
		fontSize = theme.FontCaption
	}
	parts.Track.Children(func() {
		for i, it := range items {
			idx := i
			buildSeg := func(ctx *ui.Context) ui.Element {
				seg := parts.Segment(idx).Height(theme.PillHeight).Padding(0, padX).
					Radius(theme.RadiusS).MinWidth(0).Label(it.text)
				setButtonDisabled(seg, it.disabled)
				if it.disabled && it.tooltip != "" {
					seg.Description(it.tooltip)
				} else if it.tooltip != "" {
					seg.Tooltip(it.tooltip)
				}
				on := idx == *selected && !it.disabled
				hovered := !it.disabled && (seg.Hovered() || seg.Pressed())
				color := p.Text2
				switch {
				case it.disabled:
					color = p.Text3
				case on && hovered:
					seg.Background(p.Hover.Over(p.Select))
					color = p.AccentText
				case on:
					seg.Background(p.Select)
					color = p.AccentText
				case hovered:
					seg.Background(p.Hover)
				}
				seg.Children(func() {
					t := ui.Text(ctx, it.text).FontSize(fontSize).TextColor(color).SingleLine().MinWidth(0)
					if on {
						t.FontWeight(theme.WeightSemibold)
					}
				})
				if !it.disabled && onSelect != nil {
					seg.OnClick(func() { onSelect(idx) })
				}
				return seg
			}
			// A disabled segment does not receive tooltip hover in MyGo, so
			// wrap it in a non-disabled container carrying the tooltip.
			if it.disabled && it.tooltip != "" {
				wrap := ui.Row(c.Key("seg-tip-" + strconv.Itoa(idx))).AlignItems(ui.Stretch).MinWidth(0).Tooltip(it.tooltip)
				if fillEqually {
					wrap.Grow(1)
				}
				wrap.Children(func() {
					seg := buildSeg(c)
					if fillEqually {
						seg.Grow(1)
					}
				})
			} else {
				seg := buildSeg(c)
				if fillEqually {
					seg.Grow(1)
				}
			}
		}
	})
	return parts.Track
}

func (w *Workbench) snippetsLevelFilterControl(c *ui.Context, p *theme.Palette, compact bool) {
	pg := &w.snippets.page
	noWS := w.ws == nil
	if noWS && pg.levelFilter == snippetFilterProject {
		pg.levelFilter = snippetFilterAll
	}
	projTip := ""
	if noWS {
		projTip = locales.SnippetsProjectNeedWorkspace()
	}
	snippetSegmented(c, p, locales.SnippetsLevelFilterLabel(), &pg.levelFilter, []snippetSegment{
		{text: locales.SnippetsLevelAll()},
		{text: locales.SnippetsLevelUser()},
		{text: locales.SnippetsLevelProject(), disabled: noWS, tooltip: projTip},
		{text: locales.SnippetsLevelBuiltin()},
	}, compact, true, nil)
}

func (w *Workbench) snippetsLangFilterControl(c *ui.Context, p *theme.Palette, viewID string) {
	pg := &w.snippets.page
	curLabel := locales.SnippetsAllLanguages()
	if pg.langFilter != "" {
		curLabel = snippetLanguageName(pg.langFilter)
	}
	btn := snippetLanguageTrigger(c, p, locales.SnippetsLangFilterLabel(curLabel))
	btn.Label(locales.SnippetsLangFilterAccessible())
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID:        "snippets-lang-filter-" + viewID,
		At:        ui.AnchorBottomStart,
		Self:      ui.AnchorTopStart,
		MarginTop: theme.Space4,
		MinWidth:  theme.MenuMinWidth,
		MaxWidth:  theme.MenuMaxWidth,
		MaxHeight: theme.StatusMenuMaxHeight,
		OnClose:   func() { pg.langFilterSearch = "" },
	}, func() []menuEntry {
		return w.snippetLangFilterMenuEntries()
	})
}

func snippetLanguageTrigger(c *ui.Context, p *theme.Palette, display string) ui.Element {
	btn := ui.ButtonBase(c.Key("trigger")).FillWidth().Height(theme.ButtonHeight).
		Padding(0, theme.Space10).Gap(theme.Space6).Radius(theme.RadiusM).
		Background(p.Elev).Border(theme.Hairline, p.Line).Cursor(ui.CursorPointer)
	if btn.Hovered() || btn.Pressed() {
		btn.Background(p.Hover.Over(p.Elev))
	}
	btn.Children(func() {
		ui.Text(c, display).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	})
	return btn
}

func (w *Workbench) snippetLangFilterMenuEntries() []menuEntry {
	pg := &w.snippets.page
	lib := w.snippetLibrary()
	counts, total := snippetLanguageCounts(lib, pg.levelFilter, pg.query)
	entries := []menuEntry{
		{Search: &pg.langFilterSearch, Label: locales.SnippetsLangSearchPlaceholder()},
		{
			Label:    locales.SnippetsAllLanguages(),
			Note:     strconv.Itoa(total),
			Checked:  pg.langFilter == "",
			Selected: pg.langFilter == "",
			Do: func() {
				pg.langFilter = ""
				w.ensureSnippetsPageSelection()
			},
		},
	}
	var langEntries []menuEntry
	for _, lang := range snippets.Languages() {
		cnt, ok := counts[lang.ID]
		if !ok && lang.ID != pg.langFilter {
			continue
		}
		if !ok {
			cnt = countSnippetsForLanguage(lib, pg.levelFilter, pg.query, lang.ID)
		}
		id := lang.ID
		selected := pg.langFilter == id
		langEntries = append(langEntries, menuEntry{
			Label:      lang.Name,
			InlineNote: id,
			Note:       strconv.Itoa(cnt),
			Checked:    selected,
			Selected:   selected,
			Do: func() {
				pg.langFilter = id
				w.ensureSnippetsPageSelection()
			},
		})
	}
	if len(langEntries) > 0 {
		entries = append(entries, menuEntry{Sep: true})
		entries = append(entries, langEntries...)
	}
	return entries
}

func (w *Workbench) snippetsProblemsBanner(c *ui.Context, p *theme.Palette) {
	problems := w.snippetProblems()
	if len(problems) == 0 {
		return
	}
	pg := &w.snippets.page
	fileCount := countProblemFiles(problems)
	summary := locales.SnippetsProblemsSummary(fileCount)

	toggle := ui.ButtonBase(c.Key("toggle")).FillWidth().MinHeight(theme.PillHeight).
		Padding(theme.Space4, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).
		Justify(ui.Start).AlignItems(ui.Center).Background(p.WarnSoft).
		Label(summary).Expanded(pg.problemsExpanded).Cursor(ui.CursorPointer)
	if toggle.Hovered() || toggle.Pressed() {
		toggle.Background(p.Hover.Over(p.WarnSoft))
	}
	toggle.Children(func() {
		ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
		ui.Text(c, summary).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).
			TextColor(p.Warning).Grow(1).MinWidth(0).SingleLine()
		chev := icons.ChevronRight
		if pg.problemsExpanded {
			chev = icons.ChevronDown
		}
		ui.Icon(c, chev).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
	})
	toggle.OnClick(func() { pg.problemsExpanded = !pg.problemsExpanded })

	if !pg.problemsExpanded {
		return
	}
	ui.Scroll(c.Key("problems-list")).MaxHeight(theme.DialogListMax).
		Padding(theme.Space6, theme.ScrollbarGutter, theme.Space6, theme.Space8).
		Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
		Label(locales.SnippetsProblemsListLabel()).Children(func() {
		ui.Column(c).Gap(theme.Space6).AlignItems(ui.Stretch).Children(func() {
			for i, prob := range problems {
				filePath := prob.File
				fileLabel := filepath.Base(filePath)
				if filePath == "" {
					fileLabel = locales.SnippetsPageTitle()
				}
				errMsg := ""
				if prob.Err != nil {
					errMsg = prob.Err.Error()
				}
				ui.Row(c.Key("prob-" + strconv.Itoa(i))).Gap(theme.Space6).AlignItems(ui.Start).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
						header := fileLabel
						if prob.Name != "" {
							header = fileLabel + " · " + prob.Name
						}
						t := ui.Text(c, header).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
							TextColor(p.Text).SingleLine().MinWidth(0)
						if filePath != "" {
							t.Tooltip(filePath)
						}
						if errMsg != "" {
							ui.Text(c, errMsg).FontSize(theme.FontCaption).TextColor(p.Deleted)
						}
					})
					if filePath != "" && isSnippetFileName(filepath.Base(filePath)) {
						IconButton{
							Icon:  icons.OpenFile,
							Label: locales.SnippetsOpenFile(),
							Size:  Compact,
						}.Build(c.Key("open")).OnClick(func() {
							w.openSnippetSourceFile(filePath)
						})
					}
				})
			}
		})
	})
}

func (w *Workbench) stepSnippetSelection(view *snippetsViewState, rows []snippetPageRow, delta int) {
	if len(rows) == 0 {
		return
	}
	pg := &w.snippets.page
	cur := -1
	for i, r := range rows {
		if r.key == pg.selectedKey {
			cur = i
			break
		}
	}
	var next int
	switch {
	case cur < 0 && delta >= 0:
		next = 0
	case cur < 0:
		next = len(rows) - 1
	default:
		next = (cur + delta + len(rows)) % len(rows)
	}
	w.requestSelectSnippetIn(view, rows[next].snippet)
}

func (w *Workbench) snippetsListSection(c *ui.Context, p *theme.Palette, view *snippetsViewState, rows []snippetPageRow, compact bool, padX float32) {
	pg := &w.snippets.page
	if len(rows) == 0 {
		noCustom := (pg.levelFilter == snippetFilterUser || pg.levelFilter == snippetFilterProject || pg.levelFilter == snippetFilterAll) &&
			strings.TrimSpace(pg.query) == "" && !hasCustomSnippets(w.snippetLibrary(), pg.levelFilter)
		msg := locales.SnippetsEmptyFilter()
		if noCustom {
			msg = locales.SnippetsEmptyCustomHint()
		}
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Center().Padding(theme.Space20, theme.Space12).Gap(theme.Space10).Children(func() {
			ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center)
			if noCustom {
				textButton(c.Key("empty-new-snippet"), p, locales.SnippetsPageNew(), buttonPrimary).
					OnClick(func() { w.requestNewSnippetIn(view) })
			}
		})
		return
	}

	if shouldShowFirstUseBanner(w.snippetLibrary(), pg.levelFilter, pg.query, len(rows)) {
		ui.Column(c.Key("first-use-banner")).Shrink(0).
			Margin(theme.Space8, padX, theme.Space4, padX).
			Padding(theme.Space10).Gap(theme.Space8).
			Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line).
			AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, locales.SnippetsEmptyCustomHint()).FontSize(theme.FontSmall).TextColor(p.Text2)
			ui.Row(c).Justify(ui.Start).Children(func() {
				textButton(c.Key("first-use-new-snippet"), p, locales.SnippetsPageNew(), buttonPrimary).
					OnClick(func() { w.requestNewSnippetIn(view) })
			})
		})
	}

	if view.scrollGen != pg.scrollSelectedGen && pg.scrollSelectedKey != "" {
		for i, r := range rows {
			if r.key == pg.scrollSelectedKey {
				view.list.ScrollIntoView(i)
				break
			}
		}
		view.scrollGen = pg.scrollSelectedGen
	}

	view.list.Key = func(i int) any { return rows[i].key }
	listBox := ui.Column(c.Key("list-wrap")).Bind(&view.listHandle).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).
		Focusable().FocusRing(false)
	listBox.OnShortcut(0, ui.KeyDown, func() { w.stepSnippetSelection(view, rows, 1) })
	listBox.OnShortcut(0, ui.KeyUp, func() { w.stepSnippetSelection(view, rows, -1) })
	listBox.Children(func() {
		ui.List(c.Key("snippets-list"), &view.list, len(rows)).Grow(1).MinWidth(0).MinHeight(0).
			Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
			Label(locales.SnippetsListLabel()).Rows(func(row ui.ListRow) {
			rc := row.Context
			it := rows[row.Index]
			selected := pg.form.mode == snippetFormEdit && pg.selectedKey == it.key
			hovered := row.Hovered()

			rowBox := ui.Row(rc.Key(it.key + "-row")).FillWidth().Height(theme.OmniRowHeight).
				AlignItems(ui.Center).Radius(theme.RadiusS)
			switch {
			case selected && hovered:
				rowBox.Background(p.Hover.Over(p.Select))
			case selected:
				rowBox.Background(p.Select)
			case hovered:
				rowBox.Background(p.Hover)
			}

			trigColor, nameColor, badgeColor := p.Text, p.Text2, p.Text3
			if selected {
				trigColor, nameColor, badgeColor = p.AccentText, p.AccentText, p.AccentText
			}

			label := it.trigger
			if it.name != "" && it.name != it.trigger {
				label = it.trigger + " " + it.name
			}
			rowBox.Children(func() {
				btn := ui.ButtonBase(rc.Key(it.key)).FillWidth().Height(theme.OmniRowHeight).
					Justify(ui.Start).AlignItems(ui.Center).
					Padding(0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).
					FocusRing(false).Selected(selected).Background(ui.Transparent).Cursor(ui.CursorPointer).Label(label)
				if it.snippet.Description != "" {
					btn.Tooltip(it.snippet.Description)
				}
				btn.Children(func() {
					trig := ui.Text(rc, it.trigger).Font(theme.CodeFont).FontSize(theme.FontSmall).
						FontWeight(theme.WeightMedium).TextColor(trigColor).SingleLine().MinWidth(0)
					if compact {
						trig.MaxWidth(theme.GitLogHashWidth)
					} else {
						trig.MaxWidth(theme.GitMultiPushRemoteWidth)
					}
					trig.Shrink(0)
					ui.Text(rc, it.name).FontSize(theme.FontSmall).TextColor(nameColor).
						SingleLine().Grow(1).MinWidth(0)
					ui.Text(rc, it.levelLabel).FontSize(theme.FontCaption).TextColor(badgeColor).
						SingleLine().Shrink(0)
				})
				btn.OnClick(func() {
					w.requestSelectSnippetIn(view, it.snippet)
				})
			})
		})
	})
}

func (w *Workbench) snippetsRightPane(c *ui.Context, p *theme.Palette, view *snippetsViewState, viewID string, layout snippetsLayoutMode, hiddenByFilter bool) {
	pg := &w.snippets.page
	f := &pg.form
	if f.mode == snippetFormEmpty {
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Center().Padding(theme.Space24).Gap(theme.Space10).Children(func() {
			ui.Icon(c, icons.KindSnippet).FontSize(theme.EmptyIconSize).TextColor(p.Text3)
			ui.Text(c, locales.SnippetsEmptySelectHint()).FontSize(theme.FontUI).TextColor(p.Text2).TextAlign(ui.Center)
			textButton(c.Key("right-empty-new"), p, locales.SnippetsPageNew(), buttonPrimary).
				OnClick(func() { w.requestNewSnippetIn(view) })
		})
		return
	}

	readOnly := f.isBuiltin()
	dirs := w.snippetDirs()
	val := f.validate(dirs)
	padX := theme.Space24
	if layout.narrow {
		padX = theme.Space12
	}

	ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		if layout.singleCol {
			headerTitle := strings.TrimSpace(f.name)
			if headerTitle == "" {
				if f.mode == snippetFormNew {
					headerTitle = locales.SnippetsPageNew()
				} else {
					headerTitle = locales.SnippetsPageTitle()
				}
			}
			ui.Row(c.Key("narrow-header")).Shrink(0).MinHeight(theme.PanelHeadHeight).
				Padding(theme.Space4, padX).Gap(theme.Space8).AlignItems(ui.Center).
				BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Background(p.InsetFill()).Children(func() {
				IconButton{
					Icon:  icons.ArrowLeft,
					Label: locales.SnippetsBackToList(),
				}.Build(c.Key("back-to-list")).OnClick(func() {
					view.narrowShowForm = false
				})
				ui.Text(c, headerTitle).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).
					TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
			})
		}

		ui.Scroll(c.Key("form-scroll")).Grow(1).MinWidth(0).MinHeight(0).
			Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
			ui.Column(c).MaxWidth(theme.SettingsContentMax).MinWidth(0).Padding(theme.Space16, padX, theme.Space16, padX).
				Gap(theme.Space12).AlignItems(ui.Stretch).Children(func() {
				if readOnly {
					ui.Row(c.Key("readonly-hint")).Padding(theme.Space6, theme.Space10).Gap(theme.Space6).
						Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line).
						AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Info).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
						ui.Text(c, locales.SnippetsReadOnlyHint()).FontSize(theme.FontSmall).TextColor(p.Text2)
					})
				}
				if !readOnly && f.sourceMissing {
					ui.Row(c.Key("source-missing-hint")).Padding(theme.Space6, theme.Space10).Gap(theme.Space6).
						Radius(theme.RadiusM).Background(p.WarnSoft).Border(theme.Hairline, p.Warning).
						AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
						ui.Text(c, locales.SnippetsSourceMissingHint()).FontSize(theme.FontSmall).TextColor(p.Warning)
					})
				} else if !readOnly && hiddenByFilter && f.original != nil {
					ui.Row(c.Key("filtered-out-hint")).Padding(theme.Space6, theme.Space10).Gap(theme.Space6).
						Radius(theme.RadiusM).Background(p.WarnSoft).Border(theme.Hairline, p.Warning).
						AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Info).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
						ui.Text(c, locales.SnippetsFilteredOutHint(f.original.Name)).FontSize(theme.FontSmall).TextColor(p.Warning).Grow(1).MinWidth(0)
					})
				}

				// Name.
				w.snippetFormField(c.Key("field-name"), p, locales.SnippetsFieldName(), func() {
					showErr := !readOnly && val.nameErr != "" && (f.attempted || f.nameTouched || f.activeNameExistsErr() != "")
					in := w.snippetTextInput(c.Key("name-input"), p, &f.name, &view.nameHandle, locales.SnippetsFieldName(), locales.SnippetsNamePlaceholder(), readOnly, showErr)
					in.OnChange(func() {
						f.nameTouched = true
						f.draftRev++
					})
					if view.focusNamePending && !readOnly {
						view.focusNamePending = false
						w.focusControl(c, &view.nameHandle)
					}
					if showErr {
						ui.Text(c, val.nameErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
					}
				})

				// Triggers (chip input).
				w.snippetFormField(c.Key("field-triggers"), p, locales.SnippetsFieldTriggers(), func() {
					w.snippetTriggersControl(c.Key("triggers"), p, view, readOnly, val.prefixErr)
				})

				// Save Location.
				if !readOnly {
					w.snippetFormField(c.Key("field-location"), p, locales.SnippetsFieldLocation(), func() {
						w.snippetLocationControl(c.Key("location"), p, val.levelErr)
					})
				}

				// Applicable Languages.
				w.snippetFormField(c.Key("field-languages"), p, locales.SnippetsFieldLanguages(), func() {
					w.snippetLanguagesControl(c.Key("languages"), p, viewID, readOnly)
				})

				// Description.
				w.snippetFormField(c.Key("field-description"), p, locales.SnippetsFieldDescription(), func() {
					in := w.snippetTextInput(c.Key("desc-input"), p, &f.description, &view.descHandle, locales.SnippetsFieldDescription(), locales.SnippetsDescriptionPlaceholder(), readOnly, false)
					in.OnChange(func() { f.draftRev++ })
				})

				// Body editor + toolbar.
				w.snippetBodySection(c.Key("field-body"), p, view, viewID, readOnly, val.bodyErr != "")

				// Live preview + syntax validation.
				w.snippetPreviewSection(c.Key("field-preview"), p)
			})
		})

		ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
		w.snippetsFooterBar(c.Key("footer"), p, view, padX, readOnly, val)
	})
}

func (w *Workbench) snippetFormField(c *ui.Context, p *theme.Palette, label string, content func()) {
	ui.Column(c).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text2)
		content()
	})
}

func (w *Workbench) snippetTextInput(c *ui.Context, p *theme.Palette, value *string, handle *ui.Handle, label, placeholder string, readOnly, invalid bool) ui.Element {
	bg := p.Elev
	if readOnly {
		bg = p.Chrome
	}
	border := p.Line
	if invalid {
		border = p.Deleted
	} else if !readOnly && handle.Focused(c) {
		border = p.Accent
	}
	var in ui.Element
	ui.Row(c.Key("box")).MinWidth(0).Height(theme.ButtonHeight).Padding(0, theme.Space10).Radius(theme.RadiusM).
		Background(bg).Border(theme.Hairline, border).AlignItems(ui.Center).Children(func() {
		textColor := p.Text
		if readOnly {
			textColor = p.Text2
		}
		in = ui.TextInputBase(c.Key("in"), value).Bind(handle).Grow(1).MinWidth(0).
			FontSize(theme.FontUI).TextColor(textColor).CaretColor(p.Accent).
			Placeholder(placeholder).PlaceholderColor(p.Text3).
			Label(label).ReadOnly(readOnly).Disabled(readOnly)
	})
	return in
}

func (w *Workbench) snippetTriggersControl(c *ui.Context, p *theme.Palette, view *snippetsViewState, readOnly bool, prefixErr string) {
	f := &w.snippets.page.form
	if !readOnly && strings.Contains(f.prefixInput, ",") {
		f.consumePrefixComma()
	}
	hasLiveWS := !readOnly && containsWhitespace(f.prefixInput)
	showErr := !readOnly && (hasLiveWS || (prefixErr != "" && (f.attempted || f.prefixTouched)))

	bg := p.Elev
	if readOnly {
		bg = p.Chrome
	}
	border := p.Line
	if showErr {
		border = p.Deleted
	} else if !readOnly && view.prefixHandle.Focused(c) {
		border = p.Accent
	}

	ui.Row(c.Key("chip-box")).MinWidth(0).Wrap().MinHeight(theme.ButtonHeight).Padding(theme.Space3, theme.Space6).
		Gap(theme.Space4).Radius(theme.RadiusM).Background(bg).Border(theme.Hairline, border).
		AlignItems(ui.Center).Children(func() {
		for i, pref := range f.prefixes {
			idx := i
			tok := pref
			ui.Row(c.Key(fmt.Sprintf("chip-%d-%s", idx, tok))).Height(theme.ChipHeight).Padding(0, theme.Space4, 0, theme.Space8).
				Gap(theme.Space3).Radius(theme.RadiusS).Background(p.Chrome).Border(theme.Hairline, p.Line).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, tok).Font(theme.CodeFont).FontSize(theme.FontSmall).TextColor(p.Text).SingleLine()
				if !readOnly {
					IconButton{
						Icon:  icons.Close,
						Label: locales.SnippetsRemoveTrigger(tok),
						Size:  Compact,
						Quiet: true,
					}.Build(c.Key("rm")).OnClick(func() { f.removePrefixAt(idx) })
				}
			})
		}
		if !readOnly {
			in := ui.TextInputBase(c.Key("prefix-in"), &f.prefixInput).Bind(&view.prefixHandle).
				Grow(1).MinWidth(theme.GitLogHashWidth).Font(theme.CodeFont).FontSize(theme.FontUI).
				TextColor(p.Text).CaretColor(p.Accent).Placeholder(locales.SnippetsTriggerPlaceholder()).
				PlaceholderColor(p.Text3).Label(locales.SnippetsFieldTriggers())
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyBackspace && k.Mods == 0 && k.Text() == "" && len(f.prefixes) > 0 {
					f.removePrefixAt(len(f.prefixes) - 1)
					return true
				}
				return false
			})
			in.OnChange(func() {
				f.draftRev++
				if strings.Contains(f.prefixInput, ",") {
					f.consumePrefixComma()
				}
			})
			in.OnSubmit(func() { f.commitPrefixInput() })

			canAdd := f.prefixInput != "" && !containsWhitespace(f.prefixInput)
			IconButton{
				Icon:     icons.Add,
				Label:    locales.SnippetsAddTrigger(),
				Size:     Compact,
				Disabled: !canAdd,
			}.Build(c.Key("prefix-add")).OnClick(func() { f.commitPrefixInput() })
		}
	})
	if showErr {
		errText := prefixErr
		if hasLiveWS {
			errText = locales.SnippetsErrPrefixWhitespace()
		}
		ui.Text(c, errText).FontSize(theme.FontSmall).TextColor(p.Deleted)
	}
}

func (w *Workbench) snippetLocationControl(c *ui.Context, p *theme.Palette, levelErr string) {
	f := &w.snippets.page.form
	noWS := w.ws == nil
	// Reconcile any keyboard arrow change applied to f.levelSeg in the previous pass.
	if f.levelSeg == 1 && !noWS && f.level != snippets.LevelProject {
		f.setLevel(snippets.LevelProject)
	} else if f.levelSeg == 0 && f.level != snippets.LevelUser {
		f.setLevel(snippets.LevelUser)
	}
	f.levelSeg = snippetLevelToSeg(f.level)
	projTip := ""
	if noWS {
		projTip = locales.SnippetsProjectNeedWorkspace()
	}
	userTip := ""
	if w.opts.UserData == "" {
		userTip = locales.SnippetsErrUserDirUnavailable()
	}
	ui.Row(c).Justify(ui.Start).Children(func() {
		snippetSegmented(c.Key("loc-seg"), p, locales.SnippetsFieldLocation(), &f.levelSeg, []snippetSegment{
			{text: locales.SnippetsLevelUser(), disabled: w.opts.UserData == "", tooltip: userTip},
			{text: locales.SnippetsLevelProject(), disabled: noWS, tooltip: projTip},
		}, false, false, func(idx int) {
			if idx == 1 && !noWS {
				f.setLevel(snippets.LevelProject)
			} else if idx == 0 {
				f.setLevel(snippets.LevelUser)
			}
		})
	})
	if levelErr != "" {
		ui.Text(c, levelErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
	}
}

func (w *Workbench) snippetLanguagesControl(c *ui.Context, p *theme.Palette, viewID string, readOnly bool) {
	pg := &w.snippets.page
	f := &pg.form
	bg := p.Elev
	if readOnly {
		bg = p.Chrome
	}
	ui.Row(c.Key("lang-box")).MinWidth(0).Wrap().MinHeight(theme.ButtonHeight).Padding(theme.Space3, theme.Space6).
		Gap(theme.Space4).Radius(theme.RadiusM).Background(bg).Border(theme.Hairline, p.Line).
		AlignItems(ui.Center).Children(func() {
		if len(f.languages) == 0 {
			ui.Text(c, locales.SnippetsAllLanguagesPlaceholder()).FontSize(theme.FontUI).
				TextColor(p.Text3).Padding(0, theme.Space4)
		}
		for i, id := range f.languages {
			idx := i
			langID := id
			langName := snippetLanguageName(langID)
			ui.Row(c.Key(fmt.Sprintf("lang-chip-%d-%s", idx, langID))).Height(theme.ChipHeight).Padding(0, theme.Space4, 0, theme.Space8).
				Gap(theme.Space3).Radius(theme.RadiusS).Background(p.Chrome).Border(theme.Hairline, p.Line).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, langName).FontSize(theme.FontSmall).TextColor(p.Text).SingleLine()
				if !readOnly {
					IconButton{
						Icon:  icons.Close,
						Label: locales.SnippetsRemoveLanguage(langName),
						Size:  Compact,
						Quiet: true,
					}.Build(c.Key("rm")).OnClick(func() { f.removeLanguageAt(idx) })
				}
			})
		}
		if !readOnly {
			langPickerID := "snippets-lang-picker-" + viewID
			addBtn := IconButton{
				Icon:  icons.Add,
				Label: locales.SnippetsAddLanguage(),
				On:    !w.menu.ctx && w.menu.id == langPickerID,
				Size:  Compact,
			}.Build(c.Key("lang-add"))
			w.popupMenu(c, p, addBtn, popupMenuOptions{
				ID:        langPickerID,
				At:        ui.AnchorBottomStart,
				Self:      ui.AnchorTopStart,
				MarginTop: theme.Space4,
				MinWidth:  theme.SettingControl,
				MaxWidth:  theme.MenuMaxWidth,
				MaxHeight: theme.StatusMenuMaxHeight,
				OnClose:   func() { pg.langPickerSearch = "" },
			}, func() []menuEntry {
				return w.snippetLangPickerMenuEntries()
			})
		}
	})
	ui.Text(c, locales.SnippetsAllLanguagesHint()).FontSize(theme.FontCaption).TextColor(p.Text3)
}

func (w *Workbench) snippetLangPickerMenuEntries() []menuEntry {
	pg := &w.snippets.page
	f := &pg.form
	langs := snippets.Languages()
	entries := make([]menuEntry, 0, len(langs)+1)
	entries = append(entries, menuEntry{Search: &pg.langPickerSearch, Label: locales.SnippetsLangSearchPlaceholder()})
	for _, lang := range langs {
		id := lang.ID
		selected := slices.Contains(f.languages, id)
		entries = append(entries, menuEntry{
			Label:      lang.Name,
			InlineNote: id,
			Checked:    selected,
			Selected:   selected,
			KeepOpen:   true,
			Do: func() {
				f.toggleLanguage(id)
			},
		})
	}
	return entries
}

func (w *Workbench) snippetBodyOnInput(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown || w.keys == nil {
		return false
	}
	k, ok := editorInputKey(ev)
	if !ok {
		return false
	}
	if action, _ := w.keys.Resolve(keymap.Chord{k}, nil); action == "file.save" {
		if w.canSaveSnippetsPage() {
			w.saveSnippetsPage(nil)
		}
		return true
	}
	return false
}

func (w *Workbench) snippetBodySection(c *ui.Context, p *theme.Palette, view *snippetsViewState, viewID string, readOnly, invalid bool) {
	pg := &w.snippets.page
	f := &pg.form
	st := view.ensureBodyState(f, w.snippetBodyOnInput)
	st.Font = w.codeFont()
	st.TabSize = max(w.set.EditorTabSize, 1)
	if w.set.EditorInsertSpaces {
		st.Indent = editor.IndentSpaces
	} else {
		st.Indent = editor.IndentTabs
	}
	st.LineNumbers = editor.LineNumbersOn
	st.SoftWrap = true
	st.NoScrollPastEnd = true
	st.NoFolding = true
	st.ReadOnly = readOnly
	st.Theme = w.editorTheme(p)
	st.Label = locales.SnippetsFieldBody()
	st.Placeholder = locales.SnippetsBodyPlaceholder()
	f.syncBodyLanguage()

	hasFinal := bodyHasFinalCursor(f.bodyText())

	ui.Column(c).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
		// Label + Body toolbar.
		ui.Row(c).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, locales.SnippetsFieldBody()).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text2)
			ui.Spacer(c)

			// Insert placeholder IconButton.
			IconButton{
				Icon:     icons.Focus,
				Label:    locales.SnippetsInsertPlaceholder(),
				Disabled: readOnly,
			}.Build(c.Key("insert-placeholder")).OnClick(func() {
				f.insertPlaceholderIn(st)
				view.focusBodyPending = true
			})

			// Insert variable dropdown trigger (IconButton anchor).
			varMenuID := "snippets-var-picker-" + viewID
			varBtn := IconButton{
				Icon:     icons.KindType,
				Label:    locales.SnippetsInsertVariable(),
				On:       !w.menu.ctx && w.menu.id == varMenuID,
				Disabled: readOnly,
			}.Build(c.Key("insert-variable"))
			w.popupMenu(c, p, varBtn, popupMenuOptions{
				ID:        varMenuID,
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
				MinWidth:  theme.SettingControl,
				MaxWidth:  theme.MenuMaxWidth,
				MaxHeight: theme.StatusMenuMaxHeight,
				OnClose:   func() { pg.varSearch = "" },
			}, func() []menuEntry {
				return w.snippetVariableMenuEntries(view, st)
			})

			// Insert final cursor ($0) IconButton.
			finalDisabled := readOnly || hasFinal
			finalTip := locales.SnippetsInsertFinalCursor()
			if !readOnly && hasFinal {
				finalTip = locales.SnippetsFinalCursorExists()
			}
			buildFinalBtn := func() ui.Element {
				return IconButton{
					Icon:     icons.Skip,
					Label:    locales.SnippetsInsertFinalCursor(),
					Tooltip:  finalTip,
					Disabled: finalDisabled,
				}.Build(c.Key("insert-final"))
			}
			if !readOnly && hasFinal {
				ui.Row(c.Key("insert-final-tip")).Tooltip(finalTip).Children(func() {
					buildFinalBtn()
				})
			} else {
				buildFinalBtn().OnClick(func() {
					f.insertFinalCursorIn(st)
					view.focusBodyPending = true
				})
			}
		})

		// Code editor box whose height grows with line count up to CompletionDocMax.
		lineCount := max(1, st.Buffer.LineCount())
		edH := float32(lineCount)*st.Font.Size*theme.MergeLineHeight + theme.Space16
		edH = max(theme.GitGutterPreviewHeight, min(edH, theme.CompletionDocMax))

		border := p.Line
		if !readOnly && invalid {
			border = p.Deleted
		} else if !readOnly && view.bodyHandle.Focused(c) {
			border = p.Accent
		}
		ui.Column(c.Key("body-frame")).MinWidth(0).Height(edH).Radius(theme.RadiusM).
			Background(p.InsetFill()).Border(theme.Hairline, border).AlignItems(ui.Stretch).Clip().Children(func() {
			editor.View(c.Key("body-editor"), st).Bind(&view.bodyHandle).Grow(1).MinHeight(0).MinWidth(0)
		})
		if view.focusBodyPending && !readOnly {
			view.focusBodyPending = false
			w.focusControl(c, &view.bodyHandle)
		}
	})
}

func (w *Workbench) snippetVariableMenuEntries(view *snippetsViewState, st *editor.State) []menuEntry {
	pg := &w.snippets.page
	vars := snippets.Variables()
	entries := make([]menuEntry, 0, len(vars)+1)
	entries = append(entries, menuEntry{Search: &pg.varSearch, Label: locales.SnippetsSearchVariables()})
	for _, v := range vars {
		name := v
		entries = append(entries, menuEntry{
			Label: name,
			Note:  "${" + name + "}",
			Do: func() {
				pg.form.insertVariableIn(st, name)
				if view != nil {
					view.focusBodyPending = true
				}
			},
		})
	}
	return entries
}

func (w *Workbench) snippetPreviewSection(c *ui.Context, p *theme.Palette) {
	previewText, syntaxErr := w.snippetPreviewResult()
	ui.Column(c).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, locales.SnippetsFieldPreview()).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text2)
		if syntaxErr != nil {
			ui.Row(c.Key("syntax-err")).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0)
				ui.Text(c, locales.SnippetsSyntaxError(syntaxErr.Error())).FontSize(theme.FontSmall).TextColor(p.Deleted)
			})
		}
		ui.Scroll(c.Key("preview-scroll")).MinWidth(0).MinHeight(theme.LSPFormAreaHeight).MaxHeight(theme.AIInputMaxHeight).
			Padding(theme.Space8, theme.ScrollbarGutter, theme.Space8, theme.Space10).
			Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line).
			Label(locales.SnippetsFieldPreview()).Children(func() {
			if previewText == "" {
				ui.Text(c, locales.SnippetsPreviewEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
			} else {
				ui.Text(c, previewText).Font(theme.CodeFont).FontSize(theme.FontSmall).TextColor(p.Text)
			}
		})
	})
}

func (w *Workbench) snippetsFooterBar(c *ui.Context, p *theme.Palette, view *snippetsViewState, padX float32, readOnly bool, val snippetFormValidation) {
	pg := &w.snippets.page
	f := &pg.form
	ui.Row(c).MinWidth(0).Padding(theme.Space10, padX).Gap(theme.Space8).AlignItems(ui.Center).Wrap().Shrink(0).
		Background(p.InsetFill()).Children(func() {
		if readOnly {
			ui.Spacer(c)
			setButtonDisabled(
				textButton(c.Key("copy-as-user"), p, locales.SnippetsCopyAsUser(), buttonPrimary),
				w.opts.UserData == "",
			).OnClick(func() { w.copyBuiltinAsUserSnippetIn(view) })
			return
		}

		isExisting := f.mode == snippetFormEdit && f.original != nil && !f.sourceMissing
		// Delete IconButton.
		IconButton{
			Icon:     icons.Delete,
			Label:    locales.SnippetsActionDelete(),
			Danger:   true,
			Disabled: !isExisting || pg.saving,
		}.Build(c.Key("snippet-delete")).OnClick(w.askDeleteSnippet)

		// Duplicate IconButton (enabled only when backed by a saved baseline).
		canDup := isExisting && !pg.saving
		IconButton{
			Icon:     icons.Copy,
			Label:    locales.SnippetsActionDuplicate(),
			Disabled: !canDup,
		}.Build(c.Key("snippet-duplicate")).OnClick(func() { w.requestDuplicateSnippetIn(view) })

		// Open in file IconButton (for snippets backed by a file).
		sourceFile := ""
		if isExisting {
			sourceFile = f.original.File
		}
		IconButton{
			Icon:     icons.CodeFile,
			Label:    locales.SnippetsActionOpenInFile(),
			Disabled: sourceFile == "",
		}.Build(c.Key("snippet-open-file")).OnClick(func() {
			w.openSnippetSourceFile(sourceFile)
		})

		ui.Spacer(c)

		// Revert text button.
		setButtonDisabled(
			textButton(c.Key("snippet-revert"), p, locales.SnippetsActionRevert(), buttonNormal),
			!pg.dirty() || pg.saving,
		).OnClick(w.revertSnippetsForm)

		// Save primary button.
		canSave := pg.dirty() && val.valid() && !pg.saving
		setButtonDisabled(
			textButton(c.Key("snippet-save"), p, locales.ActionSave(), buttonPrimary),
			!canSave,
		).OnClick(func() { w.saveSnippetsPage(nil) })
	})
}

// --- Modal dialogs for unsaved changes & conflicts ---

func (w *Workbench) snippetsPageDialogsView(c *ui.Context, p *theme.Palette) {
	w.snippetsUnsavedDialogView(c, p)
	w.snippetsConflictDialogView(c, p)
	w.snippetImportView(c, p)
}

func (w *Workbench) snippetsUnsavedDialogView(c *ui.Context, p *theme.Palette) {
	pg := &w.snippets.page
	u := pg.unsaved
	if u == nil {
		return
	}
	if pg.form.sessionID != u.sessionID {
		pg.unsaved = nil
		return
	}
	canSave := w.canSaveSnippetsPage()
	ui.DialogBase(c.Key("snippets-unsaved"), &u.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).Padding(theme.Space20).Gap(theme.Space8).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleAlertDialog).Label(locales.SnippetsUnsavedTitle())
		panel.Children(func() {
			ui.Text(c, locales.SnippetsUnsavedTitle()).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			ui.Text(c, locales.SnippetsUnsavedBody()).FontSize(theme.FontUI).TextColor(p.Text2)
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space12, 0, 0, 0).Children(func() {
				textButton(c.Key("unsaved-discard"), p, locales.ActionDontSave(), buttonDanger).OnClick(func() {
					next := u.next
					pg.unsaved = nil
					if pg.form.sourceMissing {
						pg.selectedKey = ""
						pg.form.clear()
					} else {
						pg.form.revert()
					}
					if next != nil {
						next()
					}
				})
				ui.Spacer(c)
				cancelBtn := textButton(c.Key("unsaved-cancel"), p, locales.ActionCancel(), buttonNormal)
				if !canSave {
					cancelBtn.AutoFocus()
				}
				cancelBtn.OnClick(func() { pg.unsaved = nil })

				saveBtn := setButtonDisabled(textButton(c.Key("unsaved-save"), p, locales.ActionSave(), buttonPrimary), !canSave)
				if canSave {
					saveBtn.AutoFocus()
				}
				saveBtn.OnClick(func() {
					next := u.next
					originSession := u.sessionID
					pg.unsaved = nil
					w.saveSnippetsPageInternal(false, false, false, false, func(ok bool) {
						if !ok || next == nil || pg.form.sessionID != originSession {
							return
						}
						if pg.dirty() {
							w.guardSnippetsUnsaved(next)
							return
						}
						next()
					})
				})
			})
		})
	})
	if !u.open && pg.unsaved == u {
		pg.unsaved = nil
	}
}

func (w *Workbench) reloadSnippetFromConflict() {
	pg := &w.snippets.page
	cf := pg.conflict
	pg.conflict = nil
	if cf == nil || pg.form.sessionID != cf.sessionID {
		return
	}
	orig := cf.original
	snap := pg.form.draftSnapshot()
	pg.reloadSelect = &pendingSnippetSelect{
		target:    snippetTarget{level: orig.Level, file: orig.File, name: orig.Name},
		sessionID: pg.form.sessionID,
		snapshot:  &snap,
	}
	w.reloadSnippets()
}

func (w *Workbench) snippetsConflictDialogView(c *ui.Context, p *theme.Palette) {
	pg := &w.snippets.page
	cf := pg.conflict
	if cf == nil {
		return
	}
	if pg.form.sessionID != cf.sessionID {
		pg.conflict = nil
		return
	}
	canSaveNew := !pg.saving && pg.form.mode != snippetFormEmpty && !pg.form.isBuiltin()
	ui.DialogBase(c.Key("snippets-conflict"), &cf.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).Padding(theme.Space20).Gap(theme.Space8).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleAlertDialog).Label(locales.SnippetsConflictTitle())
		panel.Children(func() {
			ui.Text(c, locales.SnippetsConflictTitle()).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			ui.Text(c, locales.SnippetsConflictBody()).FontSize(theme.FontUI).TextColor(p.Text2)
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space12, 0, 0, 0).Children(func() {
				textButton(c.Key("conflict-cancel"), p, locales.ActionCancel(), buttonNormal).
					AutoFocus().OnClick(func() { pg.conflict = nil })
				ui.Spacer(c)
				textButton(c.Key("conflict-reload"), p, locales.SnippetsConflictReload(), buttonNormal).
					OnClick(w.reloadSnippetFromConflict)
				setButtonDisabled(
					textButton(c.Key("conflict-save-new"), p, locales.SnippetsConflictSaveAsNew(), buttonPrimary),
					!canSaveNew,
				).OnClick(w.saveSnippetsPageAsNew)
			})
		})
	})
	if !cf.open && pg.conflict == cf {
		pg.conflict = nil
	}
}
