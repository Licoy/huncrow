package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestWorkbenchZoomCommandsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	w := New(Options{UserData: dir})
	w.goos = "darwin"
	w.rebuildKeymap()
	defer w.shutdown()

	if got := w.zoomPercent(); got != settings.DefaultWorkbenchZoom {
		t.Fatalf("initial zoomPercent = %d, want %d", got, settings.DefaultWorkbenchZoom)
	}

	var observedZoom float32
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetZoom(w.zoomFactor())
		observedZoom = c.Zoom()
		ui.Box(c).Fill()
	}, 800, 600)
	tt.Frame()
	if observedZoom != 1 {
		t.Fatalf("initial c.Zoom() = %v, want 1", observedZoom)
	}

	wantUp := []int{110, 125, 150, 175, 200}
	for _, want := range wantUp {
		w.toasts = nil
		w.run(actionViewZoomIn)
		if got := w.zoomPercent(); got != want {
			t.Fatalf("after zoomIn: zoomPercent = %d, want %d", got, want)
		}
		if len(w.toasts) != 1 || w.toasts[0].Title != locales.ToastWorkbenchZoom(want) {
			t.Fatalf("after zoomIn(%d): toasts = %+v, want %q", want, w.toasts, locales.ToastWorkbenchZoom(want))
		}
	}
	w.toasts = nil
	w.run(actionViewZoomIn)
	if w.zoomPercent() != settings.MaxWorkbenchZoom || len(w.toasts) != 0 {
		t.Fatalf("zoomIn at max: zoom=%d toasts=%+v, want %d and no toast", w.zoomPercent(), w.toasts, settings.MaxWorkbenchZoom)
	}

	tt.Frame()
	if observedZoom != 2 {
		t.Fatalf("zoomed 200%% c.Zoom() = %v, want 2", observedZoom)
	}

	w.flushSettingsWrites()
	loaded, warnings, err := settings.Load(SettingsPath(dir))
	if err != nil || len(warnings) != 0 || loaded.WorkbenchZoom != 200 {
		t.Fatalf("persisted zoom = %d, warnings=%v, err=%v; want 200", loaded.WorkbenchZoom, warnings, err)
	}

	w.toasts = nil
	w.run(actionViewZoomReset)
	if w.zoomPercent() != settings.DefaultWorkbenchZoom || len(w.toasts) != 1 {
		t.Fatalf("after zoomReset: zoom=%d toasts=%+v, want 100 and 1 toast", w.zoomPercent(), w.toasts)
	}
	w.toasts = nil
	w.run(actionViewZoomReset)
	if len(w.toasts) != 0 {
		t.Fatalf("repeated zoomReset emitted unexpected toast: %+v", w.toasts)
	}

	for _, want := range []int{90, 80, 75} {
		w.run(actionViewZoomOut)
		if got := w.zoomPercent(); got != want {
			t.Fatalf("after zoomOut: zoomPercent = %d, want %d", got, want)
		}
	}
	w.toasts = nil
	w.run(actionViewZoomOut)
	if w.zoomPercent() != settings.MinWorkbenchZoom || len(w.toasts) != 0 {
		t.Fatalf("zoomOut at min: zoom=%d toasts=%+v, want %d and no toast", w.zoomPercent(), w.toasts, settings.MinWorkbenchZoom)
	}

	w.setWorkbenchZoom(settings.DefaultWorkbenchZoom, false)
	if len(w.toasts) != 0 {
		t.Fatalf("silent reset emitted toast: %+v", w.toasts)
	}
	w.flushSettingsWrites()
	loaded, warnings, err = settings.Load(SettingsPath(dir))
	if err != nil || len(warnings) != 0 || loaded.WorkbenchZoom != settings.DefaultWorkbenchZoom {
		t.Fatalf("reset persisted zoom = %d, warnings=%v, err=%v; want 100", loaded.WorkbenchZoom, warnings, err)
	}
}

