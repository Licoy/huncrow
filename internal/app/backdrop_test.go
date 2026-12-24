package app

import (
	"context"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/backdrop"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func backdropWorkbench(t *testing.T) (*Workbench, chan func()) {
	t.Helper()
	w := New(Options{UserData: t.TempDir()})
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }
	t.Cleanup(w.shutdown)
	return w, updates
}

func writeBackdropPicture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(png.Encode(f, image.NewRGBA(image.Rect(0, 0, 4, 4))), f.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackdropLoadsLatestSource(t *testing.T) {
	w, updates := backdropWorkbench(t)
	b := &w.backdrop
	type call struct {
		blur    int
		release chan struct{}
	}
	calls := make(chan call, 4)
	b.loadFn = func(_ context.Context, _ string, blur int) (*image.RGBA, error) {
		c := call{blur, make(chan struct{})}
		calls <- c
		<-c.release // Not canceled, as a decode that is almost done.
		return image.NewRGBA(image.Rect(0, 0, 10+blur, 1)), nil
	}
	w.set.BackgroundImage = writeBackdropPicture(t)
	w.ensureBackdrop()
	w.ensureBackdrop() // The next frame asks for nothing again.
	first := <-calls
	w.set.BackgroundBlur = 5
	w.ensureBackdrop()
	second := <-calls
	close(second.release)
	pumpUpdatesUntil(t, updates, func() bool { return b.bmp != nil })
	latest := b.bmp
	if width, _ := latest.Size(); width != 15 || b.busy {
		t.Fatalf("width = %v, busy = %v; want the blurred picture", width, b.busy)
	}
	close(first.release)
	(<-updates)()
	if b.bmp != latest {
		t.Fatal("a stale load replaced the picture")
	}
	if len(calls) != 0 {
		t.Fatal("a source was loaded twice")
	}
	w.set.BackgroundImage = ""
	w.ensureBackdrop()
	if b.bmp != nil {
		t.Fatal("the picture stayed after it was removed")
	}
}

func TestBackdropLoadFailureShowsOnceAndRecovers(t *testing.T) {
	w, updates := backdropWorkbench(t)
	b := &w.backdrop
	w.set.BackgroundImage = filepath.Join(t.TempDir(), "gone.png")
	w.ensureBackdrop()
	pumpUpdatesUntil(t, updates, func() bool { return !b.busy })
	w.ensureBackdrop()
	if b.busy || b.bmp != nil || !errors.Is(b.err, fs.ErrNotExist) || len(w.toasts) != 1 {
		t.Fatalf("busy = %v, err = %v, toasts = %d; want one failure", b.busy, b.err, len(w.toasts))
	}
	if got := w.backdropPalette(false); got != (theme.Backdrop{}) {
		t.Fatalf("backdropPalette = %+v without a picture", got)
	}
	w.set.BackgroundImage = writeBackdropPicture(t)
	w.ensureBackdrop()
	pumpUpdatesUntil(t, updates, func() bool { return b.bmp != nil })
	if b.err != nil {
		t.Fatalf("err = %v after a picture loaded", b.err)
	}
}

func TestBackdropImportReplacesStoredPicture(t *testing.T) {
	w, updates := backdropWorkbench(t)
	dir := w.backdropDir()
	src := writeBackdropPicture(t)
	saved := func() string {
		s, _, err := settings.Load(w.settingsPath())
		if err != nil {
			t.Fatal(err)
		}
		return s.BackgroundImage
	}
	stored := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	settle := func() {
		pumpUpdatesUntil(t, updates, func() bool { return !w.settingsSaving && len(w.settingsWrites) == 0 })
	}
	add := func() string {
		name, err := backdrop.Import(src, dir)
		if err != nil {
			t.Fatal(err)
		}
		w.backdropImported(dir, name, nil)
		settle()
		return name
	}
	first := add()
	if saved() != first || !stored(first) {
		t.Fatalf("saved %q, want %q kept", saved(), first)
	}
	second := add()
	if saved() != second || !stored(second) || stored(first) {
		t.Fatalf("saved %q; stored first = %v, second = %v", saved(), stored(first), stored(second))
	}
	w.backdropImported(dir, "", nil) // The dialog was canceled.
	w.backdropImported(dir, "", backdrop.ErrTooLarge)
	if w.set.BackgroundImage != second || !errors.Is(w.backdrop.err, backdrop.ErrTooLarge) {
		t.Fatalf("image = %q, err = %v; want the picture kept", w.set.BackgroundImage, w.backdrop.err)
	}
	if want := locales.BackgroundImportFailed(locales.BackgroundTooLarge()); w.toasts[len(w.toasts)-1].Title != want {
		t.Fatalf("toast = %q, want %q", w.toasts[len(w.toasts)-1].Title, want)
	}
	// The user's own file is not the app's to delete.
	w.setBackdropImage(src)
	settle()
	w.setBackdropImage("")
	settle()
	if _, err := os.Stat(src); err != nil || stored(second) || saved() != "" || w.backdrop.err != nil {
		t.Fatalf("own file: %v; stored = %v, saved = %q", err, stored(second), saved())
	}
}

func TestBackdropPalettePreviewsDraggedOpacity(t *testing.T) {
	w, _ := backdropWorkbench(t)
	if got, want := w.backdropPalette(true), (theme.Backdrop{On: true, Frame: 70, Canvas: 80}); got != want {
		t.Fatalf("backdropPalette = %+v, want %+v", got, want)
	}
	b := &w.backdrop
	b.dragKey, b.dragValue, b.dragLive = backgroundContentOpacityKey, 30, true
	if got := w.backdropPalette(true); got.Canvas != 30 || got.Frame != 70 {
		t.Fatalf("while dragging = %+v", got)
	}
	// The slider was not built since: its value goes with it.
	if got := w.backdropPalette(true); got.Canvas != 80 {
		t.Fatalf("after the slider went away = %+v", got)
	}
}

func TestDiffThemeOverBackdrop(t *testing.T) {
	w, _ := backdropWorkbench(t)
	p := theme.Dark
	if w.diffTheme(&p, nil) != w.editorTheme(&p) {
		t.Fatal("an opaque window has a theme of its own for diffs")
	}
	p.Backdrop = theme.Backdrop{On: true}
	d := w.diffTheme(&p, nil)
	// Without an opaque enough fill MyGo tints the lines changed over white.
	if d.Background.A < 128 || d != w.diffTheme(&p, nil) {
		t.Fatalf("diff background = %+v", d.Background)
	}
	if bg := w.editorTheme(&p).Background; bg.A != 0 || bg == (theme.Palette{}).Base {
		t.Fatalf("editor background = %+v; want clear, yet set", bg)
	}
	if w.terminalTheme(&p) != w.terminalTheme(&theme.Dark) {
		t.Fatal("the backdrop changed the terminal's theme")
	}
}

func TestBackdropMaterialNeedsMacOS(t *testing.T) {
	w, _ := backdropWorkbench(t)
	for goos, want := range map[string]bool{"darwin": true, "windows": false, "linux": false} {
		w.goos = goos
		if got := w.backdropMaterialSupported(); got != want {
			t.Errorf("%s: supported = %v", goos, got)
		}
	}
}
