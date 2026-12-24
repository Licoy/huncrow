package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/colortheme"
	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// Theme gallery filter categories.
const (
	themeFilterAll = iota
	themeFilterDual
	themeFilterDark
	themeFilterLight
	themeFilterCustom
)

const themeImportTimeout = 30 * time.Second

// themeState holds the color theme registry, live-reload watcher state,
// import/customization UI fields, and cached widget themes.
type themeState struct {
	reg        *colortheme.Registry
	regVersion uint64
	watching   bool
	loadGen    uint64

	importing       bool
	importGen       uint64
	importURL       string
	importErr       string
	filterCat       int
	customName      string
	customOpen      bool
	customSelectAll bool
	creatingCustom  bool
	customInput     ui.Handle

	// updateFn overrides w.update for async theme completions in tests when no
	// native window is attached.
	updateFn func(func())

	// version increments whenever the resolved active palette changes.
	version uint64

	// Cached resolution keyed by (themeID, mode, systemDark, customizations, regVersion).
	cachedValid    bool
	cachedThemeID  string
	cachedMode     theme.Mode
	cachedSysDark  bool
	cachedRegVer   uint64
	cachedCustom   map[string]string
	cachedResolved colortheme.Resolved
	cachedPalette  theme.Palette

	// Cached widget themes keyed by palette value for pointer stability on idle frames.
	cachedEditorPal   theme.Palette
	cachedEditor      [3]*editor.Theme
	cachedDiff        [3]*editor.Theme
	cachedTerminalPal theme.Palette
	cachedTerminal    *terminal.Theme
	syncedTermVer     uint64

	// Markdown cache validation state.
	mdThemeVer uint64
	mdThemePal theme.Palette

	// Last OS appearance source pushed to mygo.Theme.SetSource.
	sourceSynced bool
	lastSource   mygo.ThemeSource
}

// initThemes initializes the built-in color theme registry.
func (w *Workbench) initThemes() {
	if w.themes.reg == nil {
		w.themes.reg = colortheme.NewRegistry(nil)
		w.themes.regVersion = 1
	}
}

// themeRegistry returns the active registry, initializing built-ins lazily.
func (w *Workbench) themeRegistry() *colortheme.Registry {
	w.initThemes()
	return w.themes.reg
}

// themesDir returns the user's custom/imported themes directory, or "" if
// UserData is unset.
func (w *Workbench) themesDir() string {
	if w.opts.UserData == "" {
		return ""
	}
	return filepath.Join(w.opts.UserData, "themes")
}

// activeThemeID returns the effective theme ID (falling back to DefaultID).
func (w *Workbench) activeThemeID() string {
	id := strings.TrimSpace(w.set.ColorTheme)
	if id == "" {
		return colortheme.DefaultID
	}
	return id
}

func colorthemeMode(m theme.Mode) colortheme.Mode {
	switch m {
	case theme.ModeLight:
		return colortheme.ModeLight
	case theme.ModeDark:
		return colortheme.ModeDark
	}
	return colortheme.ModeSystem
}

// desiredThemeSource computes the OS appearance source for the resolved theme
// and user mode: single-mode themes override the OS appearance so native
// window chrome and scrollbars match, while dual-mode themes follow mode.
func desiredThemeSource(res colortheme.Resolved, m theme.Mode) mygo.ThemeSource {
	switch res.Theme.Kind {
	case colortheme.KindDark:
		return mygo.ThemeDark
	case colortheme.KindLight:
		return mygo.ThemeLight
	}
	return themeSource(m)
}

// loadUserThemes loads user themes from <UserData>/themes in the background
// with a generation guard and refreshes the registry on the main thread.
func (w *Workbench) loadUserThemes() {
	dir := w.themesDir()
	if dir == "" {
		return
	}
	w.initThemes()
	w.themes.loadGen++
	gen := w.themes.loadGen
	go func() {
		user, _ := colortheme.LoadDir(dir)
		w.updateLive(func() {
			if gen != w.themes.loadGen {
				return
			}
			w.applyLoadedUserThemes(user)
		})
	}()
}

// applyLoadedUserThemes replaces the registry's user themes and invalidates caches.
func (w *Workbench) applyLoadedUserThemes(user []colortheme.Theme) {
	w.themes.reg = colortheme.NewRegistry(user)
	w.themes.regVersion++
	w.themes.cachedValid = false
	w.syncThemeSource()
	if w.win != nil {
		w.win.Invalidate()
	}
}

