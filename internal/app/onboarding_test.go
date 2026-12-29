package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vscodeimport"
	"github.com/Licoy/huncrow/locales"
)

func TestKeymapActionCommands(t *testing.T) {
	w := newTestWorkbench(t, "")
	// These editor actions are app aliases or operate on workbench state.
	workbenchActions := []string{
		"replace", "suggest", "definition", "implementation", "peekDefinition", "peekImplementation",
		"references", "rename", "nextProblem", "previousProblem",
		"quickFix", "organizeImports", "split", "moveToOtherGroup", "focusOtherGroup", "toggleColumnSelection",
		"toggleVimMode", "format", "formatSelection", "formatWith",
	}
	for _, action := range keymap.Actions() {
		if actionNames[action] == nil || actionName(action) == action {
			t.Errorf("%s is missing a localized name", action)
		}
		if w.supportsAction(action) && w.cmds[action] == nil {
			t.Errorf("%s is missing a command or a localized name", action)
		}
		name, isEditor := strings.CutPrefix(action, "editor.")
		if !isEditor {
			continue
		}
		_, native := editor.CommandNamed(name)
		if !native && !slices.Contains(workbenchActions, name) {
			t.Errorf("%s has no corresponding MyGo editor command", action)
		}
	}
}

func TestEditorPresetToggleComment(t *testing.T) {
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, preset := range keymap.Presets() {
			t.Run(goos+"/"+string(preset), func(t *testing.T) {
				w, tab := makeColumnTestWorkbench("package demo\n", "line")
				t.Cleanup(w.shutdown)
				w.goos = goos
				w.set.WorkbenchKeymap = string(preset)
				w.rebuildKeymap()
				tab.st.Buffer.SetLanguage(editor.LanguageFor("main.go"))
				if !w.editorInputFor(tab, ui.InputEvent{Kind: ui.InputKeyDown, Mods: modFor(goos), Key: ui.KeySlash}) {
					t.Fatalf("%s shortcut was not handled", preset)
				}
				if got := tab.st.Buffer.String(); got != "// package demo\n" {
					t.Fatalf("%s buffer = %q after comment shortcut", preset, got)
				}
			})
		}
	}
}

