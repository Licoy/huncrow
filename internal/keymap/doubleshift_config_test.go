package keymap

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
)

func TestDoubleShiftDefaultsAndInfo(t *testing.T) {
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "windows", "linux"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				if got := DefaultDoubleShiftAction(preset, goos); got != "omnibar.files" {
					t.Fatalf("DefaultDoubleShiftAction = %q, want omnibar.files", got)
				}
				km := New(goos, PresetDefaults(preset, goos), nil)
				info := km.DoubleShiftInfo(preset, goos)
				if !info.Enabled || info.Action != "omnibar.files" || info.Scoped || info.Custom || len(info.Bindings) != 1 {
					t.Fatalf("default DoubleShiftInfo = %+v", info)
				}
				if got, pending := km.Resolve(DoubleShiftChord(), nil); got != "omnibar.files" || pending {
					t.Fatalf("Resolve(DoubleShiftChord) = (%q, %v), want (omnibar.files, false)", got, pending)
				}
			})
		}
	}

	var nilKM *Keymap
	if info := nilKM.DoubleShiftInfo(PresetVSCode, "darwin"); info.Enabled || !info.Custom {
		t.Fatalf("nil Keymap DoubleShiftInfo = %+v, want disabled custom", info)
	}
}

func TestDoubleShiftInfoStates(t *testing.T) {
	defaults := PresetDefaults(PresetVSCode, "darwin")

	disabled := New("darwin", defaults, []Binding{{Action: "-omnibar.files", Keys: DoubleShiftKeys}})
	if info := disabled.DoubleShiftInfo(PresetVSCode, "darwin"); info.Enabled || info.Action != "" || info.Scoped || !info.Custom || len(info.Bindings) != 0 {
		t.Fatalf("disabled info = %+v", info)
	}
	if keys := disabled.KeysFor("omnibar.files"); len(keys) != 1 || !slices.Equal(keys[0], mustParse(t, "mod+p", "darwin")) {
		t.Fatalf("omnibar.files keys after removing shift shift = %v, want only mod+p", keys)
	}

	rebound := New("darwin", defaults, []Binding{{Action: "omnibar.commands", Keys: "⇧ ⇧"}})
	if info := rebound.DoubleShiftInfo(PresetVSCode, "darwin"); !info.Enabled || info.Action != "omnibar.commands" || info.Scoped || !info.Custom || len(info.Bindings) != 1 {
		t.Fatalf("rebound info = %+v", info)
	}

	scopedOnly := New("darwin", defaults, []Binding{
		{Action: "-omnibar.files", Keys: DoubleShiftKeys},
		{Action: "editor.find", Keys: DoubleShiftKeys, When: editorFocus},
	})
	if info := scopedOnly.DoubleShiftInfo(PresetVSCode, "darwin"); !info.Enabled || info.Action != "editor.find" || !info.Scoped || !info.Custom || len(info.Bindings) != 1 {
		t.Fatalf("scopedOnly info = %+v", info)
	}
	if got, _ := scopedOnly.Resolve(DoubleShiftChord(), nil); got != "" {
		t.Fatalf("Resolve outside editorFocus = %q, want empty", got)
	}
	if got, _ := scopedOnly.Resolve(DoubleShiftChord(), Context{editorFocus: true}); got != "editor.find" {
		t.Fatalf("Resolve inside editorFocus = %q, want editor.find", got)
	}

	mixed := New("darwin", defaults, []Binding{
		{Action: "editor.find", Keys: DoubleShiftKeys, When: editorFocus},
	})
	if info := mixed.DoubleShiftInfo(PresetVSCode, "darwin"); !info.Enabled || info.Action != "omnibar.files" || !info.Scoped || !info.Custom || len(info.Bindings) != 2 {
		t.Fatalf("mixed info = %+v", info)
	}
}

