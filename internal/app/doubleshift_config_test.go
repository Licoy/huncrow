package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/locales"
)

func TestDoubleShiftCustomBindingsRuntime(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"alpha.go": "package alpha\n",
	})
	tt := ui.NewTester(w.View, 1100, 720)

	// 1. Disabling Double-Shift suppresses the gesture while keeping Cmd+P active.
	w.keys = keymap.New("darwin", keymap.Defaults("darwin"), []keymap.Binding{
		{Action: "-omnibar.files", Keys: keymap.DoubleShiftKeys},
	})
	w.keyIdx = indexKeys(w.keys, "darwin")
	tt.Frame()

	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if w.omni.open {
		t.Fatal("disabled Double-Shift unexpectedly opened omnibar")
	}
	tt.Key(ui.Super, ui.KeyP)
	if !w.omni.open || w.omni.text != "" {
		t.Fatalf("Cmd+P after disabling Double-Shift: open=%v text=%q", w.omni.open, w.omni.text)
	}
	tt.Key(0, ui.KeyEscape)

	// 2. Rebinding Double-Shift to omnibar.commands opens the command palette.
	tt.Advance(500 * time.Millisecond)
	w.keys = keymap.New("darwin", keymap.Defaults("darwin"), []keymap.Binding{
		{Action: "omnibar.commands", Keys: keymap.DoubleShiftKeys},
	})
	w.keyIdx = indexKeys(w.keys, "darwin")
	tt.Frame()

	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftRight, 30*time.Millisecond)
	if !w.omni.open || w.omni.text != prefixCommands {
		t.Fatalf("rebound Double-Shift to omnibar.commands: open=%v text=%q, want %q", w.omni.open, w.omni.text, prefixCommands)
	}
	tt.Key(0, ui.KeyEscape)

	// 3. Scoped Double-Shift binding respects editorFocus.
	tt.Advance(500 * time.Millisecond)
	w.keys = keymap.New("darwin", keymap.Defaults("darwin"), []keymap.Binding{
		{Action: "-omnibar.files", Keys: keymap.DoubleShiftKeys},
		{Action: "editor.selectLine", Keys: keymap.DoubleShiftKeys, When: "editorFocus"},
	})
	w.keyIdx = indexKeys(w.keys, "darwin")
	tab := makeEditorTab(1, filepath.Join(root, "alpha.go"), "package alpha\nfunc main() {}\n")
	tab.st.OnInput = w.editorInput
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.nextID = 2
	tt.Frame()

	// Root focused (editor not focused): editorFocus is false, so Double-Shift must not select editor line.
	if tab.st.Focused() {
		t.Fatal("expected editor unfocused initially")
	}
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if !tab.st.Selection().Empty() {
		t.Fatalf("scoped editorFocus Double-Shift fired while editor unfocused: selection=%+v", tab.st.Selection())
	}

	// Focused editor: editorFocus is true, so Double-Shift selects the current line.
	tt.Advance(500 * time.Millisecond)
	tt.ClickAt(tab.editorBounds.X+40, tab.editorBounds.Y+10)
	tab.st.GoTo(editor.Pos{Line: 0, Col: 0})
	if !tab.st.Focused() {
		t.Fatalf("expected editor focused after click at (%v, %v)", tab.editorBounds.X+40, tab.editorBounds.Y+10)
	}
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if tab.st.Selection().Empty() {
		t.Fatal("scoped editorFocus Double-Shift did not fire while editor focused")
	}

	// 4. Terminal focus honors PassToApp: non-PassToApp action is suppressed, PassToApp passes through.
	w.keys = keymap.New("darwin", keymap.Defaults("darwin"), []keymap.Binding{
		{Action: "file.new", Keys: keymap.DoubleShiftKeys},
	})
	tabsBefore := len(w.tabs)
	w.termHasFocus = true
	w.triggerDoubleShift(nil)
	if len(w.tabs) != tabsBefore {
		t.Fatalf("non-PassToApp Double-Shift fired during terminal focus: tabs %d -> %d", tabsBefore, len(w.tabs))
	}

	w.keys = keymap.New("darwin", keymap.Defaults("darwin"), []keymap.Binding{
		{Action: "omnibar.commands", Keys: keymap.DoubleShiftKeys},
	})
	w.triggerDoubleShift(nil)
	if !w.omni.open || w.omni.text != prefixCommands {
		t.Fatalf("PassToApp Double-Shift did not fire during terminal focus: open=%v text=%q", w.omni.open, w.omni.text)
	}
	w.termHasFocus = false
}

