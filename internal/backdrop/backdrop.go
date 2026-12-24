// Package backdrop reads, blurs and stores the picture behind the workbench.
// Its functions are safe for concurrent use.
package backdrop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // Registers JPEG.
	_ "image/png"  // Registers PNG.
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // Registers WebP.
)

// Limits of the pictures taken.
const (
	MaxBytes  = 20 << 20
	MaxPixels = 32_000_000
)

const (
	// maxSide bounds the longer side of the picture kept to draw, enough for
	// a 4K window.
	maxSide = 3840
	// blurSide is the longer side a picture is reduced to before it is
	// blurred, and the size a blur radius is measured at, so that a radius
	// looks the same whatever the picture's resolution.
	blurSide = 1920

	managedPrefix = "background-"
)

var (
	// ErrUnsupported is a file that is not a PNG, JPEG or WebP picture.
	ErrUnsupported = errors.New("unsupported background image")
	// ErrTooLarge is a picture over MaxBytes or MaxPixels.
	ErrTooLarge = errors.New("background image too large")
)

var formats = []string{"png", "jpeg", "webp"}

// Managed reports whether name is that of a picture Import stored, rather
// than a path to one the user keeps elsewhere.
func Managed(name string) bool {
	if !strings.HasPrefix(name, managedPrefix) || strings.ContainsAny(name, `/\:`) {
		return false
	}
	return slices.Contains(formats, strings.TrimPrefix(filepath.Ext(name), "."))
}

// Resolve returns the file that the setting's value names: a picture stored
// in dir, or an absolute path.
func Resolve(dir, value string) (string, error) {
	switch {
	case Managed(value) && dir != "":
		return filepath.Join(dir, value), nil
	case filepath.IsAbs(value):
		return value, nil
	}
	return "", fmt.Errorf("background image %q: %w", value, fs.ErrNotExist)
}

// Load decodes the picture at path upright, no larger than the workbench
// draws it, and blurs it by radius pixels as of a picture 1920 pixels wide.
func Load(ctx context.Context, path string, radius int) (*image.RGBA, error) {
	data, _, err := read(path)
	if err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	side := maxSide
	if radius > 0 {
		side = blurSide
	}
	img := orient(fit(src, side), exifOrientation(data))
	if radius > 0 {
		b := img.Bounds()
		r := (radius*max(b.Dx(), b.Dy()) + blurSide/2) / blurSide
		blur(img, max(r, 1))
	}
	return img, ctx.Err()
}

// Import checks the picture at path and copies it into dir under a name of
// its own, which it returns.
func Import(path, dir string) (name string, err error) {
	data, format, err := read(path)
	if err != nil {
		return "", err
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, managedPrefix+"*."+format)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return filepath.Base(f.Name()), nil
}

// Remove deletes the picture Import stored in dir as name; it leaves the
// user's own files, and those already gone, alone.
func Remove(dir, name string) error {
	if dir == "" || !Managed(name) {
		return nil
	}
	if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// read returns the bytes and the format of the picture at path, having
// checked its size before any pixel is decoded.
func read(path string) ([]byte, string, error) {
	// Opening a pipe or a device could block for ever.
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", ErrUnsupported
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > MaxBytes {
		return nil, "", ErrTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !slices.Contains(formats, format) {
		return nil, "", ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxPixels/cfg.Height {
		return nil, "", ErrTooLarge
	}
	return data, format, nil
}

// fit copies src, reduced to at most side pixels on its longer side.
func fit(src image.Image, side int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if long := max(w, h); long > side {
		w, h = max(w*side/long, 1), max(h*side/long, 1)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == b.Dx() && h == b.Dy() {
		draw.Draw(dst, dst.Rect, src, b.Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(dst, dst.Rect, src, b, draw.Src, nil)
	}
	return dst
}

// blur blurs img in place: three box blurs, close to a Gaussian, at a cost
// that does not grow with the radius.
func blur(img *image.RGBA, radius int) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	line := make([]byte, 4*max(w, h))
	for range 3 {
		for y := range h {
			boxLine(img.Pix[y*img.Stride:], 4, w, radius, line)
		}
		for x := range w {
			boxLine(img.Pix[4*x:], img.Stride, h, radius, line)
		}
	}
}

// boxLine averages each of the n pixels of pix, step bytes apart, with those
// within radius of it, the ends repeating past the edges. tmp holds a line.
func boxLine(pix []byte, step, n, radius int, tmp []byte) {
	for i := range n {
		copy(tmp[4*i:4*i+4], pix[i*step:i*step+4])
	}
	size := 2*radius + 1
	for k := range 4 {
		at := func(i int) int { return int(tmp[4*min(max(i, 0), n-1)+k]) }
		sum := 0
		for i := -radius; i <= radius; i++ {
			sum += at(i)
		}
		for i := range n {
			pix[i*step+k] = byte((sum + size/2) / size)
			sum += at(i+radius+1) - at(i-radius)
		}
	}
}
