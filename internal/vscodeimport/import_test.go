package vscodeimport

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/colortheme"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestImportTerminalEnv(t *testing.T) {
	userDir := filepath.Join(t.TempDir(), "User")
	writeSourceFixture(t, filepath.Join(userDir, "settings.json"), `{
		"terminal.integrated.env.osx": {
			"APP_ENV": "mac", "EMPTY": "", "NEW_EMPTY": "", "NULL": null, "NUMBER": 1,
			"": "bad", "BAD=NAME": "bad", "BAD\u0000NAME": "bad", "NUL": "\u0000"
		},
		"terminal.integrated.env.linux": {"APP_ENV": "linux", "EMPTY": "", "NEW_EMPTY": ""},
		"terminal.integrated.env.windows": {"APP_ENV": "win", "EMPTY": "", "NEW_EMPTY": ""},
		"terminal.integrated.env.freebsd": {"APP_ENV": "ignored"}
	}`)
	for _, tc := range []struct{ goos, value string }{
		{"darwin", "mac"}, {"linux", "linux"}, {"windows", "win"}, {"freebsd", ""},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			writeSourceFixture(t, path, `{"terminal.env":{"APP_ENV":"old","KEEP":"keep","EMPTY":"old","NULL":"keep"}}`)
			src, err := Read(t.Context(), Install{UserDir: userDir}, tc.goos)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"APP_ENV": "old", "KEEP": "keep", "EMPTY": "old", "NULL": "keep"}
			var wantKeys []string
			if tc.value != "" {
				want["APP_ENV"] = tc.value
				want["EMPTY"] = ""
				want["NEW_EMPTY"] = ""
				wantKeys = []string{"terminal.env"}
			}
			if preview := src.Preview(); preview.Settings != len(wantKeys) || len(preview.Problems) != 0 {
				t.Fatalf("Preview = %+v, want %d settings", preview, len(wantKeys))
			}
			parts, dst := Parts{Settings: true}, Targets{SettingsPath: path}
			if result := Import(t.Context(), src, parts, dst, tc.goos); len(result.Errors) != 0 || !slices.Equal(result.SettingsKeys, wantKeys) {
				t.Fatalf("Import = %+v, want settings keys %v", result, wantKeys)
			}
			if got := readImportSettings(t, path).TerminalEnv; !maps.Equal(got, want) {
				t.Errorf("TerminalEnv = %v, want %v", got, want)
			}
			if result := Import(t.Context(), src, parts, dst, tc.goos); len(result.Errors) != 0 || len(result.SettingsKeys) != 0 {
				t.Errorf("repeated import = %+v, want no changes", result)
			}
		})
	}
}