func TestDoubleShiftSettingsSearchAndDisplay(t *testing.T) {
	w := newTestWorkbench(t, "darwin")

	matchFilter := func(filter string) func(...string) bool {
		q := strings.ToLower(strings.TrimSpace(filter))
		return func(texts ...string) bool {
			for _, text := range texts {
				if strings.Contains(strings.ToLower(text), q) {
					return true
				}
			}
			return false
		}
	}

	for _, query := range []string{
		locales.DoubleShiftTitle(),
		"shift shift",
		"⇧ ⇧",
		"double shift",
		"omnibar.files",
		actionName("omnibar.files"),
		categoryName(catKeys),
	} {
		if !w.doubleShiftSettingMatches(matchFilter(query)) {
			t.Errorf("doubleShiftSettingMatches did not match %q", query)
		}
	}
	if w.doubleShiftSettingMatches(matchFilter("zz-unrelated-query-zz")) {
		t.Error("doubleShiftSettingMatches unexpectedly matched unrelated query")
	}

	// Display helpers across states.
	if got := doubleShiftTriggerText(keymap.DoubleShiftInfo{}); got != locales.DoubleShiftDisabled() {
		t.Errorf("disabled trigger = %q, want %q", got, locales.DoubleShiftDisabled())
	}
	scopedSingle := keymap.DoubleShiftInfo{
		Enabled:  true,
		Action:   "editor.find",
		Scoped:   true,
		Bindings: []keymap.Binding{{Action: "editor.find", Keys: keymap.DoubleShiftKeys, When: "editorFocus"}},
	}
	if got, want := doubleShiftTriggerText(scopedSingle), locales.DoubleShiftScopedAction(actionName("editor.find"), "editorFocus"); got != want {
		t.Errorf("single scoped trigger = %q, want %q", got, want)
	}
	scopedMulti := keymap.DoubleShiftInfo{
		Enabled: true,
		Action:  "omnibar.files",
		Scoped:  true,
		Bindings: []keymap.Binding{
			{Action: "omnibar.files", Keys: keymap.DoubleShiftKeys},
			{Action: "editor.find", Keys: keymap.DoubleShiftKeys, When: "editorFocus"},
		},
	}
	if got, want := doubleShiftTriggerText(scopedMulti), locales.DoubleShiftCustomRules(2); got != want {
		t.Errorf("multi scoped trigger = %q, want %q", got, want)
	}
	if tip := doubleShiftTriggerTooltip(scopedMulti); !strings.Contains(tip, actionName("omnibar.files")) || !strings.Contains(tip, "editorFocus") {
		t.Errorf("multi scoped tooltip = %q, expected both rules", tip)
	}

	// Picker menu entries: searchable, deduplicated, suggested + all, excludes input-only actions.
	entries := w.doubleShiftMenuEntries(w.currentDoubleShiftInfo())
	if len(entries) == 0 || entries[0].Search == nil {
		t.Fatal("first menu entry must be the search field")
	}
	seenActions := map[string]int{}
	var selectedKey string
	for _, e := range entries {
		if e.Note != "" {
			seenActions[e.Note]++
			if e.Selected {
				selectedKey = e.Note
			}
		}
	}
	if selectedKey != "omnibar.files" {
		t.Fatalf("default selected action = %q, want omnibar.files", selectedKey)
	}
	for a, count := range seenActions {
		if count != 1 {
			t.Errorf("action %q appeared %d times in picker", a, count)
		}
		if a == "git.submitPush" || a == "ai.send" || a == "ai.newline" || a == "ai.cancel" {
			t.Errorf("input-only action %q should not appear in Double-Shift picker", a)
		}
	}
}

