package app

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/lsp"
	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestMarkdownPreviewLocalSVG(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w := New(Options{})
	w.ws, w.wsCtx = ws, t.Context()
	tab := makeEditorTab(1, filepath.Join(ws.Root(), "README.md"), "![badge](badge.SVG)")
	load := w.markdownOptions(&theme.Dark, tab).LoadImage

	const badge = `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 18 10">
  <style>.badge { fill: url(#shade); }</style>
  <defs>
    <linearGradient id="shade"><stop stop-color="#345"/><stop offset="1" stop-color="#abc"/></linearGradient>
    <path id="tile" d="M0 0H18V10H0Z"/>
  </defs>
  <use class="badge" xlink:href="#tile"/>
</svg>`
	const legacy = "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><svg viewBox=\"0 0 1 1\"><title>Caf\xe9</title><rect width=\"1\" height=\"1\"/></svg>"
	for name, svg := range map[string]string{"badge.SVG": badge, "legacy.svg": legacy} {
		writeMarkdownSVG(t, filepath.Join(ws.Root(), name), svg)
		src, err := load(name)
		if bitmap, ok := src.(*ui.Bitmap); err != nil || !ok || bitmap == nil {
			t.Fatalf("load %q: got %T, err = %v; want a bitmap", name, src, err)
		}
	}
}