// themeUpdate runs fn on the UI thread, routing through the test hook when set.
func (w *Workbench) themeUpdate(fn func()) {
	if w.themes.updateFn != nil {
		w.themes.updateFn(fn)
		return
	}
	w.update(fn)
}

// watchThemes watches <UserData>/themes for .json edits so editing a custom
// theme in Huncrow and saving reloads the active theme immediately.
func (w *Workbench) watchThemes() {
	dir := w.themesDir()
	if dir == "" || w.themes.watching || w.win == nil || w.shutDown {
		return
	}
	w.themes.watching = true
	ctx := w.ctx
	go func() {
		fw, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
			Ignore: func(path string, isDir bool) bool {
				if path == "." {
					return false
				}
				if isDir {
					return true
				}
				return !strings.HasSuffix(strings.ToLower(path), ".json")
			},
		})
		if err != nil {
			w.updateLive(func() { w.themes.watching = false })
			return
		}
		defer fw.Close()
		for {
			events, err := fw.Next(ctx)
			if err != nil {
				w.updateLive(func() { w.themes.watching = false })
				return
			}
			for _, ev := range events {
				if strings.HasSuffix(strings.ToLower(ev.Path), ".json") {
					w.updateLive(w.loadUserThemes)
					break
				}
			}
		}
	}()
}

// invalidateThemeCache clears the cached theme resolution so the next frame
// re-resolves from the registry and customizations.
func (w *Workbench) invalidateThemeCache() {
	w.themes.cachedValid = false
}

// resolveTheme resolves the active theme for systemDark, reusing the cached
// palette on idle frames to avoid allocations.
func (w *Workbench) resolveTheme(systemDark bool) (colortheme.Resolved, *theme.Palette) {
	reg := w.themeRegistry()
	th := &w.themes
	id := w.activeThemeID()
	if th.cachedValid &&
		th.cachedThemeID == id &&
		th.cachedMode == w.mode &&
		th.cachedSysDark == systemDark &&
		th.cachedRegVer == th.regVersion &&
		maps.Equal(th.cachedCustom, w.set.ColorCustomizations) {
		return th.cachedResolved, &th.cachedPalette
	}
	res := reg.Resolve(id, colorthemeMode(w.mode), systemDark, w.set.ColorCustomizations)
	pal := theme.FromScheme(res.Scheme)
	th.cachedValid = true
	th.cachedThemeID = id
	th.cachedMode = w.mode
	th.cachedSysDark = systemDark
	th.cachedRegVer = th.regVersion
	if len(w.set.ColorCustomizations) == 0 {
		th.cachedCustom = nil
	} else {
		th.cachedCustom = maps.Clone(w.set.ColorCustomizations)
	}
	th.cachedResolved = res
	th.cachedPalette = pal
	th.version++
	return res, &th.cachedPalette
}

// currentPalette returns the most recently resolved palette, resolving lazily
// if no frame has run yet.
func (w *Workbench) currentPalette() *theme.Palette {
	if w.themes.cachedValid {
		return &w.themes.cachedPalette
	}
	_, pal := w.resolveTheme(w.mode == theme.ModeDark)
	return pal
}

// syncThemeSource updates mygo.Theme.SetSource to match the active theme's kind
// and w.mode whenever a window is attached and the desired source changes.
func (w *Workbench) syncThemeSource() {
	if w.win == nil || !w.isActiveWindow() {
		return
	}
	res := w.themeRegistry().Resolve(w.activeThemeID(), colorthemeMode(w.mode), w.themes.cachedSysDark, nil)
	src := desiredThemeSource(res, w.mode)
	if !w.themes.sourceSynced || w.themes.lastSource != src {
		w.themes.sourceSynced = true
		w.themes.lastSource = src
		if mygo.Theme.Source() != src {
			mygo.Theme.SetSource(src)
		}
	}
}

// applyTheme resolves the active color theme for this frame, keeps OS
// appearance synchronized for single-mode themes, applies the palette to c,
// and updates active terminals if the palette changed.
func (w *Workbench) applyTheme(c *ui.Context) *theme.Palette {
	res, pal := w.resolveTheme(c.Theme().Dark)
	if w.win != nil && w.isActiveWindow() {
		src := desiredThemeSource(res, w.mode)
		if !w.themes.sourceSynced || w.themes.lastSource != src {
			w.themes.sourceSynced = true
			w.themes.lastSource = src
			mygo.Theme.SetSource(src)
		}
	}
	w.ensureBackdrop()
	pal.Backdrop = w.backdropPalette(w.backdrop.material && c.Vibrancy() && !c.Preferences().ReduceTransparency)
	applied := theme.ApplyPaletteWithFont(c, pal, w.set.WorkbenchFontFamily)
	w.syncTerminalThemes(applied)
	return applied
}

