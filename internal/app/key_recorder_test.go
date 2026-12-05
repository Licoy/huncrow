package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/locales"
)

func TestKeyRecorderEventStateMachine(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	// 1. Single combo -> second key forms a two-key chord -> third key starts fresh.
	d := &keyRecorderDialog{open: true, action: "file.save"}
	if handled, submit := d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Super, Key: ui.KeyK, Time: t0}, "darwin"); !handled || submit {
		t.Fatalf("first key: handled=%v submit=%v, want true, false", handled, submit)
	}
	if got := keymap.FormatConfig(d.chord, "darwin"); got != "mod+k" {
		t.Fatalf("after first key: chord = %q, want mod+k", got)
	}
	if handled, submit := d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: 0, Key: ui.KeyS, Time: t0.Add(100 * time.Millisecond)}, "darwin"); !handled || submit {
		t.Fatalf("second key: handled=%v submit=%v, want true, false", handled, submit)
	}
	if got := keymap.FormatConfig(d.chord, "darwin"); got != "mod+k s" {
		t.Fatalf("after second key: chord = %q, want 'mod+k s'", got)
	}
	if handled, submit := d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Alt, Key: ui.KeyF, Time: t0.Add(200 * time.Millisecond)}, "darwin"); !handled || submit {
		t.Fatalf("third key restart: handled=%v submit=%v, want true, false", handled, submit)
	}
	if got := keymap.FormatConfig(d.chord, "darwin"); got != "alt+f" {
		t.Fatalf("after restart: chord = %q, want alt+f", got)
	}
	// Plain Enter submits when a valid chord is recorded.
	if handled, submit := d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: 0, Key: ui.KeyEnter, Time: t0.Add(300 * time.Millisecond)}, "darwin"); !handled || !submit {
		t.Fatalf("Enter with recorded chord: handled=%v submit=%v, want true, true", handled, submit)
	}

	// 2. Plain Enter on empty recorder records "enter", second Enter submits.
	d.clear()
	if handled, submit := d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: 0, Key: ui.KeyEnter, Time: t0}, "darwin"); !handled || submit {
		t.Fatalf("first Enter on empty: handled=%v submit=%v, want true, false", handled, submit)
	}
	if got := keymap.FormatConfig(d.chord, "darwin"); got != "enter" {
		t.Fatalf("after Enter on empty: chord = %q, want enter", got)
	}
	if handled, submit := d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: 0, Key: ui.KeyEnter, Time: t0.Add(50 * time.Millisecond)}, "darwin"); !handled || !submit {
		t.Fatalf("second Enter: handled=%v submit=%v, want true, true", handled, submit)
	}

	// 3. Escape leaves handled=false so DialogBase dismisses.
	if handled, submit := d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: 0, Key: ui.KeyEscape, Time: t0}, "darwin"); handled || submit {
		t.Fatalf("Escape: handled=%v submit=%v, want false, false", handled, submit)
	}

	// 4. Double-Shift recording.
	d.clear()
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Shift, Code: ui.CodeShiftLeft, Time: t0}, "darwin")
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyUp, Mods: 0, Code: ui.CodeShiftLeft, Time: t0.Add(40 * time.Millisecond)}, "darwin")
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Shift, Code: ui.CodeShiftRight, Time: t0.Add(140 * time.Millisecond)}, "darwin")
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyUp, Mods: 0, Code: ui.CodeShiftRight, Time: t0.Add(180 * time.Millisecond)}, "darwin")
	if !keymap.IsDoubleShift(d.chord) {
		t.Fatalf("Double-Shift recording produced %v, want DoubleShiftChord", d.chord)
	}

	// 5. Modifier-tap prefix chord recording (Alt tap then Alt+Up).
	d.clear()
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Alt, Code: ui.CodeAltLeft, Time: t0}, "darwin")
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyUp, Mods: 0, Code: ui.CodeAltLeft, Time: t0.Add(40 * time.Millisecond)}, "darwin")
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Alt, Code: ui.CodeAltLeft, Time: t0.Add(100 * time.Millisecond)}, "darwin")
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Alt, Key: ui.KeyUp, Time: t0.Add(140 * time.Millisecond)}, "darwin")
	if got := keymap.FormatConfig(d.chord, "darwin"); got != "alt alt+up" {
		t.Fatalf("modifier-tap chord = %q, want 'alt alt+up'", got)
	}

	// 6. Reserved platform editing shortcuts are rejected (both raw KeyDown and macOS InputCommand).
	d.clear()
	d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Super, Key: ui.KeyC, Time: t0}, "darwin")
	if len(d.chord) != 0 || d.err != locales.KeyRecorderErrReserved() {
		t.Fatalf("Super+C: chord=%v err=%q, want empty chord and reserved error", d.chord, d.err)
	}
	d.clear()
	d.handleEvent(ui.InputEvent{Kind: ui.InputCommand, Text: "paste", Time: t0}, "darwin")
	if len(d.chord) != 0 || d.err != locales.KeyRecorderErrReserved() {
		t.Fatalf("InputCommand(paste): chord=%v err=%q, want reserved error", d.chord, d.err)
	}
	// git.log.copyHash exception allows Mod+C.
	copyDialog := &keyRecorderDialog{open: true, action: "git.log.copyHash"}
	copyDialog.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Super, Key: ui.KeyC, Time: t0}, "darwin")
	if got := keymap.FormatConfig(copyDialog.chord, "darwin"); got != "mod+c" || copyDialog.err != "" {
		t.Fatalf("git.log.copyHash Mod+C: chord=%q err=%q, want mod+c with no error", got, copyDialog.err)
	}
}

