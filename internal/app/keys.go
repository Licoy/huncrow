package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) rebuildKeymap() {
	preset := keymap.Preset(w.set.WorkbenchKeymap)
	goos, path := w.goos, w.keybindingsPath()
	w.keymapGen++
	gen := w.keymapGen
	load := func() (*keymap.Keymap, bool) {
		var bindings []keymap.Binding
		var err error
		if path != "" {
			bindings, err = keymap.LoadUser(path)
		}
		keys := keymap.New(goos, keymap.PresetDefaults(preset, goos), bindings)
		return keys, err != nil || len(keys.Warnings()) > 0
	}
	apply := func(keys *keymap.Keymap, invalid bool) {
		if gen != w.keymapGen || w.shutDown {
			return
		}
		w.keys, w.keyIdx = keys, indexKeys(keys, goos)
		w.pending = nil
		w.modifierChord, w.modifierChordTab = modifierChordState{}, nil
		w.doubleShift.cancel()
		if invalid {
			w.toast(locales.KeybindingsInvalid())
		}
		w.rebuildAppMenu()
	}
	if w.win == nil {
		apply(load())
		return
	}
	go func() {
		keys, invalid := load()
		w.update(func() { apply(keys, invalid) })
	}()
}

// Shortcut is the first binding of an action in the keymap, as the views
// show it: in a tooltip, a menu or a key cap.
type Shortcut struct {
	// Mods and Key are the chord's first key press in MyGo's terms.
	Mods ui.Modifiers
	Key  ui.Key
	// Text is the whole chord as the platform writes it: "⌘S" on macOS,
	// "Ctrl+K S" elsewhere.
	Text string
	// Single reports that the chord is one key press, which a menu item
	// or assistive technology can name.
	Single bool
}

// IsZero reports whether s names no key: its action has no binding.
func (s Shortcut) IsZero() bool { return s.Text == "" }

// String returns s as the platform writes it.
func (s Shortcut) String() string { return s.Text }

// chordTimeout is how long the first key of a two-key chord waits for the
// second.
const chordTimeout = 1500 * time.Millisecond

// keyCodes are the keymap's key codes of MyGo's keys.
var keyCodes = map[ui.Key]string{
	ui.KeyA: "a", ui.KeyB: "b", ui.KeyC: "c", ui.KeyD: "d", ui.KeyE: "e", ui.KeyF: "f", ui.KeyG: "g",
	ui.KeyH: "h", ui.KeyI: "i", ui.KeyJ: "j", ui.KeyK: "k", ui.KeyL: "l", ui.KeyM: "m", ui.KeyN: "n",
	ui.KeyO: "o", ui.KeyP: "p", ui.KeyQ: "q", ui.KeyR: "r", ui.KeyS: "s", ui.KeyT: "t", ui.KeyU: "u",
	ui.KeyV: "v", ui.KeyW: "w", ui.KeyX: "x", ui.KeyY: "y", ui.KeyZ: "z",
	ui.Key0: "0", ui.Key1: "1", ui.Key2: "2", ui.Key3: "3", ui.Key4: "4",
	ui.Key5: "5", ui.Key6: "6", ui.Key7: "7", ui.Key8: "8", ui.Key9: "9",
	ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]",
	ui.KeyBackslash: `\`, ui.KeySemicolon: ";", ui.KeyQuote: "'", ui.KeyComma: ",",
	ui.KeyPeriod: ".", ui.KeySlash: "/", ui.KeyBackquote: "`",
	ui.KeyF1: "f1", ui.KeyF2: "f2", ui.KeyF3: "f3", ui.KeyF4: "f4", ui.KeyF5: "f5", ui.KeyF6: "f6",
	ui.KeyF7: "f7", ui.KeyF8: "f8", ui.KeyF9: "f9", ui.KeyF10: "f10", ui.KeyF11: "f11", ui.KeyF12: "f12",
	ui.KeyEnter: "enter", ui.KeyEscape: "escape", ui.KeyTab: "tab", ui.KeySpace: "space",
	ui.KeyBackspace: "backspace", ui.KeyDelete: "delete", ui.KeyInsert: "insert",
	ui.KeyUp: "up", ui.KeyDown: "down", ui.KeyLeft: "left", ui.KeyRight: "right",
	ui.KeyHome: "home", ui.KeyEnd: "end", ui.KeyPageUp: "pageup", ui.KeyPageDown: "pagedown",
}