func TestImportSettingsAndBuiltinTheme(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSourceFixture(t, path, `{
		// keep font comment
		"editor.fontSize": 20,
		"editor.fontFamily": "Target Mono",
		"editor.tabSize": 7,
		"workbench.locale": "zh-Hans",
		"workbench.theme": "dark",
		"workbench.keymap": "jetbrains",
		"files.exclude": [".user"], // keep pattern comment
		"git.ignoredRepositories": ["previous/repo"],
		"git.signoff": true,
		"other.extension.key": { "a": true }, // keep unknown comment
	}`)
	src := &Source{settings: decodeImportSettings(t, `{
		"editor.fontSize": 13,
		"editor.fontFamily": "Target Mono",
		"editor.minimap.enabled": false,
		"diffEditor.renderOverviewRuler": false,
		"editor.mouseWheelZoom": false,
		"files.exclude": { "**/tmp": true, ".user": true },
		"search.useIgnoreFiles": false,
		"git.autofetchPeriod": 90,
		"git.repositoryScanMaxDepth": -1,
		"git.detectSubmodules": false,
		"git.ignoredRepositories": ["../nested/repo", "/local repo", "../nested/repo", ""],
		"git.alwaysSignOff": false,
		"workbench.colorTheme": "Quiet Light",
		"workbench.locale": "en",
		"workbench.theme": "light",
		"workbench.keymap": "vscode"
	}`), builtinThemeID: "quiet-light"}
	parts := Parts{Settings: true, Theme: true}
	dst := Targets{SettingsPath: path}
	got := Import(t.Context(), src, parts, dst, "linux")
	wantKeys := []string{
		"editor.diffOverview", "editor.fontSize", "editor.minimap", "editor.mouseWheelZoom", "files.exclude", "git.autofetchPeriod",
		"git.detectSubmodules", "git.ignoredRepositories", "git.repositoryScanMaxDepth", "git.signoff", "search.useIgnoreFiles", "workbench.colorTheme",
	}
	if len(got.Errors) != 0 || got.ThemeID != "quiet-light" || !slices.Equal(got.SettingsKeys, wantKeys) {
		t.Fatalf("Import = %+v, want %v and quiet-light", got, wantKeys)
	}
	s := readImportSettings(t, path)
	if s.ColorTheme != "quiet-light" || s.EditorFontSize != 13 || s.EditorFontFamily != "Target Mono" || s.EditorTabSize != 7 || s.EditorMinimap || s.EditorDiffOverview || s.EditorMouseWheelZoom || s.SearchUseIgnore ||
		s.GitAutoFetchPeriod != 90 || s.GitSignoff || s.Locale != "zh-Hans" || s.Theme != settings.ThemeDark ||
		!slices.Equal(s.FilesExclude, []string{".user", "**/tmp"}) {
		t.Errorf("imported settings = %+v", s)
	}
	if s.GitRepositoryScanMaxDepth != -1 || s.GitDetectSubmodules ||
		!slices.Equal(s.GitIgnoredRepositories, []string{"../nested/repo", "/local repo", "../nested/repo", ""}) {
		t.Errorf("imported repository settings = %+v", s)
	}
	data := readImportFile(t, path)
	for _, want := range []string{"// keep font comment", "// keep pattern comment",
		`"workbench.keymap": "jetbrains"`, `"other.extension.key": { "a": true }, // keep unknown comment`} {
		if !strings.Contains(data, want) {
			t.Errorf("missing settings text %q", want)
		}
	}
	got = Import(t.Context(), src, parts, dst, "linux")
	if len(got.Errors) != 0 || len(got.SettingsKeys) != 0 || got.ThemeID != "quiet-light" {
		t.Errorf("repeated import = %+v", got)
	}
}

func TestImportRecentRechecksMissingFolders(t *testing.T) {
	userDir := t.TempDir()
	root := t.TempDir()
	keep := filepath.Join(root, "keep")
	removed := filepath.Join(root, "removed")
	for _, dir := range []string{keep, removed} {
		makeSourceDir(t, dir)
		writeSourceWorkspace(t, userDir, filepath.Base(dir), sourceFileURI(dir), 20)
	}
	writeSourceWorkspace(t, userDir, "remote-ssh", "vscode-remote://ssh-remote+host/app", 100)
	writeSourceWorkspace(t, userDir, "remote-other", "vscode-remote://dev-container+abc/app", 105)
	src, err := Read(t.Context(), Install{UserDir: userDir}, runtime.GOOS)
	if err != nil || src.Preview().Recent != 3 {
		t.Fatalf("Read = %+v, %v", src, err)
	}
	if err := os.Remove(removed); err != nil {
		t.Fatal(err)
	}
	dst := Targets{StateDir: filepath.Join(t.TempDir(), "state")}
	got := Import(t.Context(), src, Parts{Recent: true}, dst, runtime.GOOS)
	entries := session.Recent(dst.StateDir)
	if got.RecentAdded != 2 || got.RecentSkipped != 2 || len(got.Errors) != 0 || len(entries) != 2 || entries[0].Path != "ssh://host/app" || entries[1].Path != keep {
		t.Errorf("Import = %+v, recent = %+v", got, entries)
	}
}