func TestKeyRecorderSuppressesNativeMenuAccel(t *testing.T) {
	w := New(Options{UserData: t.TempDir(), SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.goos = "darwin"
	w.rebuildKeymap()

	if accel := w.nativeMenuAccel("file.save"); accel == "" {
		t.Fatal("expected non-empty native menu accelerator for file.save before recording")
	}
	w.openKeyRecorder("file.save")
	if !w.hasModalDialog() || !w.isRecordingShortcut() {
		t.Fatal("expected modal dialog and recording state active")
	}
	if accel := w.nativeMenuAccel("file.save"); accel != "" {
		t.Fatalf("expected nativeMenuAccel empty while recording, got %q", accel)
	}
	w.closeKeyRecorder()
	if w.hasModalDialog() || w.isRecordingShortcut() {
		t.Fatal("expected recording state cleared after close")
	}
	if accel := w.nativeMenuAccel("file.save"); accel == "" {
		t.Fatal("expected nativeMenuAccel restored after closing recorder")
	}
}

func TestKeyRecorderUIEndToEnd(t *testing.T) {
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
	w.openKeyboardShortcuts()

	tt := ui.NewTester(w.View, 1200, 800)
	for w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()

	// Verify searching by formatted shortcut text matches the action.
	matchFilter := func(q string) func(...string) bool {
		q = strings.ToLower(strings.TrimSpace(q))
		return func(texts ...string) bool {
			for _, text := range texts {
				if strings.Contains(strings.ToLower(text), q) {
					return true
				}
			}
			return false
		}
	}
	if !w.keyActionMatches("file.save", matchFilter("⌘S")) || !w.keyActionMatches("file.save", matchFilter("mod+s")) {
		t.Fatal("keyActionMatches should match formatted and config shortcut text")
	}

	// 1. Click the file.save shortcut row to open the recorder dialog.
	if err := tt.Click(locales.KeyEditAction(actionName("file.save"))); err != nil {
		t.Fatalf("click file.save shortcut row: %v", err)
	}
	if !w.isRecordingShortcut() || w.keyRecorder.action != "file.save" {
		t.Fatalf("expected recorder open for file.save, got %+v", w.keyRecorder)
	}
	if !tt.Focused(locales.KeyRecorderBoxLabel()) {
		t.Fatal("expected shortcut capture box auto-focused on dialog open")
	}

	// Record a two-key chord (Cmd+K then S) and submit with Enter.
	tt.Key(ui.Super, ui.KeyK)
	tt.Key(0, ui.KeyS)
	if got := keymap.FormatConfig(w.keyRecorder.chord, "darwin"); got != "mod+k s" {
		t.Fatalf("recorded chord = %q, want 'mod+k s'", got)
	}
	tt.Key(0, ui.KeyEnter)
	if w.isRecordingShortcut() {
		t.Fatal("expected recorder dialog closed after Enter submit")
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()

	wantChord, err := keymap.Parse("mod+k s", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if got := w.keys.KeysFor("file.save"); len(got) != 1 || !slices.Equal(got[0], wantChord) {
		t.Fatalf("active file.save keys after save = %v, want [%v]", got, wantChord)
	}

	// 2. Open recorder again, press conflicting Cmd+Shift+P, then cancel with Escape.
	if err := tt.Click(locales.KeyEditAction(actionName("file.save"))); err != nil {
		t.Fatalf("reopen recorder: %v", err)
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyP)
	if conflicts := w.keys.ConflictsFor("file.save", w.keyRecorder.chord, w.keyRecorder.when); !slices.Contains(conflicts, "omnibar.commands") {
		t.Fatalf("expected conflict with omnibar.commands, got %v", conflicts)
	}
	tt.Key(0, ui.KeyEscape)
	if w.isRecordingShortcut() {
		t.Fatal("expected Escape to dismiss recorder dialog")
	}
	if got := w.keys.KeysFor("file.save"); len(got) != 1 || !slices.Equal(got[0], wantChord) {
		t.Fatalf("Escape should not have changed file.save binding: %v", got)
	}

	// 3. Open recorder and click "Remove Shortcut".
	if err := tt.Click(locales.KeyEditAction(actionName("file.save"))); err != nil {
		t.Fatalf("open recorder for remove: %v", err)
	}
	if err := tt.Click(locales.KeyRecorderRemove()); err != nil {
		t.Fatalf("click Remove Shortcut: %v", err)
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	if got := w.keys.KeysFor("file.save"); len(got) != 0 {
		t.Fatalf("expected file.save unbound after remove, got %v", got)
	}

	// 4. Click inline row reset button to restore preset default.
	if err := tt.Click(locales.KeyResetAction(actionName("file.save"))); err != nil {
		t.Fatalf("click inline reset button: %v", err)
	}
	for w.keymapProfiles.busy || w.keymapProfiles.loading {
		drain(1)
	}
	tt.Frame()
	wantDefault, err := keymap.Parse("mod+s", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if got := w.keys.KeysFor("file.save"); len(got) != 1 || !slices.Equal(got[0], wantDefault) {
		t.Fatalf("file.save after inline reset = %v, want [%v]", got, wantDefault)
	}
	if cur := w.currentKeymapProfileState(); cur.Count != 0 || cur.Modified {
		t.Fatalf("expected clean builtin profile state after reset, got %+v", cur)
	}
}