// setColorTheme activates the theme with id and persists it to settings.json.
func (w *Workbench) setColorTheme(id string) {
	if strings.TrimSpace(id) == "" {
		id = colortheme.DefaultID
	}
	w.set.ColorTheme = id
	w.invalidateThemeCache()
	w.syncThemeSource()
	w.commitSettings()
	if w.win != nil {
		w.win.Invalidate()
	}
}

// editorTheme returns a cached *editor.Theme matching palette p.
func (w *Workbench) editorTheme(p *theme.Palette) *editor.Theme {
	return w.editorThemeForMode(p, theme.UnnecessaryTokensNone)
}

// editorThemeFor returns a cached *editor.Theme matching palette p and any
// active unnecessary-code dimming overlay on buf.
func (w *Workbench) editorThemeFor(p *theme.Palette, buf *editor.Buffer) *editor.Theme {
	return w.editorThemeForMode(p, w.bufferUnnecessaryMode(buf))
}

// diffTheme is editorThemeFor for a diff whose new side is buf, nil for none
// with unnecessary code to dim.
func (w *Workbench) diffTheme(p *theme.Palette, buf *editor.Buffer) *editor.Theme {
	mode := theme.UnnecessaryTokensNone
	if buf != nil {
		mode = w.bufferUnnecessaryMode(buf)
	}
	base := w.editorThemeForMode(p, mode)
	if !p.Backdrop.On || int(mode) >= len(w.themes.cachedDiff) {
		return base
	}
	if w.themes.cachedDiff[mode] == nil {
		t := *base
		t.Background = p.DiffFill()
		w.themes.cachedDiff[mode] = &t
	}
	return w.themes.cachedDiff[mode]
}

func (w *Workbench) editorThemeForMode(p *theme.Palette, mode theme.UnnecessaryTokenMode) *editor.Theme {
	if p == nil {
		p = w.currentPalette()
	}
	if w.themes.cachedEditorPal != *p {
		w.themes.cachedEditorPal = *p
		w.themes.cachedEditor = [3]*editor.Theme{}
		w.themes.cachedDiff = [3]*editor.Theme{}
	}
	if int(mode) >= len(w.themes.cachedEditor) {
		mode = theme.UnnecessaryTokensNone
	}
	if w.themes.cachedEditor[mode] == nil {
		w.themes.cachedEditor[mode] = theme.EditorWithUnnecessary(p, mode)
	}
	return w.themes.cachedEditor[mode]
}

// terminalTheme returns a cached *terminal.Theme matching palette p.
func (w *Workbench) terminalTheme(p *theme.Palette) *terminal.Theme {
	if p == nil {
		p = w.currentPalette()
	}
	// The view's region draws the backdrop: it leaves the terminal's colors be.
	pal := *p
	pal.Backdrop = theme.Backdrop{}
	if w.themes.cachedTerminal != nil && w.themes.cachedTerminalPal == pal {
		return w.themes.cachedTerminal
	}
	w.themes.cachedTerminalPal = pal
	w.themes.cachedTerminal = theme.Terminal(p)
	return w.themes.cachedTerminal
}

// syncTerminalThemes pushes the current terminal theme to all running terminal
// sessions whenever the active palette version advances.
func (w *Workbench) syncTerminalThemes(p *theme.Palette) {
	if w.themes.syncedTermVer == w.themes.version {
		return
	}
	w.themes.syncedTermVer = w.themes.version
	tt := w.terminalTheme(p)
	for _, s := range w.term.sessions {
		if s.term != nil && s.theme != tt {
			s.theme = tt
			s.term.SetTheme(tt, tt)
		}
	}
}