func TestMarkdownPreviewSVGRejections(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w := New(Options{})
	w.ws, w.wsCtx = ws, t.Context()
	tab := makeEditorTab(1, filepath.Join(ws.Root(), "README.md"), "")
	load := w.markdownOptions(&theme.Light, tab).LoadImage

	outside := filepath.Join(t.TempDir(), "outside.svg")
	writeMarkdownSVG(t, outside, `<svg viewBox="0 0 1 1"><rect width="1" height="1"/></svg>`)
	writeMarkdownSVG(t, filepath.Join(ws.Root(), "wide.svg"), `<svg width="4097" height="1"/>`)
	writeMarkdownSVG(t, filepath.Join(ws.Root(), "area.svg"), `<svg width="2049" height="2048"/>`)
	large := filepath.Join(ws.Root(), "large.svg")
	writeMarkdownSVG(t, large, `<svg viewBox="0 0 1 1"/>`)
	if err := os.Truncate(large, (8<<20)+1); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(ws.Root(), "dir.svg"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		source string
		want   error
	}{
		{"wide.svg", mdpkg.ErrPreviewImageLimit},
		{"area.svg", mdpkg.ErrPreviewImageLimit},
		{"large.svg", mdpkg.ErrPreviewImageLimit},
		{"dir.svg", fsutil.ErrNotRegular},
		{"https://example.test/image.svg", mdpkg.ErrPreviewImageLocal},
		{outside, workspace.ErrOutsideWorkspace},
	} {
		if src, err := load(tc.source); src != nil || !errors.Is(err, tc.want) {
			t.Errorf("load %q: got %T, err = %v; want nil source and %v", tc.source, src, err, tc.want)
		}
	}
	t.Run("outside symlink", func(t *testing.T) {
		if err := os.Symlink(outside, filepath.Join(ws.Root(), "link.svg")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if src, err := load("link.svg"); src != nil || !errors.Is(err, workspace.ErrOutsideWorkspace) {
			t.Fatalf("load symlink: got %T, err = %v; want nil source and %v", src, err, workspace.ErrOutsideWorkspace)
		}
	})
}

func writeMarkdownSVG(t *testing.T, path, svg string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(svg), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMarkdownDefaultOpenMode(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	docA := filepath.Join(ws.Root(), "a.md")
	docB := filepath.Join(ws.Root(), "b.markdown")
	code := filepath.Join(ws.Root(), "main.go")
	for path, content := range map[string]string{
		docA: "# Doc A\nHello world\n",
		docB: "# Doc B\nSecond line\n",
		code: "package main\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.ws, w.wsCtx = ws, t.Context()

	// Default setting ("edit") keeps newly opened Markdown files in edit mode.
	tab := w.openFile(docA, true)
	if tab == nil || tab.mdMode != mdModeEdit {
		t.Fatalf("default openMode mdMode = %v; want mdModeEdit", tab.mdMode)
	}
	w.dropTabs([]int{tab.id})

	// "preview" opens Markdown files in fullscreen preview, leaving non-Markdown in edit.
	w.set.MarkdownOpenMode = settings.MarkdownOpenModePreview
	mdTab := w.openFile(docA, true)
	if mdTab == nil || mdTab.mdMode != mdModePreview {
		t.Fatalf("preview openMode mdMode = %v; want mdModePreview", mdTab.mdMode)
	}
	// Replacing the preview tab with another Markdown file preserves the openMode setting.
	mdTab = w.openFile(docB, true)
	if mdTab == nil || mdTab.path != docB || mdTab.mdMode != mdModePreview {
		t.Fatalf("replaced preview tab = %+v; want %q in mdModePreview", mdTab, docB)
	}
	// Pinning an already-open tab after manually switching to edit must not overwrite mdMode.
	mdTab.mdMode = mdModeEdit
	pinned := w.openFile(docB, false)
	if pinned != mdTab || pinned.preview || pinned.mdMode != mdModeEdit {
		t.Fatalf("reopening existing tab overwrote mdMode: same=%v preview=%v mode=%v", pinned == mdTab, pinned.preview, pinned.mdMode)
	}
	goTab := w.openFile(code, false)
	if goTab == nil || goTab.mdMode != mdModeEdit {
		t.Fatalf("non-Markdown file mdMode = %v; want mdModeEdit", goTab.mdMode)
	}

	// "split" opens new Markdown tabs in split preview.
	w.dropTabs([]int{mdTab.id})
	w.set.MarkdownOpenMode = settings.MarkdownOpenModeSplit
	splitTab := w.openFile(docA, false)
	if splitTab == nil || splitTab.mdMode != mdModeSplit {
		t.Fatalf("split openMode mdMode = %v; want mdModeSplit", splitTab.mdMode)
	}

	// Source-location jumps and newly created files switch out of fullscreen preview
	// while preserving split preview.
	w.dropTabs([]int{splitTab.id})
	w.set.MarkdownOpenMode = settings.MarkdownOpenModePreview

	w.openMatch(docA, search.Match{Line: 1, Col: 0, Len: 5}, false)
	if active := w.activeTab(); active == nil || active.path != docA || active.mdMode != mdModeEdit {
		t.Fatalf("openMatch mdMode = %v; want mdModeEdit", active.mdMode)
	}

	w.dropTabs([]int{w.activeTab().id})
	w.jumpToLocation(lsp.Location{Path: docA, Range: lsp.Range{Start: 0, End: 5}})
	if active := w.activeTab(); active == nil || active.path != docA || active.mdMode != mdModeEdit {
		t.Fatalf("jumpToLocation mdMode = %v; want mdModeEdit", active.mdMode)
	}

	w.dropTabs([]int{w.activeTab().id})
	w.aiOpenLocation(docA, 0)
	if active := w.activeTab(); active == nil || active.path != docA || active.mdMode != mdModePreview {
		t.Fatalf("aiOpenLocation without line: mdMode = %v; want mdModePreview", active.mdMode)
	}
	w.aiOpenLocation(docA, 2)
	if active := w.activeTab(); active == nil || active.path != docA || active.mdMode != mdModeEdit {
		t.Fatalf("aiOpenLocation with line: mdMode = %v; want mdModeEdit", active.mdMode)
	}

	w.dropTabs([]int{w.activeTab().id})
	cliTab := w.openFile(docA, false)
	positionCLI(cliTab, cli.Target{Path: docA})
	if cliTab.mdMode != mdModePreview {
		t.Fatalf("positionCLI without line changed mdMode to %v", cliTab.mdMode)
	}
	positionCLI(cliTab, cli.Target{Path: docA, Line: 2})
	if cliTab.mdMode != mdModeEdit {
		t.Fatalf("positionCLI with line: mdMode = %v; want mdModeEdit", cliTab.mdMode)
	}

	// ensureMarkdownSourceVisible exits preview for newly created files, keeps split.
	cliTab.mdMode = mdModePreview
	ensureMarkdownSourceVisible(cliTab)
	if cliTab.mdMode != mdModeEdit {
		t.Fatalf("ensureMarkdownSourceVisible from preview = %v; want mdModeEdit", cliTab.mdMode)
	}
	cliTab.mdMode = mdModeSplit
	ensureMarkdownSourceVisible(cliTab)
	if cliTab.mdMode != mdModeSplit {
		t.Fatalf("ensureMarkdownSourceVisible from split = %v; want mdModeSplit", cliTab.mdMode)
	}
}

func TestMarkdownPreviewWidthResolutionAndSettings(t *testing.T) {
	// Auto mode: responsive clamp in [820, 1200] based on available content width.
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthAuto, 960, 0); got != theme.MarkdownMaxWidth {
		t.Fatalf("auto width with unknown pane = %v; want %v", got, theme.MarkdownMaxWidth)
	}
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthAuto, 960, 1000); got != theme.MarkdownMaxWidth {
		t.Fatalf("auto width on 1000 DIP pane = %v; want %v", got, theme.MarkdownMaxWidth)
	}
	widePane := float32(1400)
	wantWide := (widePane - 2*theme.MarkdownPadX - theme.ScrollbarGutter) * theme.MarkdownAutoWidthRatio
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthAuto, 960, widePane); math.Abs(float64(got-wantWide)) > 0.01 {
		t.Fatalf("auto width on 1400 DIP pane = %v; want %v", got, wantWide)
	}
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthAuto, 960, 2400); got != theme.MarkdownAutoMaxWidth {
		t.Fatalf("auto width on 2400 DIP pane = %v; want %v", got, theme.MarkdownAutoMaxWidth)
	}

	// Full mode disables max-width constraint.
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthFull, 960, 1400); got != 0 {
		t.Fatalf("full width = %v; want 0", got)
	}

	// Custom mode clamps to [MinMarkdownPreviewWidth, MaxMarkdownPreviewWidth] with default fallback.
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthCustom, 0, 1400); got != settings.DefaultMarkdownPreviewWidth {
		t.Fatalf("custom width 0 = %v; want default %d", got, settings.DefaultMarkdownPreviewWidth)
	}
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthCustom, 300, 1400); got != settings.MinMarkdownPreviewWidth {
		t.Fatalf("custom width below min = %v; want %d", got, settings.MinMarkdownPreviewWidth)
	}
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthCustom, 1180, 1400); got != 1180 {
		t.Fatalf("custom width 1180 = %v; want 1180", got)
	}
	if got := resolveMarkdownPreviewMaxWidth(settings.MarkdownPreviewWidthCustom, 5000, 1400); got != settings.MaxMarkdownPreviewWidth {
		t.Fatalf("custom width above max = %v; want %d", got, settings.MaxMarkdownPreviewWidth)
	}

	// Settings page wiring: category, accessors, ranges, and labels.
	s := settings.Defaults()
	for _, key := range []string{"markdown.openMode", "markdown.previewWidthMode", "markdown.previewWidth"} {
		if got := categoryOf(key); got != catEditor {
			t.Fatalf("categoryOf(%q) = %v; want catEditor", key, got)
		}
		if settingName(key) == key || settingHint(key) == "" {
			t.Fatalf("missing localized name or hint for %q", key)
		}
	}
	if ptr := stringSetting(&s, "markdown.openMode"); ptr != &s.MarkdownOpenMode {
		t.Fatal("stringSetting missing markdown.openMode")
	}
	if ptr := stringSetting(&s, "markdown.previewWidthMode"); ptr != &s.MarkdownPreviewWidthMode {
		t.Fatal("stringSetting missing markdown.previewWidthMode")
	}
	lo, hi, step, ok := numberRange("markdown.previewWidth")
	if !ok || lo != settings.MinMarkdownPreviewWidth || hi != settings.MaxMarkdownPreviewWidth || step != settings.StepMarkdownPreviewWidth {
		t.Fatalf("numberRange(markdown.previewWidth) = (%v, %v, %v, %v)", lo, hi, step, ok)
	}
	setNumberSetting(&s, "markdown.previewWidth", 1240)
	if got := numberSetting(&s, "markdown.previewWidth"); got != 1240 {
		t.Fatalf("numberSetting(markdown.previewWidth) = %v; want 1240", got)
	}

	// Omnibar exposes all 6 Markdown commands (3 mode + 3 width) and updates mdWidthVer.
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	mdTab := makeEditorTab(1, "/tmp/README.md", "# Title\n")
	w.tabs = []*docTab{mdTab}
	w.active = mdTab.id

	cmds := w.omniCommands()
	mdCmds := 0
	var setFull func()
	for _, cmd := range cmds {
		if strings.Contains(cmd.name, "Markdown") {
			mdCmds++
		}
		if cmd.name == locales.CommandMarkdownWidthFull() {
			setFull = cmd.run
		}
	}
	if mdCmds < 6 || setFull == nil {
		t.Fatalf("expected at least 6 Markdown omnibar commands including full width, got %d", mdCmds)
	}
	verBefore := w.mdWidthVer
	setFull()
	if w.set.MarkdownPreviewWidthMode != settings.MarkdownPreviewWidthFull || w.mdWidthVer == verBefore {
		t.Fatalf("full width command did not apply: mode=%q ver=%d (before %d)", w.set.MarkdownPreviewWidthMode, w.mdWidthVer, verBefore)
	}
}