// uiKeys are MyGo's keys of the keymap's key codes.
var uiKeys = func() map[string]ui.Key {
	m := make(map[string]ui.Key, len(keyCodes))
	for k, code := range keyCodes {
		m[code] = k
	}
	return m
}()

// modPairs pairs the keymap's modifiers with MyGo's.
var modPairs = [...]struct {
	km keymap.Mods
	ui ui.Modifiers
}{{keymap.Ctrl, ui.Ctrl}, {keymap.Alt, ui.Alt}, {keymap.Shift, ui.Shift}, {keymap.Meta, ui.Super}}

// chordKey returns the keymap's key of a key press, false for a key the
// keymap cannot bind, as a modifier alone.
func chordKey(mods ui.Modifiers, key ui.Key) (keymap.Key, bool) {
	code, ok := keyCodes[key]
	if !ok {
		return keymap.Key{}, false
	}
	return keymap.Key{Mods: keymapMods(mods), Code: code}, true
}

func keymapMods(mods ui.Modifiers) (out keymap.Mods) {
	for _, p := range modPairs {
		if mods&p.ui != 0 {
			out |= p.km
		}
	}
	return out
}

// uiKey returns the key press of a keymap's key, false for a key MyGo has
// no name for, as F13.
func uiKey(k keymap.Key) (ui.Modifiers, ui.Key, bool) {
	key, ok := uiKeys[k.Code]
	if !ok {
		return 0, ui.KeyUnknown, false
	}
	var m ui.Modifiers
	for _, p := range modPairs {
		if k.Mods&p.km != 0 {
			m |= p.ui
		}
	}
	return m, key, true
}

// keyPress is a key press the window listens for.
type keyPress struct {
	mods ui.Modifiers
	key  ui.Key
	km   keymap.Key
}

type scopedKeyPress struct {
	keyPress
	when string
}

// keyIndex lists the key presses of the keymap's chords: their first keys,
// and the keys that complete a chord after each first key. Bindings with a
// When condition wait for the view whose focus it names: tree lists the
// first keys of those of the file tree (treeFocus), commit those of the
// commit box (commitFocus).
type keyIndex struct {
	firsts     []keyPress
	then       map[keymap.Key][]scopedKeyPress
	tree       []keyPress
	commit     []keyPress
	gitChanges []keyPress
	merge      []keyPress
	diff       []keyPress
	aiInput    []keyPress
	terminal   []keyPress
}

// treeFocus is the When condition of the file tree's bindings,
// commitFocus the commit box's.
const (
	treeFocus       = "treeFocus"
	commitFocus     = "gitCommitFocus"
	gitChangesFocus = "gitChangesFocus"
	mergeFocus      = "mergeFocus"
	diffFocus       = "diffFocus"
	aiInputFocus    = "aiInputFocus"
	terminalFocus   = "terminalFocus"
)