// importThemeFromURL downloads and imports a theme from vscodethemes.com,
// VS Code Marketplace, OpenVSX, an extension ID, or a direct .json/.vsix URL.
func (w *Workbench) importThemeFromURL(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		w.themes.importErr = themeStrImportEmptyInput()
		return
	}
	dir := w.themesDir()
	if dir == "" {
		w.themes.importErr = themeStrNoUserData()
		return
	}
	if w.themes.importing {
		return
	}
	w.themes.importing = true
	w.themes.importErr = ""
	w.themes.importGen++
	gen := w.themes.importGen
	var proxy *netproxy.Snapshot
	if w.opts.Proxy != nil {
		snapshot := w.opts.Proxy.Current()
		proxy = &snapshot
	}
	ctx, cancel := context.WithTimeout(w.ctx, themeImportTimeout)
	go func() {
		defer cancel()
		imported, err := fetchThemeFromURL(ctx, raw, dir, proxy)
		var user []colortheme.Theme
		if err == nil && len(imported) > 0 {
			user, _ = colortheme.LoadDir(dir)
		}
		w.updateLive(func() {
			if gen != w.themes.importGen {
				return
			}
			w.themes.importing = false
			if err != nil {
				w.themes.importErr = themeStrImportFailed(remoteThemeImportError(err))
				w.toast(w.themes.importErr)
				return
			}
			if len(imported) == 0 {
				w.themes.importErr = themeStrImportEmpty()
				w.toast(themeStrImportEmpty())
				return
			}
			w.themes.importURL = ""
			w.themes.importErr = ""
			w.applyLoadedUserThemes(user)
			w.watchThemes()
			w.setColorTheme(imported[0].ID)
			w.toast(themeStrImported(imported[0].Name, len(imported)))
		})
	}()
}

func remoteThemeImportError(err error) string {
	message := err.Error()
	// Registry errors can contain both the OpenVSX and Marketplace failures.
	if errors.Is(err, colortheme.ErrRemoteTransfer) {
		message = strings.ReplaceAll(message, colortheme.ErrRemoteTransfer.Error(), locales.ThemeImportDownloadFailed())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		message = strings.ReplaceAll(message, context.DeadlineExceeded.Error(), locales.ThemeImportDownloadTimeout())
	}
	return message
}

func fetchThemeFromURL(ctx context.Context, raw, dir string, proxy *netproxy.Snapshot) ([]colortheme.Theme, error) {
	if proxy == nil {
		return colortheme.FetchRemote(ctx, raw, dir, nil)
	}
	client, err := proxy.Client(ctx, &http.Client{Timeout: themeImportTimeout})
	if err != nil {
		// Preserve FetchRemote's input validation order for a broken proxy configuration.
		if _, sourceErr := colortheme.ParseSource(raw); sourceErr != nil {
			return nil, sourceErr
		}
		return nil, err
	}
	defer client.CloseIdleConnections()
	return colortheme.FetchRemote(ctx, raw, dir, &colortheme.FetchOptions{Client: client})
}

// importThemeFromFile opens a native file dialog for .json / .vsix files and
// imports the selected theme into <UserData>/themes.
func (w *Workbench) importThemeFromFile() {
	dir := w.themesDir()
	if dir == "" || w.win == nil || w.themes.importing {
		return
	}
	w.themes.importing = true
	w.themes.importErr = ""
	w.themes.importGen++
	gen := w.themes.importGen
	win := w.win
	title := themeStrImportFileTitle()
	btnLabel := themeStrImportButton()
	filterName := themeStrImportFilterName()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       title,
			ButtonLabel: btnLabel,
			Filters: []mygo.FileFilter{{
				Name:       filterName,
				Extensions: []string{"json", "vsix"},
			}},
		})
		if err != nil || len(paths) == 0 {
			w.update(func() {
				if gen == w.themes.importGen {
					w.themes.importing = false
				}
			})
			return
		}
		imported, importErr := colortheme.ImportFile(paths[0], dir)
		var user []colortheme.Theme
		if importErr == nil && len(imported) > 0 {
			user, _ = colortheme.LoadDir(dir)
		}
		w.update(func() {
			if gen != w.themes.importGen {
				return
			}
			w.themes.importing = false
			if importErr != nil {
				w.themes.importErr = themeStrImportFailed(importErr.Error())
				w.toast(w.themes.importErr)
				return
			}
			if len(imported) == 0 {
				w.themes.importErr = themeStrImportEmpty()
				w.toast(themeStrImportEmpty())
				return
			}
			w.themes.importErr = ""
			w.applyLoadedUserThemes(user)
			w.watchThemes()
			w.setColorTheme(imported[0].ID)
			w.toast(themeStrImported(imported[0].Name, len(imported)))
		})
	}()
}

