package app

import (
	"context"
	"errors"
	"image"
	"math"
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/backdrop"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	backgroundChromeOpacityKey  = "workbench.background.chromeOpacity"
	backgroundContentOpacityKey = "workbench.background.contentOpacity"
)

// backdropSource is what a drawn background is made from.
type backdropSource struct {
	image string
	blur  int
}

// backdropState is the background image of the window, and the settings page's
// controls of it.
type backdropState struct {
	// asked is the source last loaded or loading; gen tells its result from
	// those of earlier ones, which cancel stops.
	asked  backdropSource
	gen    uint64
	cancel context.CancelFunc
	busy   bool
	bmp    *ui.Bitmap
	// err is why the image does not show, or could not be imported.
	err error
	// importing is while the user chooses an image and it is copied.
	importing bool
	// material reports whether the window has the system's material.
	material bool

	// sliders hold the values of the settings page's sliders. An opacity shows
	// while its slider is dragged, and is saved when it is let go: dragKey is
	// its setting, dragLive whether the last frame still dragged it.
	sliders   map[string]*float64
	dragKey   string
	dragValue int
	dragLive  bool

	// loadFn overrides backdrop.Load in tests.
	loadFn func(ctx context.Context, path string, blur int) (*image.RGBA, error)
}

// backgroundSettings are the settings of the background, to compare.
type backgroundSettings struct {
	image, fit            string
	blur, chrome, content int
	translucent           bool
}

func backgroundOf(s settings.Settings) backgroundSettings {
	return backgroundSettings{
		image: s.BackgroundImage, fit: s.BackgroundFit, blur: s.BackgroundBlur,
		chrome: s.BackgroundChromeOpacity, content: s.BackgroundContentOpacity, translucent: s.BackgroundTranslucent,
	}
}

// backdropDir is where imported background images are kept, or "" without a
// user data directory.
func (w *Workbench) backdropDir() string {
	if w.opts.UserData == "" {
		return ""
	}
	return filepath.Join(w.opts.UserData, "backgrounds")
}

// ensureBackdrop loads the background image of the settings in the background
// when it is not the one asked for last. The image before it stays until the
// new one is ready.
func (w *Workbench) ensureBackdrop() {
	b := &w.backdrop
	src := backdropSource{image: w.set.BackgroundImage, blur: w.set.BackgroundBlur}
	if src.image == "" {
		src.blur = 0
	}
	if src == b.asked {
		return
	}
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	b.asked, b.busy, b.err = src, false, nil
	b.gen++
	if src.image == "" {
		b.bmp = nil
		return
	}
	gen, dir, load := b.gen, w.backdropDir(), b.loadFn
	if load == nil {
		load = backdrop.Load
	}
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	b.cancel, b.busy = cancel, true
	go func() {
		defer cancel()
		path, err := backdrop.Resolve(dir, src.image)
		var bmp *ui.Bitmap
		if err == nil {
			var img *image.RGBA
			if img, err = load(ctx, path, src.blur); err == nil {
				bmp = ui.NewBitmap(img)
			}
		}
		w.updateLive(func() {
			if gen != b.gen {
				return
			}
			b.busy, b.bmp, b.err = false, bmp, err
			if err != nil {
				w.toast(locales.BackgroundLoadFailed(backdropErrorText(err)))
			}
		})
	}()
}

func backdropErrorText(err error) string {
	switch {
	case errors.Is(err, backdrop.ErrUnsupported):
		return locales.BackgroundUnsupported()
	case errors.Is(err, backdrop.ErrTooLarge):
		return locales.BackgroundTooLarge()
	}
	return err.Error()
}

// backdropMaterialSupported reports whether the window can take and drop the
// system's material while it is open.
func (w *Workbench) backdropMaterialSupported() bool { return w.goos == "darwin" }

// syncBackdropMaterial puts the system's material behind the window, or takes
// it away, as the settings say. A background image would hide it.
func (w *Workbench) syncBackdropMaterial() {
	want := w.backdropMaterialSupported() && w.set.BackgroundTranslucent && w.set.BackgroundImage == ""
	if w.win == nil || want == w.backdrop.material {
		return
	}
	w.backdrop.material = want
	v := mygo.VibrancyNone
	if want {
		v = mygo.VibrancySidebar
	}
	w.win.SetVibrancy(v)
}