func indexKeys(k *keymap.Keymap, goos string) keyIndex {
	idx := keyIndex{then: map[keymap.Key][]scopedKeyPress{}}
	seen := map[keymap.Key]bool{}
	seenTree := map[keymap.Key]bool{}
	seenCommit := map[keymap.Key]bool{}
	seenChanges := map[keymap.Key]bool{}
	seenMerge := map[keymap.Key]bool{}
	seenDiff := map[keymap.Key]bool{}
	seenAIInput := map[keymap.Key]bool{}
	seenTerminal := map[keymap.Key]bool{}
	for _, b := range k.Bindings() {
		chord, err := keymap.Parse(b.Keys, goos)
		if err != nil || len(chord) == 0 {
			continue
		}
		m, key, ok := uiKey(chord[0])
		if !ok {
			continue
		}
		appendThen := func(first, second keymap.Key, when string) {
			if tm, tkey, ok := uiKey(second); ok &&
				!slices.ContainsFunc(idx.then[first], func(p scopedKeyPress) bool { return p.km == second && p.when == when }) {
				idx.then[first] = append(idx.then[first], scopedKeyPress{keyPress: keyPress{tm, tkey, second}, when: when})
			}
		}
		appendScopedChord := func(dst *[]keyPress, seen map[keymap.Key]bool, when string) {
			if !seen[chord[0]] {
				seen[chord[0]] = true
				*dst = append(*dst, keyPress{m, key, chord[0]})
			}
			if len(chord) > 1 {
				appendThen(chord[0], chord[1], when)
			}
		}
		switch b.When {
		case "":
		case mergeFocus:
			appendScopedChord(&idx.merge, seenMerge, b.When)
			continue
		case diffFocus:
			appendScopedChord(&idx.diff, seenDiff, b.When)
			continue
		case treeFocus:
			if len(chord) == 1 && !seenTree[chord[0]] {
				seenTree[chord[0]] = true
				idx.tree = append(idx.tree, keyPress{m, key, chord[0]})
			}
			continue
		case gitChangesFocus:
			if len(chord) == 1 && !seenChanges[chord[0]] {
				seenChanges[chord[0]] = true
				idx.gitChanges = append(idx.gitChanges, keyPress{m, key, chord[0]})
			}
			continue
		case commitFocus:
			if len(chord) == 1 && !seenCommit[chord[0]] {
				seenCommit[chord[0]] = true
				idx.commit = append(idx.commit, keyPress{m, key, chord[0]})
			}
			continue
		case aiInputFocus:
			if len(chord) == 1 && !seenAIInput[chord[0]] {
				seenAIInput[chord[0]] = true
				idx.aiInput = append(idx.aiInput, keyPress{m, key, chord[0]})
			}
			continue
		case terminalFocus:
			if len(chord) == 1 && !seenTerminal[chord[0]] {
				seenTerminal[chord[0]] = true
				idx.terminal = append(idx.terminal, keyPress{m, key, chord[0]})
			}
			continue
		default:
			// Bindings of views still to come.
			continue
		}
		if !seen[chord[0]] {
			seen[chord[0]] = true
			idx.firsts = append(idx.firsts, keyPress{m, key, chord[0]})
		}
		if len(chord) > 1 {
			appendThen(chord[0], chord[1], "")
		}
	}
	return idx
}

// shortcut returns the first binding of action, the zero Shortcut when it
// has none.
func (w *Workbench) shortcut(action string) Shortcut {
	keys := w.keys.KeysFor(action)
	if len(keys) == 0 || len(keys[0]) == 0 {
		return Shortcut{}
	}
	chord := keys[0]
	m, key, _ := uiKey(chord[0])
	return Shortcut{Mods: m, Key: key, Text: keymap.Format(chord, w.goos), Single: len(chord) == 1}
}

func (w *Workbench) treeFocused(c *ui.Context) bool {
	if c == nil || w.view != viewFiles || !w.leftOpen {
		return false
	}
	if w.tree.paneHandle.FocusWithin(c) || w.tree.state.List.FocusWithin(c) {
		return true
	}
	return w.tree.edit != nil && w.tree.edit.input.FocusWithin(c)
}

func (w *Workbench) aiInputFocused(c *ui.Context) bool {
	if c == nil || !w.aiOpen {
		return false
	}
	return w.ai.inputBoxHandle.FocusWithin(c) || w.ai.inputHandle.FocusWithin(c)
}