// toggleCustomThemeCreator opens or closes the inline custom theme creation
// bar in the Import & Customize card.
func (w *Workbench) toggleCustomThemeCreator() {
	if w.themes.customOpen {
		w.closeCustomThemeCreator()
		return
	}
	w.openCustomThemeCreator()
}

// openCustomThemeCreator opens the inline custom theme creation bar with a
// unique suggested default name and clears any stale import error.
func (w *Workbench) openCustomThemeCreator() {
	w.themes.importErr = ""
	w.themes.customOpen = true
	w.themes.customName = w.suggestCustomThemeName()
	w.themes.customSelectAll = true
}

// closeCustomThemeCreator dismisses the inline custom theme creation bar.
func (w *Workbench) closeCustomThemeCreator() {
	w.themes.customOpen = false
	w.themes.customName = ""
	w.themes.customSelectAll = false
	w.themes.importErr = ""
	w.themes.customInput.CancelFocus()
}

// suggestCustomThemeName computes a unique non-empty default name for a custom
// theme cloned from the currently active theme (e.g. "Huncrow Custom",
// "Huncrow Custom 2", "Dracula Custom").
func (w *Workbench) suggestCustomThemeName() string {
	reg := w.themeRegistry()
	baseName := locales.AppName()
	if cur, ok := reg.Lookup(w.activeThemeID()); ok {
		if n := strings.TrimSpace(cur.Name); n != "" {
			baseName = n
		}
	}
	prefix := customThemeNamePrefix(baseName)
	used := make(map[string]bool)
	for _, th := range reg.List() {
		used[strings.ToLower(strings.TrimSpace(th.Name))] = true
	}
	if !used[strings.ToLower(prefix)] {
		return prefix
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s %d", prefix, n)
		if !used[strings.ToLower(candidate)] {
			return candidate
		}
	}
}

func customThemeNamePrefix(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return locales.ThemeDefaultCustomName()
	}
	fields := strings.Fields(base)
	if len(fields) >= 2 && isDigits(fields[len(fields)-1]) && customThemeSuffix(fields[len(fields)-2]) {
		return strings.Join(fields[:len(fields)-1], " ")
	}
	if customThemeSuffix(fields[len(fields)-1]) {
		return strings.Join(fields, " ")
	}
	return base + " " + locales.ThemeCustomSuffix()
}