func TestRebuildKeymapPreservesUserOverrides(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, keybindingsFile),
		[]byte(`[{"command":"-editor.toggleComment"},{"key":"mod+shift+9","command":"editor.toggleComment","when":"editorFocus"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := New(Options{UserData: dir})
	t.Cleanup(w.shutdown)
	commandsBefore := w.shortcut("omnibar.commands").Text
	next := w.set
	next.WorkbenchKeymap = string(keymap.PresetJetBrains)
	w.applySettings(next)
	if w.shortcut("omnibar.commands").Text == commandsBefore {
		t.Fatal("shortcut preset did not change")
	}
	if chord, err := keymap.Parse("mod+shift+9", w.goos); err != nil || w.shortcut("editor.toggleComment").Text != keymap.Format(chord, w.goos) {
		t.Fatalf("custom shortcut not applied after changing preset: %v", w.shortcut("editor.toggleComment"))
	}
}

func TestOnboardingCompletion(t *testing.T) {
	for _, name := range []string{"skip", "escape", "finish", "import-finish"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			w := New(Options{StateDir: dir, HomeDir: dir, Environ: func() []string { return nil }})
			t.Cleanup(w.shutdown)
			w.openOnboarding()
			switch name {
			case "skip":
				w.finishOnboarding()
			case "escape":
				tt := ui.NewTester(func(c *ui.Context) { w.onboardingView(c, &theme.Light) }, theme.WindowMinWidth, theme.WindowMinHeight)
				if !tt.Focused(locales.LocaleSystem()) {
					t.Fatal("first language choice did not receive focus")
				}
				tt.Key(ui.Shift, ui.KeyTab)
				if !tt.Focused(locales.OnboardingNext()) {
					t.Fatal("backwards Tab did not wrap to the last modal control")
				}
				tt.Key(0, ui.KeyEscape)
			case "finish":
				w.moveOnboarding(onboardingImport)
				w.advanceOnboarding()
			case "import-finish":
				w.onboarding.step = onboardingImport
				w.vscode.running = true
				w.applyVSCodeImport(vsCodeImportResult{
					parts: vscodeimport.Parts{Recent: true},
					data:  vscodeimport.Result{RecentAdded: 1},
				})
				w.onboarding.writes.Wait()
				if !w.onboarding.open || w.vscode.result == nil || !session.OnboardingDone(dir) {
					t.Fatal("import completion did not save onboarding before the results were dismissed")
				}
				w.advanceOnboarding()
			}
			if w.hasSetupDialog() {
				t.Fatal("walkthrough remains open")
			}
			w.onboarding.writes.Wait()
			if !session.OnboardingDone(dir) {
				t.Fatal("walkthrough completion marker was not saved")
			}
		})
	}
}

func TestOnboardingStepNavigationAndSkipOption(t *testing.T) {
	dir := t.TempDir()
	w := New(Options{StateDir: dir, HomeDir: dir, SkipOnboarding: true, Environ: func() []string { return nil }})
	t.Cleanup(w.shutdown)
	w.checkOnboarding()
	if w.onboarding.checkCancel != nil || w.onboarding.pending || w.onboarding.open {
		t.Fatal("automatic onboarding started despite SkipOnboarding")
	}
	w.openOnboarding()
	if !w.onboarding.open || w.onboarding.step != onboardingLanguage {
		t.Fatal("manual onboarding did not open on the language step")
	}
	w.moveOnboarding(onboardingLanguage - 1)
	if w.onboarding.step != onboardingLanguage {
		t.Fatal("moved before the first step")
	}
	w.advanceOnboarding()
	w.advanceOnboarding()
	if w.onboarding.step != onboardingKeymap {
		t.Fatal("did not advance to shortcut presets")
	}
	w.moveOnboarding(onboardingAppearance)
	w.moveOnboarding(onboardingStepCount)
	if w.onboarding.step != onboardingAppearance {
		t.Fatal("moved past the last step")
	}
}

func TestVSCodeImportDropsStalePreview(t *testing.T) {
	var v vsCodeImportState
	ctx, gen := v.beginPreview()
	active, next := v.beginPreview()
	t.Cleanup(v.cancelJobs)
	if ctx.Err() == nil || v.acceptPreview(ctx, gen, nil, nil) ||
		v.acceptPreview(context.Background(), gen, nil, nil) || !v.reading {
		t.Fatal("obsolete read changed the active preview")
	}
	if !v.acceptPreview(active, next, &vscodeimport.Source{}, nil) || v.reading || v.canImport() {
		t.Fatal("current empty source did not clear loading and disable import")
	}
}

func TestVSCodeImportSelectedAvailableParts(t *testing.T) {
	preview := vscodeimport.Preview{Recent: 1, Keybindings: 2, ThemeLabel: "Unavailable"}
	want := vscodeimport.Parts{Recent: true, Keybindings: true}
	if got := availableImportParts(preview); got != want {
		t.Fatalf("default parts = %+v, want %+v", got, want)
	}
	v := vsCodeImportState{source: &vscodeimport.Source{}, preview: preview,
		parts: vscodeimport.Parts{Settings: true, Keybindings: true, Theme: true}}
	if got := v.selectedParts(); got != (vscodeimport.Parts{Keybindings: true}) || !v.canImport() {
		t.Fatalf("selected parts = %+v, import enabled = %t", got, v.canImport())
	}
	v.preview.ThemeAvailable, v.parts.Keybindings = true, false
	if got := v.selectedParts(); got != (vscodeimport.Parts{Theme: true}) || !v.canImport() {
		t.Fatalf("selected parts = %+v, import enabled = %t", got, v.canImport())
	}
	v.parts.Theme = false
	if v.canImport() {
		t.Fatal("import enabled with all supported parts unchecked")
	}
}