func (w *Workbench) commitBoxFocused(c *ui.Context) bool {
	if c == nil || w.view != viewGit || !w.leftOpen {
		return false
	}
	return w.git.msgInput.FocusWithin(c)
}

func (w *Workbench) gitLogFocused(c *ui.Context) bool {
	return c != nil && w.bottomOpen && w.section == sectionGitLog && w.git.log.pane.FocusWithin(c)
}

// hasDiffFocus reports whether keyboard focus is inside the active
// single-file diff tab's content area (the diff editor or its toolbar).
func (w *Workbench) hasDiffFocus(c *ui.Context) bool {
	t := w.activeTab()
	if t == nil || t.kind != kindDiff || t.diff == nil || t.diff.switching || t.diff.err != "" || t.diff.notText || t.diff.st == nil || t.diff.mode == diffCompare {
		return false
	}
	if w.bottomOpen && w.bottomMax {
		return false
	}
	if w.hasModalOrOverlay() {
		return false
	}
	if c == nil || t.group < 0 || t.group >= len(w.editorHandles) {
		return false
	}
	if w.treeFocused(c) || w.gitChangesFocused(c) || w.commitBoxFocused(c) || w.aiInputFocused(c) || w.termFocused(c) || w.gitLogFocused(c) {
		return false
	}
	return w.editorHandles[t.group].FocusWithin(c)
}

// declareKeys listens for the keymap's key presses wherever the focus is:
// the first keys of its chords, and while a chord waits for its second
// key, the keys that complete it. The editor hears its keys first, in
// editorInput; while a terminal has the focus, keys go to terminal.Options.OnKey
// so only PassToApp chords reach the workbench.
func (w *Workbench) declareKeys(c *ui.Context) {
	clear(w.windowShortcutKeys)
	if w.chordExpired() {
		w.pending = nil
	}
	if w.hasModalDialog() || w.termHasFocus && !w.omni.open {
		return
	}
	// Window registrations can take a key before the focused editor sees
	// it. In Vim command mode, the editor routes both app and Vim keys.
	focused := w.focusedEditorTab(c)
	v := w.vimViewFor(focused)
	if v != nil && v.commandMode() {
		if len(w.pending) != 0 {
			c.After(time.Until(w.pendingAt.Add(chordTimeout)))
		}
		return
	}
	// Route an app chord's tail through the focused editor. Window actions
	// run after text input and cannot claim text already delivered with a key.
	editorTakesTail := func(k keymap.Key) bool {
		if focused == nil || len(w.pending) != 1 {
			return false
		}
		action, _ := w.keys.Resolve(keymap.Chord{w.pending[0], k}, keymap.Context{"editorFocus": true})
		return action != ""
	}
	vimPrompt := w.focusedVimPrompt(c)
	for _, p := range w.keyIdx.firsts {
		if _, control := keymap.VimControl(p.km); vimPrompt && control {
			continue
		}
		if editorTakesTail(p.km) {
			continue
		}
		w.declareWindowKey(c, p)
	}
	hasMerge := false
	if t := w.activeTab(); t != nil && t.merge != nil && !w.omni.open {
		hasMerge = true
		for _, p := range w.keyIdx.merge {
			if !slices.ContainsFunc(w.keyIdx.firsts, func(f keyPress) bool { return f.km == p.km }) {
				w.declareWindowKey(c, p)
			}
		}
	}
	hasDiff := w.hasDiffFocus(c)
	if hasDiff {
		for _, p := range w.keyIdx.diff {
			if !slices.ContainsFunc(w.keyIdx.firsts, func(f keyPress) bool { return f.km == p.km }) {
				w.declareWindowKey(c, p)
			}
		}
	}
	if len(w.pending) == 1 {
		var seenThen []keymap.Key
		for _, p := range w.keyIdx.then[w.pending[0]] {
			if _, control := keymap.VimControl(p.km); vimPrompt && control {
				continue
			}
			if editorTakesTail(p.km) {
				continue
			}
			if p.when != "" && !(p.when == mergeFocus && hasMerge) && !(p.when == diffFocus && hasDiff) {
				continue
			}
			if slices.ContainsFunc(w.keyIdx.firsts, func(f keyPress) bool { return f.mods == p.mods && f.key == p.key }) ||
				slices.Contains(seenThen, p.km) {
				continue
			}
			seenThen = append(seenThen, p.km)
			w.declareWindowKey(c, p.keyPress)
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() { w.pending = nil })
		if remaining := time.Until(w.pendingAt.Add(chordTimeout)); remaining > 0 {
			c.After(remaining)
		}
	}
}

