package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestRailSizeMappingAndMetrics(t *testing.T) {
	tests := []struct {
		setting string
		want    theme.RailSize
		metrics theme.RailMetrics
	}{
		{
			setting: settings.RailIconSizeSmall,
			want:    theme.RailSmall,
			metrics: theme.RailMetrics{
				Width: theme.RailWidthSmall, Button: theme.RailButtonSmall, Icon: theme.RailIconSmall,
				Gap: theme.RailGapSmall, PadY: theme.RailPadYSmall, Radius: theme.RadiusS,
				BadgeTop: 0, BadgeRight: 0,
			},
		},
		{
			setting: settings.RailIconSizeMedium,
			want:    theme.RailMedium,
			metrics: theme.RailMetrics{
				Width: theme.RailWidth, Button: theme.RailButton, Icon: theme.RailIconSize,
				Gap: theme.RailGap, PadY: theme.RailPadY, Radius: theme.RadiusM,
				BadgeTop: theme.Space1, BadgeRight: theme.Space1,
			},
		},
		{
			setting: settings.RailIconSizeLarge,
			want:    theme.RailLarge,
			metrics: theme.RailMetrics{
				Width: theme.RailWidthLarge, Button: theme.RailButtonLarge, Icon: theme.RailIconLarge,
				Gap: theme.RailGapLarge, PadY: theme.RailPadYLarge, Radius: theme.RadiusM,
				BadgeTop: theme.Space1, BadgeRight: theme.Space1,
			},
		},
		{
			setting: "",
			want:    theme.RailSmall,
			metrics: theme.RailMetricsFor(theme.RailSmall),
		},
		{
			setting: "unknown",
			want:    theme.RailSmall,
			metrics: theme.RailMetricsFor(theme.RailSmall),
		},
	}

	for _, tc := range tests {
		if got := railSizeOf(tc.setting); got != tc.want {
			t.Errorf("railSizeOf(%q) = %v, want %v", tc.setting, got, tc.want)
		}
		if got := theme.RailMetricsFor(tc.want); got != tc.metrics {
			t.Errorf("RailMetricsFor(%v) = %+v, want %+v", tc.want, got, tc.metrics)
		}
		// Every preset keeps uniform side chrome margin (4.5 DIP) and inner button padding (7 DIP).
		if sideMargin := (tc.metrics.Width - theme.Hairline - tc.metrics.Button) / 2; sideMargin != 4.5 {
			t.Errorf("preset %q side margin = %.1f, want 4.5", tc.setting, sideMargin)
		}
		if innerPad := (tc.metrics.Button - tc.metrics.Icon) / 2; innerPad != 7 {
			t.Errorf("preset %q inner pad = %.1f, want 7", tc.setting, innerPad)
		}
	}

	if got, want := theme.RailMetricsFor(theme.RailSize(99)), theme.RailMetricsFor(theme.RailSmall); got != want {
		t.Fatalf("RailMetricsFor(unknown) = %+v, want default %+v", got, want)
	}
}

func TestRailIconSizeSettingWiring(t *testing.T) {
	const key = "workbench.railIconSize"
	if got := categoryOf(key); got != catAppearance {
		t.Fatalf("categoryOf(%q) = %v, want %v", key, got, catAppearance)
	}
	if settingName(key) != locales.SettingWorkbenchRailIconSize() {
		t.Fatalf("settingName(%q) = %q, want %q", key, settingName(key), locales.SettingWorkbenchRailIconSize())
	}
	if settingHint(key) != locales.SettingWorkbenchRailIconSizeHint() {
		t.Fatalf("settingHint(%q) = %q, want %q", key, settingHint(key), locales.SettingWorkbenchRailIconSizeHint())
	}
	s := settings.Defaults()
	if ptr := stringSetting(&s, key); ptr != &s.WorkbenchRailIconSize {
		t.Fatalf("stringSetting(%q) did not return &WorkbenchRailIconSize", key)
	}
	for value, want := range map[string]string{
		settings.RailIconSizeSmall:  locales.SettingWorkbenchRailIconSizeSmall(),
		settings.RailIconSizeMedium: locales.SettingWorkbenchRailIconSizeMedium(),
		settings.RailIconSizeLarge:  locales.SettingWorkbenchRailIconSizeLarge(),
	} {
		if got := enumLabel(key, value); got != want {
			t.Errorf("enumLabel(%q, %q) = %q, want %q", key, value, got, want)
		}
	}
}