func TestImportRecentPreviewAndLimit(t *testing.T) {
	userDir, root := t.TempDir(), t.TempDir()
	var paths []string
	for i := range session.RecentLimit + 2 {
		name := fmt.Sprintf("root-%02d", i)
		dir := filepath.Join(root, name)
		makeSourceDir(t, dir)
		writeSourceWorkspace(t, userDir, name, sourceFileURI(dir), int64(i+10))
		paths = append(paths, dir)
	}
	writeSourceWorkspace(t, userDir, "remote", "vscode-remote://dev-container+abc/app", 100)
	writeSourceWorkspace(t, userDir, "missing", sourceFileURI(filepath.Join(root, "missing")), 110)
	writeSourceFixture(t, filepath.Join(userDir, workspaceStorage, "multi-root", "workspace.json"),
		`{"workspace":"file:///example.code-workspace"}`)
	src, err := Read(t.Context(), Install{UserDir: userDir}, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	if got := src.Preview().Recent; got != session.RecentLimit {
		t.Fatalf("Preview().Recent = %d, want %d", got, session.RecentLimit)
	}
	if err := os.Remove(paths[len(paths)-1]); err != nil {
		t.Fatal(err)
	}
	dst := Targets{StateDir: t.TempDir()}
	got := Import(t.Context(), src, Parts{Recent: true}, dst, runtime.GOOS)
	entries := session.Recent(dst.StateDir)
	if got.RecentAdded != session.RecentLimit || got.RecentSkipped != 4 || len(got.Errors) != 0 || len(entries) != session.RecentLimit {
		t.Fatalf("Import = %+v, recent count = %d, want %d added and 4 skipped", got, len(entries), session.RecentLimit)
	}
	for i, entry := range entries {
		if want := paths[len(paths)-2-i]; entry.Path != want {
			t.Errorf("Recent()[%d].Path = %q, want %q", i, entry.Path, want)
		}
	}
}

func TestImportPartFailuresKeepIndependentResults(t *testing.T) {
	dir := t.TempDir()
	src := &Source{
		settings: decodeImportSettings(t, `{"editor.tabSize": 2}`),
		rawBindings: decodeImportBindings(t, `[
			{"key":"ctrl+s", "command":"workbench.action.files.save"},
			{"key":"ctrl+s", "command":"workbench.action.files.save"},
			null
		]`),
		themePath: filepath.Join(dir, "bad.json"),
	}
	writeSourceFixture(t, src.themePath, `{"colors":`)
	dst := Targets{
		SettingsPath: filepath.Join(dir, "nested", "settings.jsonc"), KeybindingsPath: filepath.Join(dir, "keybindings.json"),
		ThemesDir: filepath.Join(dir, "themes"),
	}
	const malformed = `[ { invalid binding } ]`
	writeSourceFixture(t, dst.KeybindingsPath, malformed)
	got := Import(t.Context(), src, Parts{Settings: true, Keybindings: true, Theme: true}, dst, "linux")
	if !slices.Equal(got.SettingsKeys, []string{"editor.tabSize"}) || got.BindingsSkipped != 1 || got.BindingsAdded != 0 ||
		got.ThemeID != "" || !slices.Equal(importErrorParts(got), []Part{PartKeybindings, PartTheme}) {
		t.Errorf("Import = %+v", got)
	}
	if readImportFile(t, dst.KeybindingsPath) != malformed || readImportSettings(t, dst.SettingsPath).EditorTabSize != 2 {
		t.Errorf("failed keybinding target changed or settings update was lost")
	}
}

func TestImportThemeActivation(t *testing.T) {
	dir := t.TempDir()
	src := &Source{themePath: filepath.Join(dir, "theme.json")}
	writeSourceFixture(t, src.themePath, `{"name":"Extension Night","colors":{"editor.background":"#101820"}}`)
	dst := Targets{SettingsPath: filepath.Join(dir, "settings.jsonc"), ThemesDir: filepath.Join(dir, "themes")}
	got := Import(t.Context(), src, Parts{Theme: true}, dst, "linux")
	if got.ThemeID != "user:extension-night" || len(got.Errors) != 0 || !slices.Equal(got.SettingsKeys, []string{"workbench.colorTheme"}) ||
		readImportSettings(t, dst.SettingsPath).ColorTheme != got.ThemeID {
		t.Fatalf("Import = %+v", got)
	}
	if items, warnings := colortheme.LoadDir(dst.ThemesDir); len(items) != 1 || len(warnings) != 0 || items[0].ID != got.ThemeID {
		t.Errorf("imported themes = %+v, warnings = %+v", items, warnings)
	}
}

func TestImportSettingsSaveFailureKeepsStoredTheme(t *testing.T) {
	dir := t.TempDir()
	src := &Source{
		settings:  decodeImportSettings(t, `{"editor.fontSize": 18}`),
		themePath: filepath.Join(dir, "theme.json"),
	}
	writeSourceFixture(t, src.themePath, `{"name":"Extension Night","colors":{"editor.background":"#101820"}}`)
	// Theme storage creates a directory at the settings path before Save runs.
	path := filepath.Join(dir, "settings.jsonc")
	dst := Targets{SettingsPath: path, ThemesDir: path}
	got := Import(t.Context(), src, Parts{Settings: true, Theme: true}, dst, "linux")
	if got.ThemeID != "" || len(got.SettingsKeys) != 0 || !slices.Equal(importErrorParts(got), []Part{PartSettings, PartTheme}) {
		t.Errorf("Import = %+v", got)
	}
	if items, warnings := colortheme.LoadDir(dst.ThemesDir); len(items) != 1 || len(warnings) != 0 || items[0].ID != "user:extension-night" {
		t.Errorf("themes after failed save = %+v, warnings = %+v", items, warnings)
	}
}

func TestImportRefusesMalformedSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	const malformed = `{"editor.fontSize": 20, "unknown":` + "\n"
	writeSourceFixture(t, path, malformed)
	src := &Source{settings: decodeImportSettings(t, `{"editor.fontSize": 13}`), builtinThemeID: "quiet-light"}
	got := Import(t.Context(), src, Parts{Settings: true, Theme: true}, Targets{SettingsPath: path}, "linux")
	if len(got.SettingsKeys) != 0 || got.ThemeID != "" || !slices.Equal(importErrorParts(got), []Part{PartSettings, PartTheme}) {
		t.Errorf("Import = %+v", got)
	}
	if readImportFile(t, path) != malformed {
		t.Error("malformed settings changed")
	}
}