func (w *Workbench) declareWindowKey(c *ui.Context, p keyPress) {
	if w.windowShortcutKeys == nil {
		w.windowShortcutKeys = make(map[keymap.Key]bool)
	}
	w.windowShortcutKeys[p.km] = true
	c.OnWindowShortcut(p.mods, p.key, func() { w.pressWindow(c, p.km) })
}

// A registered window shortcut bypasses the editor's KeyDown handler. Its
// companion text can still arrive before MyGo dispatches the action.
func (w *Workbench) claimWindowKeyText(c *ui.Context, ev ui.InputEvent) {
	k, ok := editorInputKey(ev)
	if !ok || !w.windowShortcutKeys[k] {
		return
	}
	t := w.focusedEditorTab(c)
	if t == nil {
		return
	}
	if len(w.pending) == 1 && !w.chordExpired() {
		if action, _ := w.keys.Resolve(keymap.Chord{w.pending[0], k}, nil); action != "" {
			w.claimEditorKeyText(t)
			return
		}
	}
	if action, pending := w.keys.Resolve(keymap.Chord{k}, nil); action != "" || pending {
		w.claimEditorKeyText(t)
	}
}

func (w *Workbench) chordExpired() bool {
	return len(w.pending) > 0 && time.Since(w.pendingAt) >= chordTimeout
}

// press resolves a key press against the keymap, with the chord's first
// key when one waits, and runs the action it completes. It reports whether
// the press was the keymap's: an action's key, or the first of a chord.
func (w *Workbench) press(k keymap.Key, inEditor bool) bool {
	return w.pressContext(k, inEditor, !inEditor && w.termHasFocus && !w.omni.open)
}

func (w *Workbench) pressWindow(c *ui.Context, k keymap.Key) bool {
	if _, control := keymap.VimControl(k); control && w.focusedVimPrompt(c) {
		return false
	}
	if v := w.vimCommandView(w.focusedEditorTab(c)); v != nil && w.vimControlInput(v, k) {
		return true
	}
	return w.pressContextWith(c, k, keyScope{inTerminal: w.termHasFocus && !w.omni.open})
}

type keyScope struct {
	editor               *docTab
	inEditor, inTerminal bool
}

func (w *Workbench) pressContext(k keymap.Key, inEditor, inTerminal bool) bool {
	scope := keyScope{inEditor: inEditor, inTerminal: inTerminal}
	if inEditor {
		scope.editor = w.activeTab()
	}
	return w.pressContextWith(nil, k, scope)
}

func (w *Workbench) pressContextWith(c *ui.Context, k keymap.Key, scope keyScope) bool {
	if w.hasModalDialog() {
		return false
	}
	w.doubleShift.cancel()
	t := w.activeTab()
	ctx := keymap.Context{
		"editorFocus": scope.inEditor,
		treeFocus:     false,
		mergeFocus:    t != nil && t.merge != nil && !w.omni.open,
		diffFocus:     !scope.inEditor && !scope.inTerminal && w.hasDiffFocus(c),
		terminalFocus: scope.inTerminal,
	}
	if w.chordExpired() {
		w.pending = nil
	}
	if len(w.pending) > 0 {
		chord := append(slices.Clone(w.pending), k)
		w.pending = nil
		if action, _ := w.keys.Resolve(chord, ctx); action != "" {
			w.claimEditorKeyText(scope.editor)
			w.run(action)
			return true
		}
		// The keymap took the chord's first key from the editor: give
		// the editor its own chord.
		if t := scope.editor; t != nil && t.st != nil && len(chord) == 2 && runEditorChord(t.st, chord[0], chord[1]) {
			w.claimEditorKeyText(t)
			return true
		}
	}
	action, pending := w.keys.Resolve(keymap.Chord{k}, ctx)
	switch {
	case action != "":
		w.claimEditorKeyText(scope.editor)
		w.run(action)
		return true
	case pending:
		w.claimEditorKeyText(scope.editor)
		w.pending, w.pendingAt = keymap.Chord{k}, time.Now()
		return true
	}
	return false
}

