package vscodeimport

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/keymap"
)

func TestMapKeybindingsCommandsAndContexts(t *testing.T) {
	raw := decodeImportBindings(t, `[
		{"key":"ctrl+p", "command":"workbench.action.quickOpen", "when":"terminalFocus && !editorFocus"},
		{"key":"ctrl+s", "command":"-workbench.action.files.save"},
		{"key":"F2", "command":"renameFile"},
		{"key":"delete", "command":"moveFileToTrash"},
		{"key":"ctrl+enter", "command":"git.commit"},
		{"key":"ctrl+alt+d", "command":"git.clean"},
		{"key":"ctrl+f", "command":"actions.find"},
		{"key":"ctrl+e", "command":"expandLineSelection"},
		{"key":"ctrl+k ctrl+[", "command":"-editor.foldAll", "when":false},
		{"key":"ctrl+1", "command":"workbench.action.splitEditor"},
		{"key":"f10", "command":"editor.action.moveLinesDownAction"},
		{"key":"f11", "command":"editor.action.toggleWordWrap"},
		{"key":"f12", "command":"editor.action.revealDefinition"},
		{"key":"f8", "command":"editor.action.marker.nextInFiles"},
		{"key":"shift+f8", "command":"-editor.action.marker.prevInFiles"},
		{"key":"f12", "command":"example.unknownCommand"},
		{"key":"ctrl+k ctrl+l m", "command":"workbench.action.quickOpen"},
		{"key":"ctrl+not-a-key", "command":"workbench.action.quickOpen"},
		{"key":null, "command":"workbench.action.quickOpen"},
		{"key":42, "command":"workbench.action.quickOpen"},
		{"key":"f1", "command":42},
		null, "wrong"
	]`)
	got, skipped := mapKeybindings(raw, "linux")
	want := []keymap.Binding{
		{Action: "omnibar.files", Keys: "ctrl+p"},
		{Action: "-file.save", Keys: "ctrl+s"},
		{Action: "tree.rename", Keys: "F2", When: "treeFocus"},
		{Action: "tree.delete", Keys: "delete", When: "treeFocus"},
		{Action: "git.commit", Keys: "ctrl+enter", When: "gitCommitFocus"},
		{Action: "git.discardFile", Keys: "ctrl+alt+d"},
		{Action: "editor.find", Keys: "ctrl+f", When: "editorFocus"},
		{Action: "editor.selectLine", Keys: "ctrl+e", When: "editorFocus"},
		{Action: "-editor.foldAll", Keys: "ctrl+k ctrl+[", When: "editorFocus"},
		{Action: "editor.split", Keys: "ctrl+1"},
		{Action: "editor.moveLinesDown", Keys: "f10", When: "editorFocus"},
		{Action: "editor.toggleSoftWrap", Keys: "f11", When: "editorFocus"},
		{Action: "editor.definition", Keys: "f12", When: "editorFocus"},
		{Action: "editor.nextProblem", Keys: "f8", When: "editorFocus"},
		{Action: "-editor.previousProblem", Keys: "shift+f8", When: "editorFocus"},
	}
	if skipped != 8 || !slices.Equal(got, want) {
		t.Errorf("bindings = %+v, skipped = %d, want %+v and 8", got, skipped, want)
	}
}

func TestMapKeybindingsPreservesStandardEditKeys(t *testing.T) {
	raw := decodeImportBindings(t, `[
		{"key":"cmd+a", "command":"workbench.action.quickOpen"},
		{"key":"cmd+c ctrl+l", "command":"workbench.action.quickOpen"},
		{"key":"ctrl+v", "command":"-workbench.action.quickOpen"},
		{"key":"ctrl+y", "command":"workbench.action.quickOpen"},
		{"key":"mod+shift+z", "command":"workbench.action.quickOpen"},
		{"key":"mod+x", "command":"workbench.action.quickOpen"},
		{"key":"mod+z", "command":"workbench.action.quickOpen"},
		{"key":"mod+alt+c", "command":"workbench.action.quickOpen"},
		{"key":"f12 cmd+c", "command":"workbench.action.quickOpen"}
	]`)
	for _, tc := range []struct {
		goos string
		keys []string
	}{
		{"darwin", []string{"ctrl+v", "ctrl+y", "mod+alt+c", "f12 cmd+c"}},
		{"windows", []string{"cmd+a", "cmd+c ctrl+l", "mod+alt+c", "f12 cmd+c"}},
		{"linux", []string{"cmd+a", "cmd+c ctrl+l", "ctrl+y", "mod+alt+c", "f12 cmd+c"}},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			bindings, skipped := mapKeybindings(raw, tc.goos)
			var keys []string
			for _, binding := range bindings {
				keys = append(keys, binding.Keys)
			}
			if !slices.Equal(keys, tc.keys) || skipped != len(raw)-len(tc.keys) {
				t.Errorf("keys = %v, skipped = %v, want %v", keys, skipped, tc.keys)
			}
		})
	}
}