// backdropPalette is the opacity of the window's regions this frame, zero
// when nothing shows behind them. material is whether the system's does.
func (w *Workbench) backdropPalette(material bool) theme.Backdrop {
	b := &w.backdrop
	if b.dragKey != "" && !b.dragLive {
		b.dragKey = "" // The slider went away while it was dragged.
	}
	b.dragLive = false
	if b.bmp == nil && !material {
		return theme.Backdrop{}
	}
	frame, canvas := w.set.BackgroundChromeOpacity, w.set.BackgroundContentOpacity
	switch b.dragKey {
	case backgroundChromeOpacityKey:
		frame = b.dragValue
	case backgroundContentOpacityKey:
		canvas = b.dragValue
	}
	return theme.Backdrop{On: true, Frame: uint8(frame), Canvas: uint8(canvas)}
}

// drawBackdrop draws what shows behind the regions of the window: the
// background image, or nothing over the system's material.
func (w *Workbench) drawBackdrop(c *ui.Context, p *theme.Palette) {
	if !p.Backdrop.On {
		return
	}
	if w.backdrop.bmp == nil {
		c.Root().Background(ui.Transparent)
		return
	}
	c.Root().Background(p.Base).Draw(func(pt *ui.Painter, r ui.Rect) { w.paintBackdrop(pt, r, p) })
}

// paintBackdrop paints the background image as it fits window, over Base,
// which shows through and around it.
func (w *Workbench) paintBackdrop(pt *ui.Painter, window ui.Rect, p *theme.Palette) {
	pt.Fill(window, p.Base, 0)
	if w.backdrop.bmp != nil {
		pt.Image(w.backdrop.bmp, window, w.backdropFit())
	}
}

func (w *Workbench) backdropFit() ui.Fit {
	if w.set.BackgroundFit == settings.BackgroundFitContain {
		return ui.Contain
	}
	return ui.Cover
}

// coverRegion fills e, which lies over other content of a region filled with
// CanvasFill, so that it hides that content yet looks as the region does.
func (w *Workbench) coverRegion(c *ui.Context, e ui.Element, p *theme.Palette) {
	if !p.Backdrop.On || w.backdrop.bmp == nil {
		e.Background(p.Base)
		return
	}
	width, height := c.Size()
	e.Background(ui.Transparent).Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Clip(r, 0, func() {
			w.paintBackdrop(pt, ui.Rect{W: width, H: height}, p)
			pt.Fill(r, p.CanvasFill(), 0)
		})
	})
}

// chooseBackdrop lets the user choose an image, copies it to the user data
// directory and makes it the background.
func (w *Workbench) chooseBackdrop() {
	b, dir := &w.backdrop, w.backdropDir()
	if dir == "" || w.win == nil || b.importing {
		return
	}
	b.importing = true
	opts := mygo.OpenDialogOptions{
		Parent: w.win,
		Title:  locales.BackgroundChoose(),
		Filters: []mygo.FileFilter{{
			Name: locales.BackgroundImageFiles(), Extensions: []string{"png", "jpg", "jpeg", "webp"},
		}},
	}
	go func() {
		var name string
		paths, err := mygo.Dialog.Open(opts)
		if err == nil && len(paths) > 0 {
			name, err = backdrop.Import(paths[0], dir)
		}
		w.update(func() { w.backdropImported(dir, name, err) })
	}()
}

// backdropImported takes the image that an import stored in dir as name, ""
// when the user chose none.
func (w *Workbench) backdropImported(dir, name string, err error) {
	b := &w.backdrop
	b.importing = false
	if w.shutDown {
		// Nothing refers to the copy, and no window is left to say so.
		go func() { _ = backdrop.Remove(dir, name) }()
		return
	}
	if err != nil {
		b.err = err
		w.toast(locales.BackgroundImportFailed(backdropErrorText(err)))
		return
	}
	if name != "" {
		w.setBackdropImage(name)
	}
}