func customThemeSuffix(s string) bool {
	for _, lang := range [...]string{"en", "zh-Hans", "zh-Hant"} {
		if strings.EqualFold(s, locales.In(lang).ThemeCustomSuffix()) {
			return true
		}
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// createCustomTheme clones the active theme into an editable JSON file in
// <UserData>/themes, activates it, starts watching for saves, and opens it.
// When customName is empty, a unique non-empty default name is chosen
// automatically.
func (w *Workbench) createCustomTheme() {
	dir := w.themesDir()
	if dir == "" || w.themes.creatingCustom {
		return
	}
	name := strings.TrimSpace(w.themes.customName)
	autoName := name == ""
	var autoPrefix string
	if autoName {
		name = w.suggestCustomThemeName()
		autoPrefix = customThemeNamePrefix(name)
		w.themes.customName = name
	}
	baseID := w.activeThemeID()
	w.themes.creatingCustom = true
	w.themes.importErr = ""
	w.themes.loadGen++
	gen := w.themes.loadGen
	go func() {
		targetName := name
		if autoName {
			targetName = colortheme.NextCustomThemeName(dir, autoPrefix)
		}
		created, err := colortheme.CreateCustomTheme(dir, targetName, baseID)
		var user []colortheme.Theme
		if err == nil {
			user, _ = colortheme.LoadDir(dir)
		}
		w.themeUpdate(func() {
			w.themes.creatingCustom = false
			if err != nil {
				w.themes.importErr = themeStrCreateFailed(err.Error())
				w.toast(w.themes.importErr)
				return
			}
			if gen == w.themes.loadGen {
				w.applyLoadedUserThemes(user)
			} else {
				w.loadUserThemes()
			}
			w.themes.importErr = ""
			w.themes.customOpen = false
			w.themes.customName = ""
			w.themes.customSelectAll = false
			w.themes.customInput.CancelFocus()
			w.watchThemes()
			w.setColorTheme(created.ID)
			w.toast(themeStrCreated(created.Name))
			if created.FilePath != "" {
				w.openExternalFile(created.FilePath, false)
			}
		})
	}()
}

// confirmDeleteUserTheme asks for confirmation before deleting a user theme.
func (w *Workbench) confirmDeleteUserTheme(t colortheme.Theme) {
	if t.FilePath == "" {
		return
	}
	w.ask = &askRequest{
		title:   themeStrDeleteConfirmTitle(t.Name),
		body:    themeStrDeleteConfirmBody(filepath.Base(t.FilePath)),
		confirm: locales.ActionDelete(),
		danger:  true,
		open:    true,
		do:      func() { w.deleteUserTheme(t) },
	}
}

// deleteUserTheme removes a user theme file from <UserData>/themes and falls
// back to the default theme if the deleted theme was active.
func (w *Workbench) deleteUserTheme(t colortheme.Theme) {
	dir := w.themesDir()
	if dir == "" || t.FilePath == "" {
		return
	}
	w.themes.loadGen++
	gen := w.themes.loadGen
	go func() {
		err := colortheme.DeleteUserTheme(dir, t.FilePath)
		var user []colortheme.Theme
		if err == nil {
			user, _ = colortheme.LoadDir(dir)
		}
		w.update(func() {
			if err != nil {
				w.toast(themeStrDeleteFailed(err.Error()))
				return
			}
			if gen == w.themes.loadGen {
				w.applyLoadedUserThemes(user)
			} else {
				w.loadUserThemes()
			}
			if strings.EqualFold(w.activeThemeID(), t.ID) {
				w.setColorTheme(colortheme.DefaultID)
			}
			w.toast(themeStrDeleted(t.Name))
		})
	}()
}

// openThemesFolder reveals <UserData>/themes in the OS file manager, falling
// back to UserData if the themes directory has not been created yet.
func (w *Workbench) openThemesFolder() {
	dir := w.themesDir()
	if dir == "" {
		return
	}
	fallback := w.opts.UserData
	go func() {
		target := dir
		if _, err := document.Stat(dir); err != nil {
			target = fallback
		}
		_ = mygo.Shell.OpenPath(target)
		w.updateLive(w.watchThemes)
	}()
}

// filterThemes filters all themes by gallery filter category.
func filterThemes(all []colortheme.Theme, cat int) []colortheme.Theme {
	if cat == themeFilterAll {
		return all
	}
	out := make([]colortheme.Theme, 0, len(all))
	for _, th := range all {
		switch cat {
		case themeFilterDual:
			if th.Kind == colortheme.KindDual {
				out = append(out, th)
			}
		case themeFilterDark:
			if th.Kind == colortheme.KindDark {
				out = append(out, th)
			}
		case themeFilterLight:
			if th.Kind == colortheme.KindLight {
				out = append(out, th)
			}
		case themeFilterCustom:
			if th.FilePath != "" {
				out = append(out, th)
			}
		}
	}
	return out
}

// themePickerOmniItems builds omnibar picker rows for all registered themes
// matching query, suitable for wiring into omnibar pickTheme.
func (w *Workbench) themePickerOmniItems(query string) []omniItem {
	type scored struct {
		it    omniItem
		score int
	}
	activeID := w.activeThemeID()
	all := w.themeRegistry().List()
	found := make([]scored, 0, len(all))
	for i, th := range all {
		detail := themeKindBadge(th.Kind)
		if src := themeSourceBadge(th); src != "" {
			detail += " · " + src
		}
		pos, score, ok := fuzzy(query, th.Name)
		var dpos []int
		if !ok {
			if dp, ds, dok := fuzzy(query, detail); dok {
				dpos, score, ok = dp, ds-10, true
			}
		}
		if !ok {
			continue
		}
		if query == "" {
			score = -i
		}
		id := th.ID
		found = append(found, scored{
			it: omniItem{
				title:  th.Name,
				hl:     pos,
				detail: detail,
				dhl:    dpos,
				icon:   themeKindIcon(th.Kind),
				on:     strings.EqualFold(activeID, id),
				run:    func(bool) { w.setColorTheme(id) },
			},
			score: score,
		})
	}
	slices.SortStableFunc(found, func(a, b scored) int { return b.score - a.score })
	items := make([]omniItem, 0, len(found))
	for _, f := range found {
		items = append(items, f.it)
	}
	return items
}

func themeKindIcon(kind colortheme.Kind) *ui.SVG {
	switch kind {
	case colortheme.KindLight:
		return icons.Sun
	case colortheme.KindDark:
		return icons.Moon
	}
	return icons.Computer
}