func TestImportEmptyTargets(t *testing.T) {
	parts := Parts{Recent: true, Settings: true, Keybindings: true, Theme: true}
	got := Import(t.Context(), &Source{}, parts, Targets{}, "linux")
	if len(got.Errors) != 0 {
		t.Errorf("Import without source data = %+v", got)
	}
	src := &Source{
		recent:         []session.RecentEntry{{Path: t.TempDir()}},
		settings:       decodeImportSettings(t, `{"editor.fontSize": 16}`),
		rawBindings:    decodeImportBindings(t, `[{"key":"ctrl+s", "command":"workbench.action.files.save"}]`),
		builtinThemeID: "quiet-light",
	}
	got = Import(t.Context(), src, parts, Targets{}, "linux")
	if !slices.Equal(importErrorParts(got), []Part{PartRecent, PartKeybindings, PartSettings, PartTheme}) {
		t.Errorf("Import to empty targets = %+v", got)
	}
}

func TestImportConcurrentSettings(t *testing.T) {
	dst := Targets{SettingsPath: filepath.Join(t.TempDir(), "settings.jsonc")}
	sources := []*Source{
		{settings: decodeImportSettings(t, `{"editor.fontSize": 18, "files.exclude": {".one": true}}`)},
		{settings: decodeImportSettings(t, `{"editor.tabSize": 2, "files.exclude": {".two": true}}`)},
	}
	var group sync.WaitGroup
	for _, src := range sources {
		group.Go(func() {
			got := Import(t.Context(), src, Parts{Settings: true}, dst, "linux")
			if len(got.Errors) != 0 || len(got.SettingsKeys) != 2 {
				t.Errorf("Import = %+v", got)
			}
		})
	}
	group.Wait()
	s := readImportSettings(t, dst.SettingsPath)
	if s.EditorFontSize != 18 || s.EditorTabSize != 2 || !slices.Contains(s.FilesExclude, ".one") || !slices.Contains(s.FilesExclude, ".two") {
		t.Errorf("concurrent import lost settings: %+v", s)
	}
}

func TestImportCancellationKeepsCompletedRecent(t *testing.T) {
	dir := t.TempDir()
	src := &Source{
		recent:   []session.RecentEntry{{Path: t.TempDir()}},
		settings: decodeImportSettings(t, `{"editor.fontSize": 20}`),
	}
	dst := Targets{StateDir: dir, SettingsPath: filepath.Join(dir, "settings.jsonc")}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	importSettingsMu.Lock()
	done := make(chan Result, 1)
	go func() { done <- Import(ctx, src, Parts{Recent: true, Settings: true}, dst, "linux") }()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for len(session.Recent(dir)) == 0 && ctx.Err() == nil {
		select {
		case <-tick.C:
		case <-ctx.Done():
		}
	}
	cancel()
	importSettingsMu.Unlock()
	got := <-done
	if got.RecentAdded != 1 || len(got.SettingsKeys) != 0 || len(got.Errors) != 0 {
		t.Errorf("Import after cancellation = %+v", got)
	}
	if _, err := os.Stat(dst.SettingsPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("settings path after cancellation: %v", err)
	}
}

func importErrorParts(result Result) []Part {
	var parts []Part
	for _, failure := range result.Errors {
		parts = append(parts, failure.Part)
	}
	return parts
}

func readImportSettings(t *testing.T, path string) settings.Settings {
	t.Helper()
	s, _, err := settings.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readImportFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