func TestSetDoubleShiftLifecycleAndPreservation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keybindings.json")

	// Setting preset default when file does not exist is a no-op and does not create the file.
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "omnibar.files"); err != nil {
		t.Fatalf("SetDoubleShift(default on missing file): %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file not to be created for default no-op, stat err = %v", err)
	}

	// Disable Double-Shift creates keybindings.json with targeted removal.
	if err := SetDoubleShift(path, "darwin", PresetVSCode, ""); err != nil {
		t.Fatalf("SetDoubleShift(disable): %v", err)
	}
	user, err := LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	wantDisabled := []Binding{{Action: "-omnibar.files", Keys: DoubleShiftKeys}}
	if !slices.Equal(user, wantDisabled) {
		t.Fatalf("after disable: user = %v, want %v", user, wantDisabled)
	}
	km := New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if info := km.DoubleShiftInfo(PresetVSCode, "darwin"); info.Enabled || !info.Custom {
		t.Fatalf("disabled keymap info = %+v", info)
	}

	// Rebind to omnibar.commands replaces the removal with a single binding.
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "omnibar.commands"); err != nil {
		t.Fatalf("SetDoubleShift(omnibar.commands): %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	wantCmd := []Binding{{Action: "omnibar.commands", Keys: DoubleShiftKeys}}
	if !slices.Equal(user, wantCmd) {
		t.Fatalf("after rebind: user = %v, want %v", user, wantCmd)
	}
	km = New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if got, _ := km.Resolve(DoubleShiftChord(), nil); got != "omnibar.commands" {
		t.Fatalf("Resolve after rebind = %q, want omnibar.commands", got)
	}

	// Reset back to preset default clears Double-Shift overrides completely.
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "omnibar.files"); err != nil {
		t.Fatalf("SetDoubleShift(reset): %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(user) != 0 {
		t.Fatalf("after reset to default: user = %v, want empty", user)
	}
	state := CurrentState(PresetVSCode, user, nil, "darwin")
	if state.Count != 0 || state.Modified {
		t.Fatalf("CurrentState after reset = %+v, want clean builtin", state)
	}
}

func TestSetDoubleShiftPreservesJSONCCommentsOnAppendAndNoOp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	const initial = "// user shortcuts\n[\n  {\"key\":\"mod+k\",\"command\":\"file.saveAll\"} // keep comment\n]\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Pure append preserves comments and formatting.
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "omnibar.commands"); err != nil {
		t.Fatalf("SetDoubleShift append: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "// user shortcuts\n[\n  {\"key\":\"mod+k\",\"command\":\"file.saveAll\"}, // keep comment\n  {\"key\":\"shift shift\",\"command\":\"omnibar.commands\"}\n]\n"
	if string(after) != want {
		t.Fatalf("file after append =\n%q\nwant\n%q", string(after), want)
	}

	// Re-applying the already active binding is a strict no-op (bytes unchanged).
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "omnibar.commands"); err != nil {
		t.Fatalf("SetDoubleShift no-op: %v", err)
	}
	afterNoOp, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterNoOp) != want {
		t.Fatalf("no-op modified file: %q", string(afterNoOp))
	}
}

func TestSetDoubleShiftPreservesKeylessRemovalAndReplacesScoped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	// User removed all bindings of omnibar.files (including mod+p) and added a scoped Double-Shift rule.
	const initial = `[
  {"key":"","command":"-omnibar.files"},
  {"key":"⇧ ⇧","command":"editor.find","when":"editorFocus"},
  {"key":"mod+1","command":"view.files"}
]
`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Re-enabling Double-Shift to omnibar.files must NOT remove {"command":"-omnibar.files"}
	// so mod+p stays unbound while shift shift becomes active.
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "omnibar.files"); err != nil {
		t.Fatalf("SetDoubleShift(omnibar.files): %v", err)
	}
	user, err := LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	km := New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if got, _ := km.Resolve(mustParse(t, "mod+p", "darwin"), nil); got != "" {
		t.Fatalf("mod+p unexpectedly restored to %q", got)
	}
	if info := km.DoubleShiftInfo(PresetVSCode, "darwin"); !info.Enabled || info.Scoped || info.Action != "omnibar.files" {
		t.Fatalf("after enabling omnibar.files: info = %+v", info)
	}
	if got, _ := km.Resolve(mustParse(t, "mod+1", "darwin"), nil); got != "view.files" {
		t.Fatalf("unrelated binding lost: mod+1 -> %q", got)
	}

	// Disabling now removes the explicit shift shift binding without adding redundant -omnibar.files.
	if err := SetDoubleShift(path, "darwin", PresetVSCode, ""); err != nil {
		t.Fatalf("SetDoubleShift(disable): %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Binding{
		{Action: "-omnibar.files", Keys: ""},
		{Action: "view.files", Keys: "mod+1"},
	}
	if !slices.Equal(user, want) {
		t.Fatalf("after disable with keyless removal: user = %v, want %v", user, want)
	}
}

func TestSetDoubleShiftErrors(t *testing.T) {
	if err := SetDoubleShift("", "darwin", PresetVSCode, "omnibar.commands"); err == nil {
		t.Fatal("expected error for empty path")
	}
	path := filepath.Join(t.TempDir(), "keybindings.json")
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "unknown.action"); err == nil {
		t.Fatal("expected error for unknown action")
	}
	const broken = `[{"key":`
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetDoubleShift(path, "darwin", PresetVSCode, "omnibar.commands"); err == nil {
		t.Fatal("expected error for malformed keybindings.json")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != broken {
		t.Fatalf("malformed file was overwritten: %q, err=%v", string(after), err)
	}

	// Verify write conflict still surfaces fsutil.ErrDestinationChanged via writeUserBindings.
	if err := os.WriteFile(path, []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeUserBindings(path, []byte("[{\"key\":\"ctrl+s\",\"command\":\"file.save\"}]\n"), []byte("[]\n")); !errors.Is(err, fsutil.ErrDestinationChanged) {
		t.Fatalf("expected ErrDestinationChanged, got %v", err)
	}
}
