package lsp

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

func testPreset(t *testing.T, goos, id string) Preset {
	t.Helper()
	presets := Presets(goos)
	i := slices.IndexFunc(presets, func(preset Preset) bool { return preset.ID == id })
	if i < 0 {
		t.Fatalf("missing %s preset for %s", id, goos)
	}
	return presets[i]
}

func testPresetSettings(preset Preset) settings.LSPServer {
	return settings.LSPServer{
		Command: preset.Command, Languages: preset.Languages,
		FileTypes: slices.Sorted(maps.Keys(preset.FileTypes)), RootMarkers: preset.RootMarkers,
		InitializationOptions: preset.InitOptions, Settings: preset.Settings,
	}
}

func testPresetSpec(t *testing.T, specs []ServerSpec, name string) ServerSpec {
	t.Helper()
	i := slices.IndexFunc(specs, func(spec ServerSpec) bool { return spec.Name == name })
	if i < 0 {
		t.Fatalf("missing %q spec", name)
	}
	return specs[i]
}

func TestSpecsMarksPresetDefaultCommand(t *testing.T) {
	for _, goos := range []string{"darwin", "linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			preset := testPreset(t, goos, "vue-language-server")
			spec := testPresetSpec(t, Specs(map[string]settings.LSPServer{
				preset.Name: testPresetSettings(preset),
			}, goos), preset.Name)
			if !spec.PresetDefault || spec.Source != SourceUser || spec.InstallHint != preset.InstallHint {
				t.Fatalf("preset spec = %+v", spec)
			}
			if goos == "windows" {
				if want := []string{"vue-language-server.cmd", "--stdio"}; !slices.Equal(spec.ProbeCommand, want) {
					t.Errorf("probe command = %q, want %q", spec.ProbeCommand, want)
				}
			} else if len(spec.ProbeCommand) != 0 {
				t.Errorf("probe command on %s = %q", goos, spec.ProbeCommand)
			}
		})
	}
}

func TestSpecsPresetDefaultRequiresThePlatformCommand(t *testing.T) {
	windows := testPreset(t, "windows", "yaml-language-server")
	entry := testPresetSettings(windows)
	if spec := testPresetSpec(t, Specs(map[string]settings.LSPServer{windows.Name: entry}, "windows"), windows.Name); !spec.PresetDefault {
		t.Fatal("the stored Windows preset command was not recognized")
	}
	if spec := testPresetSpec(t, Specs(map[string]settings.LSPServer{windows.Name: entry}, "linux"), windows.Name); spec.PresetDefault || len(spec.ProbeCommand) != 0 {
		t.Fatalf("a Windows command matched on Linux: %+v", spec)
	}
}

func TestSpecsPresetModifiedCommandIsNotDefault(t *testing.T) {
	preset := testPreset(t, "linux", "yaml-language-server")
	entry := testPresetSettings(preset)
	entry.Command = []string{"custom-yaml-language-server", "--stdio"}
	spec := testPresetSpec(t, Specs(map[string]settings.LSPServer{preset.Name: entry}, "linux"), preset.Name)
	if spec.PresetDefault || spec.InstallHint != "" || len(spec.ProbeCommand) != 0 || !slices.Equal(spec.Command, entry.Command) {
		t.Fatalf("modified preset spec = %+v", spec)
	}
}

func TestUseInstalledReplacesPresetDefaultCommand(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			preset := testPreset(t, goos, "yaml-language-server")
			user := map[string]settings.LSPServer{
				preset.Name: testPresetSettings(preset),
				"custom":    {Command: []string{"custom-server"}, FileTypes: []string{".custom"}},
			}
			installed := map[string][]string{
				preset.Name: {"/managed/node", "/managed/yaml-language-server", "--stdio"},
				"custom":    {"/managed/custom-server"},
			}
			result := UseInstalled(Specs(user, goos), installed)
			if spec := testPresetSpec(t, result, preset.Name); spec.Source != SourceInstalled || !slices.Equal(spec.Command, installed[preset.Name]) || len(spec.ProbeCommand) != 0 {
				t.Errorf("preset spec was not replaced cleanly by its managed installation: %+v", spec)
			}
			if spec := testPresetSpec(t, result, "custom"); spec.Source != SourceUser || !slices.Equal(spec.Command, []string{"custom-server"}) {
				t.Errorf("custom command was replaced: %+v", spec)
			}
		})
	}
}

func TestManagerAndProbeCheckProbeCommand(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	const wrapper = "wrapper.exe"
	copyTestExecutable(t, filepath.Join(binDir, wrapper))
	env := append(os.Environ(), "PATH="+binDir, "PATHEXT=.EXE;.CMD")
	spec := ServerSpec{
		Name:         "vue-language-server",
		Languages:    []string{"vue"},
		Command:      []string{wrapper},
		ProbeCommand: []string{"missing-vue-launcher.cmd", "--stdio"},
	}

	m := NewManager(root, env, []ServerSpec{spec})
	cleanupManager(t, m)
	m.Open("App.vue", "vue", 1, "<template/>")
	waitFor(t, 5*time.Second, "Missing state from ProbeCommand", func() bool {
		return m.Status()[0].State == Missing
	})

	_, err := Probe(t.Context(), env, spec, root)
	var probeErr *ProbeError
	if !errors.As(err, &probeErr) || probeErr.Kind != ProbeNotFound {
		t.Fatalf("Probe error = %v, want ProbeNotFound from ProbeCommand", err)
	}
}

func TestSpecsPresetProbeCommands(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want []string
	}{
		{"astro-language-server", []string{"astro-ls.cmd", "--stdio"}},
		{"bash-language-server", []string{"bash-language-server.cmd", "start"}},
		{"docker-langserver", []string{"docker-langserver.cmd", "--stdio"}},
		{"intelephense", []string{"intelephense.cmd", "--stdio"}},
		{"svelte-language-server", []string{"svelteserver.cmd", "--stdio"}},
		{"vscode-css-language-server", []string{"vscode-css-language-server.cmd", "--stdio"}},
		{"vscode-html-language-server", []string{"vscode-html-language-server.cmd", "--stdio"}},
		{"vscode-json-language-server", []string{"vscode-json-language-server.cmd", "--stdio"}},
		{"vue-language-server", []string{"vue-language-server.cmd", "--stdio"}},
		{"yaml-language-server", []string{"yaml-language-server.cmd", "--stdio"}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			preset := testPreset(t, "windows", tc.id)
			spec := testPresetSpec(t, Specs(map[string]settings.LSPServer{
				preset.Name: testPresetSettings(preset),
			}, "windows"), preset.Name)
			if !slices.Equal(spec.ProbeCommand, tc.want) {
				t.Errorf("probe command = %q, want %q", spec.ProbeCommand, tc.want)
			}
		})
	}
	preset := testPreset(t, "windows", "taplo")
	spec := testPresetSpec(t, Specs(map[string]settings.LSPServer{preset.Name: testPresetSettings(preset)}, "windows"), preset.Name)
	if len(spec.ProbeCommand) != 0 {
		t.Errorf("unwrapped preset probe command = %q", spec.ProbeCommand)
	}
}