func (w *Workbench) claimEditorKeyText(t *docTab) {
	if t != nil {
		w.suppressEditorText = t
	}
}

// editorInput sees the active editor's input before the editor.
func (w *Workbench) editorInput(ev ui.InputEvent) bool {
	return w.editorInputFor(w.activeTab(), ev)
}

// editorInputFor sees t's editor input before the editor: right-click /
// macOS Ctrl-click / Shift+F10 / Menu key open Huncrow's custom-drawn context
// menu (suppressing MyGo's native NSMenu), keymap chords run their actions,
// and the rest are the editor's.
func (w *Workbench) editorInputFor(t *docTab, ev ui.InputEvent) bool {
	if ev.Kind == ui.InputText && t != nil && w.suppressEditorText == t {
		return true
	}
	if t != nil && w.editorDragInput(t, ev) {
		return true
	}
	w.cancelVimInput(t, ev)
	v := w.vimInputView(t, ev.Kind)
	if v != nil && w.vimInputFirst(v, ev) {
		return true
	}
	if w.editorModifierChord(t, ev) {
		return true
	}
	if ev.Kind == ui.InputPointerDown && (ev.Button == 1 || (w.goos == "darwin" && ev.Button == 0 && ev.Mods&ui.Ctrl != 0)) {
		if t != nil && t.st != nil {
			w.openPointerContextMenu(t.editorBounds.X+ev.X, t.editorBounds.Y+ev.Y, w.editorContextMenuEntries(t))
			return true
		}
		return false
	}
	if w.editorWheelZoom(ev) {
		return true
	}
	if w.columnSelectionInput(t, ev) {
		return true
	}
	if ev.Kind != ui.InputKeyDown {
		return w.editorClipboardInput(t, ev)
	}
	if ev.Key == ui.KeyContextMenu || (ev.Key == ui.KeyF10 && ev.Mods == ui.Shift) {
		if t != nil && t.st != nil {
			x := t.editorBounds.X + min(t.editorBounds.W/2, theme.Space24)
			y := t.editorBounds.Y + min(t.editorBounds.H/2, theme.Space24)
			w.openContextMenu(x, y, w.editorContextMenuEntries(t))
			return true
		}
		return false
	}
	if k, ok := editorInputKey(ev); ok && w.pressContextWith(nil, k, keyScope{editor: t, inEditor: true}) {
		return true
	}
	if v != nil && w.vimKeyDown(v, ev) {
		return true
	}
	if t != nil && len(t.comp.rendered) > 0 && w.completionInput(t, ev) {
		return true
	}
	return w.editorClipboardInput(t, ev)
}

func editorInputKey(ev ui.InputEvent) (keymap.Key, bool) {
	key := ev.Key
	if _, ok := keyCodes[key]; !ok {
		key = ev.PhysicalKey
	}
	return chordKey(ev.Mods, key)
}

func (w *Workbench) editorClipboardInput(t *docTab, ev ui.InputEvent) bool {
	if t == nil || t.st == nil || t.st.Buffer == nil {
		return false
	}
	cmd := editorClipboardCommand(ev)
	if cmd == editor.NoCommand || (t.st.ReadOnly && cmd != editor.Copy) {
		return false
	}
	w.runEditorCommand(t, cmd)
	return true
}