func TestWorkbenchZoomMenuStates(t *testing.T) {
	t.Run("windows custom view menu", func(t *testing.T) {
		w := newMenuTestWorkbench("windows")
		defer w.shutdown()

		check := func(wantInDis, wantOutDis, wantResetDis bool) {
			t.Helper()
			entries := w.appViewMenuEntries()
			in, okIn := findMenuEntry(entries, locales.ActionViewZoomIn())
			out, okOut := findMenuEntry(entries, locales.ActionViewZoomOut())
			reset, okReset := findMenuEntry(entries, locales.ActionViewZoomReset())
			if !okIn || !okOut || !okReset {
				t.Fatalf("missing zoom entries: in=%v out=%v reset=%v", okIn, okOut, okReset)
			}
			if in.Shortcut == "" || out.Shortcut == "" || reset.Shortcut == "" {
				t.Fatalf("zoom shortcuts missing: in=%q out=%q reset=%q", in.Shortcut, out.Shortcut, reset.Shortcut)
			}
			if in.Disabled != wantInDis || out.Disabled != wantOutDis || reset.Disabled != wantResetDis {
				t.Fatalf("disabled states = (%v,%v,%v), want (%v,%v,%v)",
					in.Disabled, out.Disabled, reset.Disabled, wantInDis, wantOutDis, wantResetDis)
			}
		}

		check(false, false, true)
		w.setWorkbenchZoom(settings.MaxWorkbenchZoom, false)
		check(true, false, false)
		w.setWorkbenchZoom(settings.MinWorkbenchZoom, false)
		check(false, true, false)
	})

	t.Run("darwin native view menu", func(t *testing.T) {
		w := newMenuTestWorkbench("darwin")
		defer w.shutdown()

		if snap := w.nativeMenuState(); snap.zoom != 100 {
			t.Fatalf("nativeMenuState.zoom = %d, want 100", snap.zoom)
		}
		items := w.nativeViewMenuItems()
		in := findNativeItem(items, locales.ActionViewZoomIn())
		out := findNativeItem(items, locales.ActionViewZoomOut())
		reset := findNativeItem(items, locales.ActionViewZoomReset())
		if in == nil || out == nil || reset == nil {
			t.Fatalf("missing native zoom items: in=%v out=%v reset=%v", in, out, reset)
		}
		if in.Accelerator != "Cmd+=" || out.Accelerator != "Cmd+-" || reset.Accelerator != "Cmd+0" {
			t.Fatalf("native accelerators = (%q, %q, %q), want (Cmd+=, Cmd+-, Cmd+0)",
				in.Accelerator, out.Accelerator, reset.Accelerator)
		}
		if in.Disabled || out.Disabled || !reset.Disabled {
			t.Fatalf("initial native disabled = (%v,%v,%v), want (false,false,true)",
				in.Disabled, out.Disabled, reset.Disabled)
		}

		w.setWorkbenchZoom(125, false)
		if snap := w.nativeMenuState(); snap.zoom != 125 {
			t.Fatalf("nativeMenuState.zoom = %d, want 125", snap.zoom)
		}
		items = w.nativeViewMenuItems()
		if reset := findNativeItem(items, locales.ActionViewZoomReset()); reset == nil || reset.Disabled {
			t.Fatalf("reset should be enabled at 125%%: %+v", reset)
		}
	})
}

func TestWorkbenchZoomTerminalPassThrough(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			w := newTestWorkbench(t, goos)
			mod := modFor(goos)
			sess := &termSession{id: 1}

			if !w.termKey(sess, mod, ui.KeyEqual) || w.zoomPercent() != 110 {
				t.Fatalf("termKey(Mod+=) zoom=%d, want 110", w.zoomPercent())
			}
			if !w.termKey(sess, mod|ui.Shift, ui.KeyEqual) || w.zoomPercent() != 125 {
				t.Fatalf("termKey(Mod+Shift+=) zoom=%d, want 125", w.zoomPercent())
			}
			if !w.termKey(sess, mod, ui.KeyMinus) || w.zoomPercent() != 110 {
				t.Fatalf("termKey(Mod+-) zoom=%d, want 110", w.zoomPercent())
			}
			if !w.termKey(sess, mod, ui.Key0) || w.zoomPercent() != 100 {
				t.Fatalf("termKey(Mod+0) zoom=%d, want 100", w.zoomPercent())
			}
		})
	}
}