func TestDoubleShiftSettingsAsyncFlowsAndUI(t *testing.T) {
	dir := t.TempDir()
	updates := make(chan func(), 32)
	drain := func(wantAtLeast int) {
		t.Helper()
		for i := 0; i < wantAtLeast; i++ {
			select {
			case fn := <-updates:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for async update %d/%d", i+1, wantAtLeast)
			}
		}
		for {
			select {
			case fn := <-updates:
				fn()
			default:
				return
			}
		}
	}

	w := New(Options{UserData: dir, SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.goos = "darwin"
	w.rebuildKeymap()
	w.updateFn = func(fn func()) { updates <- fn }
	w.toasts = nil
	w.openKeyboardShortcuts()

	tt := ui.NewTester(w.View, 1200, 800)
	for w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()

	// 1. Toggle switch off via UI -> disables Double-Shift and writes keybindings.json.
	if err := tt.Click(locales.DoubleShiftToggleLabel()); err != nil {
		t.Fatalf("click toggle off: %v", err)
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	if info := w.currentDoubleShiftInfo(); info.Enabled || !info.Custom {
		t.Fatalf("after toggling off: info = %+v, want disabled custom", info)
	}
	if cur := w.currentKeymapProfileState(); !cur.Modified || cur.Count != 1 {
		t.Fatalf("profile state after toggling off = %+v, want modified count=1", cur)
	}
	// Verify Double-Shift no longer triggers.
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if w.omni.open {
		t.Fatal("Double-Shift triggered after being disabled in settings")
	}

	// 2. Toggle switch back on via UI -> restores default omnibar.files and clears override.
	if err := tt.Click(locales.DoubleShiftToggleLabel()); err != nil {
		t.Fatalf("click toggle on: %v", err)
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	if info := w.currentDoubleShiftInfo(); !info.Enabled || info.Action != "omnibar.files" || info.Custom {
		t.Fatalf("after toggling back on: info = %+v, want default omnibar.files", info)
	}
	if cur := w.currentKeymapProfileState(); cur.Modified || cur.Count != 0 {
		t.Fatalf("profile state after toggling back on = %+v, want clean builtin", cur)
	}

	// 3. Open action picker, filter by action ID, and select omnibar.commands.
	if err := tt.Click(locales.DoubleShiftActionLabel()); err != nil {
		t.Fatalf("click action trigger: %v", err)
	}
	if w.menu.id == "" {
		t.Fatal("expected Double-Shift action picker menu to open")
	}
	tt.Type("omnibar.commands")
	tt.Key(0, ui.KeyEnter)
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	if info := w.currentDoubleShiftInfo(); !info.Enabled || info.Action != "omnibar.commands" || !info.Custom {
		t.Fatalf("after selecting omnibar.commands: info = %+v", info)
	}

	// Verify actual Double-Shift now opens command palette.
	tt.Advance(500 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if !w.omni.open || w.omni.text != prefixCommands {
		t.Fatalf("Double-Shift after UI rebind: open=%v text=%q, want %q", w.omni.open, w.omni.text, prefixCommands)
	}
	tt.Key(0, ui.KeyEscape)

	// 4. Disable then re-enable remembers last chosen action (omnibar.commands).
	if err := tt.Click(locales.DoubleShiftToggleLabel()); err != nil {
		t.Fatalf("click toggle off (remember test): %v", err)
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	if err := tt.Click(locales.DoubleShiftToggleLabel()); err != nil {
		t.Fatalf("click toggle on (remember test): %v", err)
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	if info := w.currentDoubleShiftInfo(); !info.Enabled || info.Action != "omnibar.commands" {
		t.Fatalf("re-enabling did not restore last action: info = %+v", info)
	}

	// 5. Click Reset button -> restores preset default and cleans keybindings.json.
	if err := tt.Click(locales.DoubleShiftReset()); err != nil {
		t.Fatalf("click reset button: %v", err)
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	if info := w.currentDoubleShiftInfo(); !info.Enabled || info.Action != "omnibar.files" || info.Custom {
		t.Fatalf("after reset button: info = %+v, want default omnibar.files", info)
	}
	if cur := w.currentKeymapProfileState(); cur.Modified || cur.Count != 0 {
		t.Fatalf("profile state after reset = %+v, want clean builtin", cur)
	}

	// 6. Malformed keybindings.json reports an error toast and clears busy flag.
	kbPath := filepath.Join(dir, keybindingsFile)
	const broken = `[{"key":`
	if err := os.WriteFile(kbPath, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	w.toasts = nil
	w.applyDoubleShiftAction("omnibar.commands")
	for w.keymapProfiles.busy {
		drain(1)
	}
	if len(w.toasts) == 0 || !strings.HasPrefix(w.toasts[0].Title, strings.Split(locales.DoubleShiftSaveFailed("X"), "X")[0]) {
		t.Fatalf("expected DoubleShiftSaveFailed toast on broken file, got %+v", w.toasts)
	}
	if raw, err := os.ReadFile(kbPath); err != nil || string(raw) != broken {
		t.Fatalf("broken file was unexpectedly modified: %q, err=%v", string(raw), err)
	}
}