func TestMarkdownSessionRestore(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	docA := filepath.Join(ws.Root(), "README.md")
	docB := filepath.Join(ws.Root(), "GUIDE.md")
	code := filepath.Join(ws.Root(), "main.go")
	for _, p := range []string{docA, docB, code} {
		if err := os.WriteFile(p, []byte("# content\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.ws, w.wsCtx = ws, t.Context()

	t1 := makeEditorTab(1, docA, "# A\n")
	t1.scope, t1.mdMode = ws, mdModePreview
	t2 := makeEditorTab(2, docB, "# B\n")
	t2.scope, t2.mdMode = ws, mdModeSplit
	t3 := makeEditorTab(3, code, "package main\n")
	t3.scope = ws
	w.tabs = []*docTab{t1, t2, t3}
	w.active = t1.id
	w.groupActive[0] = t1.id

	snap := w.sessionState()
	if len(snap.Tabs) != 3 {
		t.Fatalf("sessionState tabs = %d; want 3", len(snap.Tabs))
	}
	if snap.Tabs[0].MarkdownMode != settings.MarkdownOpenModePreview ||
		snap.Tabs[1].MarkdownMode != settings.MarkdownOpenModeSplit ||
		snap.Tabs[2].MarkdownMode != "" {
		t.Fatalf("saved MarkdownModes = [%q, %q, %q]", snap.Tabs[0].MarkdownMode, snap.Tabs[1].MarkdownMode, snap.Tabs[2].MarkdownMode)
	}

	// Corrupt non-Markdown MarkdownMode in saved session must be ignored on restore.
	snap.Tabs[2].MarkdownMode = settings.MarkdownOpenModePreview
	w2 := New(Options{SkipOnboarding: true})
	t.Cleanup(w2.shutdown)
	w2.ws, w2.wsCtx = ws, t.Context()
	w2.restoreSession(snap)
	if len(w2.tabs) != 3 {
		t.Fatalf("restored tabs = %d; want 3", len(w2.tabs))
	}
	if w2.tabs[0].mdMode != mdModePreview || w2.tabs[1].mdMode != mdModeSplit || w2.tabs[2].mdMode != mdModeEdit {
		t.Fatalf("restored mdModes = [%v, %v, %v]; want [preview, split, edit]", w2.tabs[0].mdMode, w2.tabs[1].mdMode, w2.tabs[2].mdMode)
	}
}

func TestMarkdownWidthPopoverInteraction(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	tab := makeEditorTab(1, "/tmp/README.md", "# Heading\n\nSome content for preview width testing.\n")
	tab.mdMode = mdModePreview
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.groupActive[0] = tab.id

	tt := ui.NewTester(w.View, 1440, 900)
	tt.Frame()

	btn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionMarkdownPreviewWidth())
	if !ok {
		t.Fatalf("missing preview width button in fullscreen preview mode")
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	tt.Frame()
	if !w.mdWidthPop[0].open {
		t.Fatal("expected width popover to open after clicking toolbar button")
	}

	// Switch to Full Width via segmented pill.
	if err := tt.Click(locales.SettingMarkdownWidthFull()); err != nil {
		t.Fatalf("click full width pill: %v", err)
	}
	tt.Frame()
	if w.set.MarkdownPreviewWidthMode != settings.MarkdownPreviewWidthFull {
		t.Fatalf("MarkdownPreviewWidthMode = %q; want %q", w.set.MarkdownPreviewWidthMode, settings.MarkdownPreviewWidthFull)
	}

	// Switch to Custom and verify number input + reset controls appear.
	if err := tt.Click(locales.SettingMarkdownWidthCustom()); err != nil {
		t.Fatalf("click custom width pill: %v", err)
	}
	tt.Frame()
	if w.set.MarkdownPreviewWidthMode != settings.MarkdownPreviewWidthCustom {
		t.Fatalf("MarkdownPreviewWidthMode = %q; want %q", w.set.MarkdownPreviewWidthMode, settings.MarkdownPreviewWidthCustom)
	}
	if _, ok := tt.AccessByRole(ui.RoleSlider, locales.SettingMarkdownPreviewWidth()); !ok {
		t.Fatal("expected width slider when Custom mode is selected")
	}

	// Adjust width via custom setter and reset via reset button.
	w.setMarkdownPreviewWidth(1200, true)
	tt.Frame()
	resetBtn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionMarkdownPreviewWidthReset())
	if !ok {
		t.Fatal("expected reset width button in Custom mode")
	}
	tt.ClickAt(resetBtn.Bounds.X+resetBtn.Bounds.W/2, resetBtn.Bounds.Y+resetBtn.Bounds.H/2)
	tt.Frame()
	if w.set.MarkdownPreviewWidth != settings.DefaultMarkdownPreviewWidth {
		t.Fatalf("MarkdownPreviewWidth after reset = %d; want %d", w.set.MarkdownPreviewWidth, settings.DefaultMarkdownPreviewWidth)
	}

	// Switching out of fullscreen preview closes the popover cleanly.
	w.setMarkdownMode(tab, mdModeEdit)
	tt.Frame()
	if w.mdWidthPop[0].open {
		t.Fatal("expected width popover to close when leaving fullscreen preview")
	}
}

func TestMarkdownSettingsPageControls(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.openSettingsPage()
	w.page.cat = catEditor

	tt := ui.NewTester(w.View, 1100, 900)
	tt.Frame()

	// Filter to markdown settings so all three controls are visible in viewport.
	w.page.filter = "markdown."
	tt.Frame()

	// Click "Fullscreen Preview" pill for markdown.openMode.
	if err := tt.Click(locales.ActionMarkdownPreview()); err != nil {
		t.Fatalf("click markdown.openMode preview pill: %v", err)
	}
	tt.Frame()
	if w.set.MarkdownOpenMode != settings.MarkdownOpenModePreview {
		t.Fatalf("MarkdownOpenMode = %q; want %q", w.set.MarkdownOpenMode, settings.MarkdownOpenModePreview)
	}

	// Custom width number input should be disabled while width mode is Auto.
	if err := tt.Click(locales.SettingMarkdownWidthCustom()); err != nil {
		t.Fatalf("click markdown.previewWidthMode custom pill: %v", err)
	}
	tt.Frame()
	if w.set.MarkdownPreviewWidthMode != settings.MarkdownPreviewWidthCustom {
		t.Fatalf("MarkdownPreviewWidthMode = %q; want %q", w.set.MarkdownPreviewWidthMode, settings.MarkdownPreviewWidthCustom)
	}
}
