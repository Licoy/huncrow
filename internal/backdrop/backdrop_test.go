package backdrop

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func writePNG(t *testing.T, img image.Image) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "picture.png", b.Bytes())
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// halves is black on its left half and white on its right.
func halves(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{A: 255}
			if x >= w/2 {
				c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestManagedAndResolve(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "mine.jpg")
	for _, tt := range []struct {
		value, want string
		managed     bool
	}{
		{"background-1.png", filepath.Join(dir, "background-1.png"), true},
		{"background-1.webp", filepath.Join(dir, "background-1.webp"), true},
		{abs, abs, false},
		{"background-1.txt", "", false},
		{"background-/../../x.png", "", false},
		{`background-\..\x.png`, "", false},
		{"mine.png", "", false},
		{"", "", false},
	} {
		if got := Managed(tt.value); got != tt.managed {
			t.Errorf("Managed(%q) = %v", tt.value, got)
		}
		got, err := Resolve(dir, tt.value)
		if got != tt.want || (err != nil) != (tt.want == "") || err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Resolve(%q) = %q, %v; want %q", tt.value, got, err, tt.want)
		}
	}
	if _, err := Resolve("", "background-1.png"); err == nil {
		t.Error("Resolve without a directory found a stored picture")
	}
}

func TestImportLoadRemove(t *testing.T) {
	src := writePNG(t, halves(8, 4))
	dir := filepath.Join(t.TempDir(), "backgrounds")
	name, err := Import(src, dir)
	if err != nil || !Managed(name) {
		t.Fatalf("Import = %q, %v", name, err)
	}
	path, err := Resolve(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	img, err := Load(t.Context(), path, 0)
	if err != nil || !bytes.Equal(img.Pix, halves(8, 4).Pix) {
		t.Fatalf("Load = %v, %v; want the picture unchanged", img, err)
	}
	for range 2 { // Removing twice is no error.
		if err := Remove(dir, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stored picture still there: %v", err)
	}
	if err := Remove(dir, src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("Remove deleted the user's own file: %v", err)
	}
}

func TestRejectedPictures(t *testing.T) {
	var g bytes.Buffer
	if err := gif.Encode(&g, halves(2, 2), nil); err != nil {
		t.Fatal(err)
	}
	// A PNG header alone claims the size; no pixel is decoded to refuse it.
	huge := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR"), make([]byte, 17)...)
	binary.BigEndian.PutUint32(huge[16:], 100_000)
	binary.BigEndian.PutUint32(huge[20:], 100_000)
	huge[24], huge[25] = 8, 6
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	for _, tt := range []struct {
		name string
		path string
		want error
	}{
		{"gif", writeFile(t, "a.png", g.Bytes()), ErrUnsupported},
		{"text", writeFile(t, "a.png", []byte("hello")), ErrUnsupported},
		{"directory", t.TempDir(), ErrUnsupported},
		{"bytes", writeFile(t, "a.png", make([]byte, MaxBytes+1)), ErrTooLarge},
		{"pixels", writeFile(t, "a.png", huge), ErrTooLarge},
		{"missing", filepath.Join(t.TempDir(), "none.png"), fs.ErrNotExist},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "backgrounds")
			if _, err := Import(tt.path, dir); !errors.Is(err, tt.want) {
				t.Errorf("Import error = %v, want %v", err, tt.want)
			}
			if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused picture left %s", dir)
			}
			if _, err := Load(t.Context(), tt.path, 0); !errors.Is(err, tt.want) {
				t.Errorf("Load error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestLoadReducesAndBlurs(t *testing.T) {
	path := writePNG(t, halves(4000, 40))
	img, err := Load(t.Context(), path, 0)
	if err != nil || img.Rect.Dx() != maxSide || img.Rect.Dy() != 38 {
		t.Fatalf("Load bounds = %v, %v", img.Bounds(), err)
	}
	img, err = Load(t.Context(), path, 20)
	if err != nil || img.Rect.Dx() != blurSide {
		t.Fatalf("Load blurred bounds = %v, %v", img.Bounds(), err)
	}
	at := func(x int) uint8 { return img.RGBAAt(x, 5).R }
	mid := blurSide / 2
	if at(0) != 0 || at(blurSide-1) != 255 {
		t.Errorf("far from the edge = %d, %d; want 0, 255", at(0), at(blurSide-1))
	}
	if !(at(mid-15) > 0 && at(mid-15) < at(mid) && at(mid) < at(mid+15) && at(mid+15) < 255) {
		t.Errorf("the edge is not blurred: %d %d %d", at(mid-15), at(mid), at(mid+15))
	}
	if img.RGBAAt(mid, 5).A != 255 {
		t.Error("blurring made an opaque picture translucent")
	}
}

func TestLoadCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Load(ctx, writePNG(t, halves(4, 4)), 3); !errors.Is(err, context.Canceled) {
		t.Fatalf("Load error = %v", err)
	}
}

func TestLoadTurnsPhotosUpright(t *testing.T) {
	// Taken with the camera turned: stored on its side, dark on the left.
	var b bytes.Buffer
	if err := jpeg.Encode(&b, halves(64, 32), &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	for _, order := range []binary.AppendByteOrder{binary.BigEndian, binary.LittleEndian} {
		mark := "MM"
		if order == binary.AppendByteOrder(binary.LittleEndian) {
			mark = "II"
		}
		tiff := order.AppendUint16([]byte(mark), 42)
		tiff = order.AppendUint32(tiff, 8)
		tiff = order.AppendUint16(tiff, 1)
		tiff = order.AppendUint16(tiff, exifOrientationTag)
		tiff = order.AppendUint16(tiff, 3)
		tiff = order.AppendUint32(tiff, 1)
		tiff = order.AppendUint16(tiff, 6)
		tiff = append(tiff, make([]byte, 6)...)
		app := append([]byte("Exif\x00\x00"), tiff...)
		data := append([]byte{0xff, 0xd8, 0xff, 0xe1}, byte((len(app)+2)>>8), byte(len(app)+2))
		data = append(append(data, app...), b.Bytes()[2:]...)
		img, err := Load(t.Context(), writeFile(t, "a.jpg", data), 0)
		if err != nil || img.Rect.Dx() != 32 || img.Rect.Dy() != 64 {
			t.Fatalf("Load = %v, %v; want 32x64", img.Bounds(), err)
		}
		// Turned clockwise, the left side is on top.
		if top, bottom := img.RGBAAt(16, 4).R, img.RGBAAt(16, 60).R; top > 20 || bottom < 235 {
			t.Errorf("top = %d, bottom = %d; want dark over light", top, bottom)
		}
	}
	if got := exifOrientation([]byte{0xff, 0xd8, 0xff, 0xe1, 0xff, 0xff, 'E'}); got != 1 {
		t.Errorf("orientation of a file cut short = %d", got)
	}
}

func TestOrientMirrors(t *testing.T) {
	// 1 2 3
	// 4 5 6
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		img.SetRGBA(i%3, i/3, color.RGBA{R: uint8(i + 1), A: 255})
	}
	for o, want := range map[int][]uint8{
		1: {1, 2, 3, 4, 5, 6},
		2: {3, 2, 1, 6, 5, 4},
		3: {6, 5, 4, 3, 2, 1},
		4: {4, 5, 6, 1, 2, 3},
		5: {1, 4, 2, 5, 3, 6},
		6: {4, 1, 5, 2, 6, 3},
		7: {6, 3, 5, 2, 4, 1},
		8: {3, 6, 2, 5, 1, 4},
	} {
		got := orient(img, o)
		var pix []uint8
		for i := 0; i < len(got.Pix); i += 4 {
			pix = append(pix, got.Pix[i])
		}
		if !bytes.Equal(pix, want) {
			t.Errorf("orientation %d = %v, want %v", o, pix, want)
		}
	}
}