func TestWorkbenchFontFamilyAndUIFontPicker(t *testing.T) {
	if got := theme.UIFontFamily(""); got != "" {
		t.Fatalf("UIFontFamily(\"\") = %q, want empty", got)
	}
	if got := theme.UIFontFamily("   "); got != "" {
		t.Fatalf("UIFontFamily(spaces) = %q, want empty", got)
	}
	if got := theme.UIFontFamily("  Inter  "); got != "Inter, system-ui" {
		t.Fatalf("UIFontFamily(Inter) = %q, want %q", got, "Inter, system-ui")
	}

	dir := t.TempDir()
	w := New(Options{UserData: dir})
	defer w.shutdown()

	var appliedFont string
	tt := ui.NewTester(func(c *ui.Context) {
		w.applyTheme(c)
		appliedFont = c.Theme().Font
		ui.Box(c).Fill()
	}, 400, 300)
	tt.Frame()
	if appliedFont != "" {
		t.Fatalf("default Theme.Font = %q, want empty", appliedFont)
	}

	w.setWorkbenchFontFamily("Inter")
	tt.Frame()
	if appliedFont != "Inter, system-ui" {
		t.Fatalf("custom Theme.Font = %q, want %q", appliedFont, "Inter, system-ui")
	}
	w.flushSettingsWrites()
	loaded, warnings, err := settings.Load(SettingsPath(dir))
	if err != nil || len(warnings) != 0 || loaded.WorkbenchFontFamily != "Inter" {
		t.Fatalf("persisted fontFamily = %q, warnings=%v, err=%v; want Inter", loaded.WorkbenchFontFamily, warnings, err)
	}

	w.setWorkbenchFontFamily("")
	tt.Frame()
	if appliedFont != "" {
		t.Fatalf("reset Theme.Font = %q, want empty", appliedFont)
	}

	// Picker entries while loading.
	var search string
	loading := buildUIFontMenuEntries(&search, "", nil, false, func(string) {})
	if !slices.ContainsFunc(loading, func(e menuEntry) bool { return e.Disabled && e.Label == locales.SettingFontLoading() }) {
		t.Fatalf("loading menu entries missing loading indicator: %+v", loading)
	}

	// Picker entries once loaded: proportional system fonts appear before monospaced fonts.
	var picked string
	entries := buildUIFontMenuEntries(&search, "CustomMissingFont", []ui.FontFamily{
		{Name: "JetBrains Mono", Monospaced: true},
		{Name: "Inter", Monospaced: false},
		{Name: "PingFang SC", Monospaced: false},
	}, true, func(name string) { picked = name })

	stdIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Header && e.Label == locales.SettingFontStandard() })
	monoIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Header && e.Label == locales.SettingFontMonospaced() })
	if stdIdx < 0 || monoIdx < 0 || stdIdx >= monoIdx {
		t.Fatalf("expected standard fonts header (%d) before monospaced header (%d)", stdIdx, monoIdx)
	}
	missingIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == "CustomMissingFont" && e.Checked })
	if missingIdx < 0 {
		t.Fatalf("missing custom font entry not preserved as checked: %+v", entries)
	}
	interIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == "Inter" })
	if interIdx < 0 || entries[interIdx].Do == nil {
		t.Fatalf("Inter entry missing or has nil Do: %+v", entries)
	}
	entries[interIdx].Do()
	if picked != "Inter" {
		t.Fatalf("picked = %q, want Inter", picked)
	}
}

func TestLeftPanelMaxWidthClampsAtHighZoom(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	w.leftWidth = 500
	if got := w.leftSplitSizeFor(640); got > 640-w.railMetrics().Width-theme.AIPanelEditorMin {
		t.Fatalf("leftSplitSizeFor(640) = %v, exceeds available budget", got)
	}
	if got := w.leftSplitSizeFor(400); got != theme.LeftPanelMin {
		t.Fatalf("leftSplitSizeFor(400) = %v, want min %v", got, theme.LeftPanelMin)
	}
	if got := w.leftSplitSizeFor(1600); got != 500 {
		t.Fatalf("leftSplitSizeFor(1600) = %v, want 500", got)
	}
}
