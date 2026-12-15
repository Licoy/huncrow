package app

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
		{outside, workspace.ErrOutsideWorkspace},
	} {
		if src, err := load(tc.source); src != nil || !errors.Is(err, tc.want) {
			t.Errorf("load %q: got %T, err = %v; want nil source and %v", tc.source, src, err, tc.want)
		}
	}
	t.Run("remote policy restrictions", func(t *testing.T) {
		w.set.MarkdownRemoteImages = settings.MarkdownRemoteImagesOff
		w.onMarkdownImagePolicyChanged()
		offLoad := w.markdownOptions(&theme.Light, tab).LoadImage
		if src, err := offLoad("https://example.test/image.svg"); src != nil || !errors.Is(err, mdpkg.ErrPreviewImageLocal) {
			t.Fatalf("off policy https: got %T, err = %v; want %v", src, err, mdpkg.ErrPreviewImageLocal)
		}

		w.set.MarkdownRemoteImages = settings.MarkdownRemoteImagesHTTPS
		w.onMarkdownImagePolicyChanged()
		httpsLoad := w.markdownOptions(&theme.Light, tab).LoadImage
		if src, err := httpsLoad("http://example.test/image.svg"); src != nil || !errors.Is(err, mdpkg.ErrPreviewImageHTTPSOnly) {
			t.Fatalf("https policy http: got %T, err = %v; want %v", src, err, mdpkg.ErrPreviewImageHTTPSOnly)
		}
	})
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
	for _, key := range []string{"markdown.openMode", "markdown.openOutlineByDefault", "markdown.previewWidthMode", "markdown.previewWidth", "markdown.remoteImages"} {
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
	if ptr := boolSetting(&s, "markdown.openOutlineByDefault"); ptr != &s.MarkdownOpenOutline {
		t.Fatal("boolSetting missing markdown.openOutlineByDefault")
	}
	if ptr := stringSetting(&s, "markdown.previewWidthMode"); ptr != &s.MarkdownPreviewWidthMode {
		t.Fatal("stringSetting missing markdown.previewWidthMode")
	}
	if ptr := stringSetting(&s, "markdown.remoteImages"); ptr != &s.MarkdownRemoteImages {
		t.Fatal("stringSetting missing markdown.remoteImages")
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

func makeAppTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{R: 242, G: 169, B: 59, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestComputeMarkdownImageLayout(t *testing.T) {
	// Explicit width + height preserves aspect ratio without locking fixed height.
	l := computeMarkdownImageLayout(mdpkg.HTMLNode{
		Kind:   mdpkg.HTMLImage,
		Width:  mdpkg.HTMLLength{Value: 651, Unit: mdpkg.HTMLUnitPx},
		Height: mdpkg.HTMLLength{Value: 324, Unit: mdpkg.HTMLUnitPx},
	}, 1302, 648, 0)
	if l.width != 651 || l.height != 0 || math.Abs(float64(l.aspect)-651.0/324.0) > 0.001 {
		t.Fatalf("width+height layout = %+v", l)
	}

	// Height-only derives width from natural ratio.
	l = computeMarkdownImageLayout(mdpkg.HTMLNode{
		Kind:   mdpkg.HTMLImage,
		Height: mdpkg.HTMLLength{Value: 200, Unit: mdpkg.HTMLUnitPx},
	}, 800, 400, 0)
	if l.width != 400 || math.Abs(float64(l.aspect)-2.0) > 0.001 {
		t.Fatalf("height-only layout = %+v", l)
	}

	// Percentage width with table max-width cap.
	l = computeMarkdownImageLayout(mdpkg.HTMLNode{
		Kind:  mdpkg.HTMLImage,
		Width: mdpkg.HTMLLength{Value: 50, Unit: mdpkg.HTMLUnitPercent},
	}, 600, 300, theme.MarkdownTableImageMaxW)
	if l.widthPct != 50 || l.maxWidth != theme.MarkdownTableImageMaxW || math.Abs(float64(l.aspect)-2.0) > 0.001 {
		t.Fatalf("percent layout = %+v", l)
	}
}

func TestMarkdownHTMLRemoteImagesDetailsLightboxAndRetry(t *testing.T) {
	pngBytes := makeAppTestPNG(t, 320, 160)
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 20"><rect width="80" height="20" fill="#F2A93B"/></svg>`)
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(makeAppTestPNG(t, 40, 20))

	var flakyOK atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/assets/no-ext-png", http.StatusFound)
		case "/assets/no-ext-png":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(pngBytes)
		case "/assets/badge":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write(svgBytes)
		case "/assets/flaky":
			if !flakyOK.Load() {
				http.Error(w, "temporary", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := strings.Join([]string{
		"<!-- hidden comment -->",
		"",
		`<img width="651" height="324" alt="Screen Shot" src="` + srv.URL + `/redirect" />`,
		"",
		`<p align="center"><a href="https://example.com" title="Repo"><img src="` + srv.URL + `/assets/badge" alt="CI Badge"></a></p>`,
		"",
		`<img alt="Flaky Pic" src="` + srv.URL + `/assets/flaky" />`,
		"",
		`<figure><img alt="Inline Pic" src="` + dataURI + `" /><figcaption>Data Fig</figcaption></figure>`,
		"",
		`<details>`,
		`<summary>Expandable Section</summary>`,
		"",
		`- [ ] Task inside details`,
		"",
		`</details>`,
		"",
		`| Name | Preview |`,
		`| --- | --- |`,
		`| Demo | <img width="120" alt="Table Shot" src="` + srv.URL + `/assets/no-ext-png" /> |`,
	}, "\n")

	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	// No workspace opened: remote and data: images must still load.
	tab := makeEditorTab(1, "/tmp/README.md", src)
	tab.mdMode = mdModePreview
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.groupActive[0] = tab.id

	tt := ui.NewTester(w.View, 1280, 1400)
	tt.Frame()

	// Wait until remote images settle in the shared image store.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		w.mdImages.mu.Lock()
		readyCount := 0
		failedCount := 0
		for _, e := range w.mdImages.entries {
			switch e.state {
			case mdImageReady:
				readyCount++
			case mdImageFailed:
				failedCount++
			}
		}
		w.mdImages.mu.Unlock()
		if readyCount >= 4 && failedCount >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()

	// Raw HTML <img ...> source must not be shown verbatim; images are rendered as RoleImage.
	if _, ok := tt.AccessByRole(ui.RoleImage, "Screen Shot"); !ok {
		t.Fatal("expected Screen Shot image element to be rendered")
	}
	if _, ok := tt.AccessByRole(ui.RoleImage, "Inline Pic"); !ok {
		t.Fatal("expected data: URI Inline Pic image element to be rendered")
	}

	// Clicking a non-linked ready image opens the lightbox modal.
	shot, ok := tt.AccessByRole(ui.RoleImage, "Screen Shot")
	if !ok {
		t.Fatal("missing Screen Shot for lightbox click")
	}
	tt.ClickAt(shot.Bounds.X+shot.Bounds.W/2, shot.Bounds.Y+shot.Bounds.H/2)
	tt.Frame()
	if w.mdLightbox == nil || !w.mdLightbox.open || !w.hasModalDialog() {
		t.Fatalf("expected lightbox modal open after clicking image, got %+v", w.mdLightbox)
	}
	closeBtn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionClose())
	if !ok {
		t.Fatal("expected close button in lightbox")
	}
	tt.ClickAt(closeBtn.Bounds.X+closeBtn.Bounds.W/2, closeBtn.Bounds.Y+closeBtn.Bounds.H/2)
	tt.Frame()
	if w.mdLightbox != nil {
		t.Fatalf("expected lightbox closed after clicking close button, got %+v", w.mdLightbox)
	}

	// Failed remote image recovers when server succeeds and user clicks Retry.
	flakyOK.Store(true)
	retryBtn, ok := tt.AccessByRole(ui.RoleButton, locales.MarkdownImageRetry())
	if !ok {
		t.Fatal("expected retry button on failed image card")
	}
	tt.ClickAt(retryBtn.Bounds.X+retryBtn.Bounds.W/2, retryBtn.Bounds.Y+retryBtn.Bounds.H/2)
	tt.Frame()

	flakyKey := mdImageKey{source: srv.URL + "/assets/flaky", isLocal: false}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		w.mdImages.mu.Lock()
		e := w.mdImages.entries[flakyKey]
		done := e != nil && e.state == mdImageReady
		w.mdImages.mu.Unlock()
		if done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	w.mdImages.mu.Lock()
	if e := w.mdImages.entries[flakyKey]; e == nil || e.state != mdImageReady {
		w.mdImages.mu.Unlock()
		t.Fatalf("flaky image did not recover after retry: %+v", e)
	}
	w.mdImages.mu.Unlock()

	// Expand <details> and toggle task checkbox inside it -> updates exact source line.
	detBtn, ok := tt.AccessByRole(ui.RoleDisclosure, "Expandable Section")
	if !ok {
		t.Fatal("expected <details> Expandable Section trigger")
	}
	tt.ClickAt(detBtn.Bounds.X+detBtn.Bounds.W/2, detBtn.Bounds.Y+detBtn.Bounds.H/2)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	cb, ok := tt.AccessByRole(ui.RoleCheckBox, "Task inside details")
	if !ok {
		t.Fatal("expected task checkbox inside expanded <details>")
	}
	tt.ClickAt(cb.Bounds.X+cb.Bounds.W/2, cb.Bounds.Y+cb.Bounds.H/2)
	tt.Frame()
	if !strings.Contains(tab.st.Buffer.String(), "- [x] Task inside details") {
		t.Fatalf("toggling task inside <details> did not update source line:\n%s", tab.st.Buffer.String())
	}

	// Switching policy to off blocks remote images cleanly.
	w.set.MarkdownRemoteImages = settings.MarkdownRemoteImagesOff
	w.onMarkdownImagePolicyChanged()
	tt.Frame()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		w.mdImages.mu.Lock()
		e := w.mdImages.entries[flakyKey]
		blocked := e != nil && e.state == mdImageBlocked
		w.mdImages.mu.Unlock()
		if blocked {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	w.mdImages.mu.Lock()
	if e := w.mdImages.entries[flakyKey]; e == nil || e.state != mdImageBlocked {
		w.mdImages.mu.Unlock()
		t.Fatalf("expected remote image blocked under off policy, got %+v", e)
	}
	w.mdImages.mu.Unlock()
}