// pressCommit resolves a key press of the commit box, which has the
// focus, against the keymap's bindings of the commit box.
func (w *Workbench) pressCommit(k keymap.Key) {
	if action, _ := w.keys.Resolve(keymap.Chord{k}, keymap.Context{commitFocus: true}); action != "" {
		w.run(action)
	}
}

// The text area consumes its navigation keys before scoped shortcuts see them.
func (w *Workbench) commitHistoryTextKey(key ui.TextKey) bool {
	k, ok := chordKey(key.Mods, key.Key)
	if !ok {
		return false
	}
	action, _ := w.keys.Resolve(keymap.Chord{k}, keymap.Context{commitFocus: true})
	if action != "git.commitMessagePrev" && action != "git.commitMessageNext" {
		return false
	}
	text := key.Text()
	if text != w.git.msg {
		w.git.setCommitMessage(text)
	}
	w.run(action)
	if w.git.msg != text {
		key.SetText(w.git.msg)
	}
	return true
}

// pressTree resolves a key press of the file tree, which has the focus,
// against the keymap's bindings of the tree.
func (w *Workbench) pressTree(k keymap.Key) {
	if action, _ := w.keys.Resolve(keymap.Chord{k}, keymap.Context{treeFocus: true}); action != "" {
		w.run(action)
	}
}

func (w *Workbench) pressGitChanges(k keymap.Key) {
	if action, _ := w.keys.Resolve(keymap.Chord{k}, keymap.Context{gitChangesFocus: true}); action != "" {
		w.run(action)
	}
}

func (w *Workbench) pressAIInput(k keymap.Key) {
	action, _ := w.keys.Resolve(keymap.Chord{k}, keymap.Context{aiInputFocus: true})
	if w.ai.comp.open {
		if (k.Mods == 0 && k.Code == "escape") || action == "ai.cancel" {
			w.aiDismissCompletion()
			return
		}
		if action == "ai.send" {
			return
		}
	}
	if action == "" {
		return
	}
	if action == "ai.cancel" {
		if w.ai.chat != nil && (w.ai.chat.status == aiChatRunning || w.ai.chat.status == aiChatConnecting) {
			w.run(action)
		}
		return
	}
	w.run(action)
}

// aiInputTextKey handles keys inside the AI chat textarea before TextAreaBase
// edits with them, resolving against the keymap's aiInputFocus bindings.
func (w *Workbench) aiInputTextKey(key ui.TextKey) bool {
	if w.ai.comp.open && key.Mods == 0 {
		switch key.Key {
		case ui.KeyDown:
			w.aiMoveCompletion(1)
			return true
		case ui.KeyUp:
			w.aiMoveCompletion(-1)
			return true
		case ui.KeyEnter, ui.KeyTab:
			w.aiAcceptCompletion(w.ai.comp.sel, key.Text())
			return true
		case ui.KeyEscape:
			w.aiDismissCompletion()
			return true
		}
	}
	k, ok := chordKey(key.Mods, key.Key)
	if !ok {
		return false
	}
	action, _ := w.keys.Resolve(keymap.Chord{k}, keymap.Context{aiInputFocus: true})
	switch action {
	case "ai.send":
		if w.ai.comp.open {
			return true
		}
		text := key.Text()
		w.ai.draft = text
		if w.aiSend(text) {
			key.SetText("")
		}
		return true
	case "ai.newline":
		// Let TextAreaBase insert the newline natively for Enter/Shift+Enter.
		if key.Key == ui.KeyEnter {
			return false
		}
		w.ai.insertNewline = true
		return true
	case "ai.cancel":
		if w.ai.chat != nil && (w.ai.chat.status == aiChatRunning || w.ai.chat.status == aiChatConnecting) {
			w.aiCancel()
			return true
		}
		return false
	}
	return false
}
