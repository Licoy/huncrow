package vscodeimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"github.com/Licoy/huncrow/internal/colortheme"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
)

// Parts selects which data to import from VS Code.
type Parts struct{ Recent, Settings, Keybindings, Theme, Snippets bool }

// Targets identifies the files and directories that receive imported data.
type Targets struct{ SettingsPath, KeybindingsPath, StateDir, ThemesDir, SnippetsDir string }

// Part identifies a selectable piece of data.
type Part string

const (
	PartRecent      Part = "recent"
	PartSettings    Part = "settings"
	PartKeybindings Part = "keybindings"
	PartTheme       Part = "theme"
	PartSnippets    Part = "snippets"
)

// PartError identifies which import operation failed.
type PartError struct {
	Part Part
	Err  error
}

// Result describes the completed import operations. Callers own its slices
// and must synchronize shared mutations.
type Result struct {
	RecentAdded     int // New folders retained after the merge.
	RecentSkipped   int // Unsupported workspace records and unavailable folders.
	SettingsKeys    []string
	BindingsAdded   int
	BindingsSkipped int
	ThemeID         string
	SnippetsAdded   int
	SnippetsSkipped int // Files whose names already exist in the target.
	Errors          []PartError
}

// ponytail: serialize settings read-modify-write for imports within this
// process. A per-path lock would allow parallel imports to separate targets.
var importSettingsMu sync.Mutex

// Import merges the selected data into the targets. A failed part does not
// prevent remaining parts from running. Cancellation stops before the next part.
func Import(ctx context.Context, src *Source, parts Parts, dst Targets, goos string) Result {
	var result Result
	if src == nil {
		return result
	}
	if parts.Recent && ctx.Err() == nil {
		result.importRecent(src, dst.StateDir)
	}
	if parts.Keybindings && ctx.Err() == nil {
		result.importBindings(src.rawBindings, dst.KeybindingsPath, goos)
	}
	if parts.Snippets && ctx.Err() == nil {
		result.importSnippets(ctx, src, dst.SnippetsDir)
	}
	if (parts.Settings || parts.Theme) && ctx.Err() == nil {
		result.importSettings(ctx, src, parts, dst, goos)
	}
	return result
}

func (result *Result) addError(part Part, err error) {
	if err != nil {
		result.Errors = append(result.Errors, PartError{part, err})
	}
}

func (result *Result) importRecent(src *Source, dir string) {
	result.RecentSkipped = src.recentSkipped
	var entries []session.RecentEntry
	var validationErr error
	for _, entry := range src.recent {
		if remoteuri.IsSSH(entry.Path) {
			entries = append(entries, entry)
			continue
		}
		info, err := os.Stat(entry.Path)
		if err == nil && info.IsDir() {
			entries = append(entries, entry)
			continue
		}
		result.RecentSkipped++
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			validationErr = errors.Join(validationErr, err)
		}
	}
	var mergeErr error
	if len(entries) > 0 {
		if dir == "" {
			mergeErr = errors.New("recent state directory is empty")
		} else {
			result.RecentAdded, mergeErr = session.MergeRecent(dir, entries)
		}
	}
	result.addError(PartRecent, errors.Join(validationErr, mergeErr))
}

func (result *Result) importBindings(raw []json.RawMessage, path, goos string) {
	bindings, skipped := mapKeybindings(raw, goos)
	result.BindingsSkipped = skipped
	if len(bindings) == 0 {
		return
	}
	if path == "" {
		result.addError(PartKeybindings, errors.New("keybindings path is empty"))
		return
	}
	added, err := keymap.AppendUser(path, goos, bindings)
	if err != nil {
		result.addError(PartKeybindings, err)
		return
	}
	result.BindingsAdded = added
	result.BindingsSkipped += len(bindings) - added
}

func (result *Result) importSettings(ctx context.Context, src *Source, parts Parts, dst Targets, goos string) {
	var mapped []mappedSetting
	if parts.Settings {
		mapped = mapSettings(src.settings, goos)
	}
	hasTheme := parts.Theme && (src.themePath != "" || src.builtinThemeID != "")
	if len(mapped) == 0 && !hasTheme {
		return
	}
	importSettingsMu.Lock()
	defer importSettingsMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	next, err := loadImportSettings(dst.SettingsPath)
	if err != nil {
		result.addSettingsErrors(err, len(mapped) > 0, hasTheme && ctx.Err() == nil)
		return
	}
	var keys []string
	for _, value := range mapped {
		if value.apply(&next) {
			keys = append(keys, value.key)
		}
	}
	settingsChanged := len(keys) > 0
	var themeID string
	if hasTheme && ctx.Err() == nil {
		themeID, err = importTheme(src, dst.ThemesDir)
		result.addError(PartTheme, err)
	}
	themeChanged := themeID != "" && themeID != next.ColorTheme
	if themeChanged {
		next.ColorTheme = themeID
		keys = append(keys, "workbench.colorTheme")
	}
	result.ThemeID = themeID
	if len(keys) == 0 {
		return
	}
	if err := saveImportSettings(dst.SettingsPath, next); err != nil {
		result.addSettingsErrors(err, settingsChanged, themeChanged)
		if themeChanged {
			result.ThemeID = ""
		}
		return
	}
	slices.Sort(keys)
	result.SettingsKeys = keys
}

func (result *Result) addSettingsErrors(err error, settings, theme bool) {
	if settings {
		result.addError(PartSettings, err)
	}
	if theme {
		result.addError(PartTheme, err)
	}
}

func loadImportSettings(path string) (settings.Settings, error) {
	if path == "" {
		return settings.Settings{}, errors.New("settings path is empty")
	}
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return settings.Settings{}, err
	}
	if err == nil && !info.Mode().IsRegular() {
		return settings.Settings{}, fmt.Errorf("%w: %s", fsutil.ErrNotRegular, path)
	}
	current, warnings, err := settings.Load(path)
	if err != nil {
		return settings.Settings{}, err
	}
	for _, warning := range warnings {
		if warning.Key == "" {
			return settings.Settings{}, fmt.Errorf("parse settings %q at line %d: %s", path, warning.Line, warning.Msg)
		}
	}
	return current, nil
}

func importTheme(src *Source, dir string) (string, error) {
	if src.themePath == "" {
		return src.builtinThemeID, nil
	}
	stored, err := colortheme.ImportFile(src.themePath, dir)
	if err != nil {
		return "", err
	}
	if len(stored) == 0 {
		return "", errors.New("no importable themes in the selected extension")
	}
	return stored[0].ID, nil
}

func saveImportSettings(path string, next settings.Settings) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return settings.Save(path, next)
}