// setBackdropImage makes image the background, "" for none, and deletes the
// imported one it replaces once the settings are saved without it.
func (w *Workbench) setBackdropImage(image string) {
	old, dir := w.set.BackgroundImage, w.backdropDir()
	w.backdrop.err = nil
	w.set.BackgroundImage = image
	w.commitSettings()
	if old == image || !backdrop.Managed(old) {
		return
	}
	w.enqueueSettingsWrite(func(path string) error {
		saved, _, err := settings.Load(path)
		if err != nil || saved.BackgroundImage == old {
			return nil // Still in use: the save failed, or another window chose it again.
		}
		// A copy left behind does no harm, and the settings are saved.
		_ = backdrop.Remove(dir, old)
		return nil
	})
}

// backdropSettingControl is the control of a setting of the background; it
// reports whether k is one.
func (w *Workbench) backdropSettingControl(c *ui.Context, p *theme.Palette, k settings.KeyInfo) bool {
	s := &w.set
	switch k.Key {
	case "workbench.background.image":
		w.backdropImageControl(c, p)
	case "workbench.background.blur":
		w.backdropSlider(c, p, k.Key, &s.BackgroundBlur, settings.MaxBackgroundBlur, "", s.BackgroundImage == "")
	case backgroundChromeOpacityKey:
		w.backdropSlider(c, p, k.Key, &s.BackgroundChromeOpacity, settings.MaxBackgroundOpacity, "%", !p.Backdrop.On)
	case backgroundContentOpacityKey:
		w.backdropSlider(c, p, k.Key, &s.BackgroundContentOpacity, settings.MaxBackgroundOpacity, "%", !p.Backdrop.On)
	case "workbench.background.translucent":
		sw := ui.Switch(c, &s.BackgroundTranslucent).Label(settingName(k.Key))
		setButtonDisabled(sw, !w.backdropMaterialSupported() || s.BackgroundImage != "")
	default:
		return false
	}
	return true
}

func (w *Workbench) backdropImageControl(c *ui.Context, p *theme.Palette) {
	b := &w.backdrop
	image := w.set.BackgroundImage
	ui.Column(c).AlignItems(ui.End).Gap(theme.Space4).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(theme.Space4).Children(func() {
			if b.busy || b.importing {
				ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text3).Label(locales.BackgroundLoading())
			}
			if b.bmp != nil {
				ui.Image(c, b.bmp).Fit(ui.Cover).Size(theme.BackdropThumbW, theme.BackdropThumbH).
					Radius(theme.RadiusS).Margin(0, theme.Space4, 0, 0).Label(locales.BackgroundPreview())
			}
			label := locales.BackgroundChoose()
			if image != "" {
				label = locales.BackgroundReplace()
			}
			IconButton{Icon: icons.Image, Label: label, Disabled: b.importing || w.backdropDir() == ""}.
				Build(c.Key("choose")).OnClick(w.chooseBackdrop)
			if image != "" {
				IconButton{Icon: icons.Delete, Label: locales.BackgroundRemove(), Danger: true, Disabled: b.importing}.
					Build(c.Key("remove")).OnClick(func() { w.setBackdropImage("") })
			}
		})
		if b.err != nil {
			ui.Text(c, backdropErrorText(b.err)).FontSize(theme.FontSmall).TextColor(p.Deleted).
				MaxWidth(theme.SettingControl)
		}
	})
}

// backdropSlider changes *value, the setting key, between 0 and hi. It saves
// the setting when the pointer lets go of it.
func (w *Workbench) backdropSlider(c *ui.Context, p *theme.Palette, key string, value *int, hi int, unit string, disabled bool) {
	b := &w.backdrop
	v := b.sliders[key]
	if v == nil {
		if b.sliders == nil {
			b.sliders = map[string]*float64{}
		}
		v = new(float64)
		b.sliders[key] = v
	}
	if b.dragKey != key {
		*v = float64(*value)
	}
	ui.Row(c).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		slider := ui.Slider(c.Key("slider"), v, 0, float64(hi)).Width(theme.BackdropSliderWidth).Label(settingName(key))
		setButtonDisabled(slider, disabled)
		next := int(math.Round(*v))
		button, pressed := slider.PressedButton()
		switch {
		case disabled:
		case pressed && button == 0:
			b.dragKey, b.dragValue, b.dragLive = key, next, true
		default:
			*value = next
			if b.dragKey == key {
				b.dragKey = ""
			}
		}
		ui.Text(c, strconv.Itoa(next)+unit).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().
			Width(theme.BackdropValueWidth).TextAlign(ui.End)
	})
}