func TestRailWidthDynamicLayoutMath(t *testing.T) {
	w := New(Options{})
	defer w.shutdown()

	w.leftOpen = true
	w.leftWidth = theme.LeftPanelWidth
	w.structureOpen = true
	w.structureWidth = theme.StructurePanelWidth

	for _, tc := range []struct {
		preset    string
		wantWidth float32
	}{
		{settings.RailIconSizeSmall, theme.RailWidthSmall},
		{settings.RailIconSizeMedium, theme.RailWidth},
		{settings.RailIconSizeLarge, theme.RailWidthLarge},
	} {
		s := settings.Defaults()
		s.WorkbenchRailIconSize = tc.preset
		w.applySettings(s)

		if got := w.railMetrics().Width; got != tc.wantWidth {
			t.Fatalf("preset %q railMetrics().Width = %.1f, want %.1f", tc.preset, got, tc.wantWidth)
		}
		wantMax := float32(1280) - tc.wantWidth - theme.LeftPanelWidth - theme.StructurePanelWidth - theme.AIPanelEditorMin
		if got := w.aiPanelMaxWidth(1280); got != wantMax {
			t.Fatalf("preset %q aiPanelMaxWidth(1280) = %.1f, want %.1f", tc.preset, got, wantMax)
		}
	}
}

func TestResolveTooltipSide(t *testing.T) {
	macBar := ui.TitleBar{Height: 40, Left: 68, Bottom: 28}
	winBar := ui.TitleBar{Height: 32, Right: 138, Bottom: 32}

	tests := []struct {
		name   string
		side   TooltipSide
		bar    ui.TitleBar
		winW   float32
		anchor ui.Rect
		want   TooltipSide
	}{
		{
			name:   "explicit end stays end on macOS",
			side:   TooltipEnd,
			bar:    macBar,
			winW:   1280,
			anchor: ui.Rect{X: 4.5, Y: 45, W: 29, H: 29},
			want:   TooltipEnd,
		},
		{
			name:   "explicit bottom stays bottom",
			side:   TooltipBottom,
			bar:    ui.TitleBar{},
			winW:   1280,
			anchor: ui.Rect{X: 400, Y: 300, W: 24, H: 24},
			want:   TooltipBottom,
		},
		{
			name:   "auto stays above in fullscreen without title bar controls",
			side:   TooltipAuto,
			bar:    ui.TitleBar{},
			winW:   1280,
			anchor: ui.Rect{X: 45, Y: 48, W: 24, H: 24},
			want:   TooltipAuto,
		},
		{
			name:   "auto ignores zero bounds before first layout",
			side:   TooltipAuto,
			bar:    macBar,
			winW:   1280,
			anchor: ui.Rect{},
			want:   TooltipAuto,
		},
		{
			name:   "auto flips below near macOS traffic lights",
			side:   TooltipAuto,
			bar:    macBar,
			winW:   1280,
			anchor: ui.Rect{X: 45, Y: 48, W: 24, H: 24},
			want:   TooltipBottom,
		},
		{
			name:   "auto stays above when horizontally clear of macOS traffic lights",
			side:   TooltipAuto,
			bar:    macBar,
			winW:   1280,
			anchor: ui.Rect{X: 300, Y: 48, W: 24, H: 24},
			want:   TooltipAuto,
		},
		{
			name:   "auto stays above when vertically clear of macOS traffic lights",
			side:   TooltipAuto,
			bar:    macBar,
			winW:   1280,
			anchor: ui.Rect{X: 45, Y: 82, W: 24, H: 24},
			want:   TooltipAuto,
		},
		{
			name:   "auto flips below near Windows caption buttons",
			side:   TooltipAuto,
			bar:    winBar,
			winW:   1280,
			anchor: ui.Rect{X: 1248, Y: 48, W: 24, H: 24},
			want:   TooltipBottom,
		},
		{
			name:   "auto stays above when horizontally clear of Windows caption buttons",
			side:   TooltipAuto,
			bar:    winBar,
			winW:   1280,
			anchor: ui.Rect{X: 900, Y: 48, W: 24, H: 24},
			want:   TooltipAuto,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveTooltipSide(tc.side, tc.bar, tc.winW, tc.anchor); got != tc.want {
				t.Fatalf("resolveTooltipSide(%v, %+v, %.0f, %+v) = %v, want %v",
					tc.side, tc.bar, tc.winW, tc.anchor, got, tc.want)
			}
		})
	}
}