func TestImportPreviewAndPlatformBindings(t *testing.T) {
	userDir := t.TempDir()
	writeSourceFixture(t, filepath.Join(userDir, "settings.json"), `{
		"editor.wordWrapColumn": 90,
		"editor.fontSize": 49,
		"files.exclude": {"skipped": false},
		"workbench.colorTheme": "Quiet Light"
	}`)
	writeSourceFixture(t, filepath.Join(userDir, "keybindings.json"), `[
		{"key":"cmd+a","command":"workbench.action.quickOpen"},
		{"key":"ctrl+a","command":"workbench.action.quickOpen"},
		{"key":"ctrl+s","command":"workbench.action.files.save"},
		{"key":"Control+S","command":"workbench.action.files.save"},
		{"key":"f2","command":"renameFile"},
		{"key":"f3","command":"unknown.command"},
		null
	]`)
	src, err := Read(t.Context(), Install{UserDir: userDir}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	p := src.Preview()
	if p.Settings != 1 || p.Keybindings != 4 || p.ThemeLabel != "Quiet Light" || !p.ThemeAvailable || len(p.Problems) != 0 {
		t.Errorf("Preview = %+v", p)
	}
	path := filepath.Join(t.TempDir(), "keybindings.jsonc")
	writeSourceFixture(t, path, `[
		{"key":"Ctrl+S","command":"file.save"}, // keep existing binding
	]`)
	result := Import(t.Context(), src, Parts{Keybindings: true}, Targets{KeybindingsPath: path}, "linux")
	if result.BindingsAdded != 2 || result.BindingsSkipped != 5 || len(result.Errors) != 0 {
		t.Fatalf("Import = %+v", result)
	}
	got, err := keymap.LoadUser(path)
	want := []keymap.Binding{
		{Action: "file.save", Keys: "Ctrl+S"},
		{Action: "omnibar.files", Keys: "cmd+a"},
		{Action: "tree.rename", Keys: "f2", When: "treeFocus"},
	}
	if err != nil || !slices.Equal(got, want) || !strings.Contains(readImportFile(t, path), "// keep existing binding") {
		t.Errorf("bindings = %+v, %v, want %+v", got, err, want)
	}
}

func TestMapKeybindingsZoomActions(t *testing.T) {
	raw := decodeImportBindings(t, `[
		{"key":"ctrl+=", "command":"workbench.action.zoomIn"},
		{"key":"ctrl+-", "command":"workbench.action.zoomOut"},
		{"key":"ctrl+0", "command":"workbench.action.zoomReset"}
	]`)
	got, skipped := mapKeybindings(raw, "linux")
	want := []keymap.Binding{
		{Action: "view.zoomIn", Keys: "ctrl+="},
		{Action: "view.zoomOut", Keys: "ctrl+-"},
		{Action: "view.zoomReset", Keys: "ctrl+0"},
	}
	if skipped != 0 || !slices.Equal(got, want) {
		t.Fatalf("bindings = %+v, skipped = %d, want %+v and 0", got, skipped, want)
	}
}

func TestMapKeybindingsOrganizeImports(t *testing.T) {
	raw := decodeImportBindings(t, `[
		{"key":"shift+alt+o", "command":"-editor.action.organizeImports"},
		{"key":"ctrl+alt+o", "command":"editor.action.organizeImports"}
	]`)
	got, skipped := mapKeybindings(raw, "darwin")
	want := []keymap.Binding{
		{Action: "-editor.organizeImports", Keys: "shift+alt+o", When: "editorFocus"},
		{Action: "editor.organizeImports", Keys: "ctrl+alt+o", When: "editorFocus"},
	}
	if skipped != 0 || !slices.Equal(got, want) {
		t.Fatalf("bindings = %+v, skipped = %d, want %+v and 0", got, skipped, want)
	}
}

func decodeImportBindings(t *testing.T, raw string) []json.RawMessage {
	t.Helper()
	var bindings []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &bindings); err != nil {
		t.Fatal(err)
	}
	return bindings
}

func TestMapKeybindingsRename(t *testing.T) {
	raw := decodeImportBindings(t, `[
        {"key":"f2","command":"-editor.action.rename"},
        {"key":"ctrl+f2","command":"editor.action.rename"},
        {"key":"f2","command":"renameFile"}
    ]`)
	got, skipped := mapKeybindings(raw, "linux")
	want := []keymap.Binding{
		{Action: "-editor.rename", Keys: "f2", When: "editorFocus"},
		{Action: "editor.rename", Keys: "ctrl+f2", When: "editorFocus"},
		{Action: "tree.rename", Keys: "f2", When: "treeFocus"},
	}
	if skipped != 0 || !slices.Equal(got, want) {
		t.Fatalf("got %+v, skipped %d, want %+v", got, skipped, want)
	}
}

func TestMapKeybindingsImplementation(t *testing.T) {
	raw := decodeImportBindings(t, `[
        {"key":"ctrl+f12","command":"-editor.action.goToImplementation"},
        {"key":"ctrl+alt+b","command":"editor.action.goToImplementation"},
        {"key":"ctrl+alt+t","command":"editor.action.goToTypeDefinition"}
    ]`)
	got, skipped := mapKeybindings(raw, "linux")
	want := []keymap.Binding{
		{Action: "-editor.implementation", Keys: "ctrl+f12", When: "editorFocus"},
		{Action: "editor.implementation", Keys: "ctrl+alt+b", When: "editorFocus"},
	}
	if skipped != 1 || !slices.Equal(got, want) {
		t.Fatalf("got %+v, skipped %d, want %+v and the type definition skipped", got, skipped, want)
	}
}
