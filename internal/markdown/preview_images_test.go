package markdown

import (
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestMarkdownPreviewImageLimits(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	putPreviewPNG(t, filepath.Join(ws.Root(), "photo.png"), 4, 3)
	putPreviewPNG(t, filepath.Join(ws.Root(), "wide.png"), previewImageSide+1, 1)
	large := filepath.Join(ws.Root(), "large.png")
	if err := os.WriteFile(large, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, previewImageBytes+1); err != nil {
		t.Fatal(err)
	}
	loader := NewPreviewImages(t.Context(), ws, filepath.Join(ws.Root(), "readme.md"), nil)
	var bounds image.Rectangle
	var calls int
	use := func(img image.Image) { bounds = img.Bounds(); calls++ }
	if err := loader.Load("./photo.png", use); err != nil || bounds.Dx() != 4 || bounds.Dy() != 3 {
		t.Fatalf("local image %v: %v", bounds, err)
	}
	for _, tc := range []struct {
		src  string
		want error
	}{
		{"wide.png", ErrPreviewImageLimit},
		{"large.png", ErrPreviewImageLimit},
		{".", fsutil.ErrNotRegular},
		{"https://example.test/image.png", ErrPreviewImageLocal},
		{filepath.Join(t.TempDir(), "photo.png"), workspace.ErrOutsideWorkspace},
	} {
		if err := loader.Load(tc.src, use); !errors.Is(err, tc.want) {
			t.Errorf("load %q: %v, want %v", tc.src, err, tc.want)
		}
	}
	if calls != 1 {
		t.Fatal("invalid sources reached the preview")
	}
}

func TestMarkdownPreviewImageRequestBudget(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	putPreviewPNG(t, filepath.Join(ws.Root(), "photo.png"), 1, 1)
	writePreviewSVG(t, ws, "image.svg", `<svg viewBox="0 0 2.5 1"><rect width="2.5" height="1"/></svg>`)
	loader := NewPreviewImages(t.Context(), ws, filepath.Join(ws.Root(), "doc.md"), func([]byte) (SVGPreview, error) {
		return SVGPreview{
			Width: 2.5, Height: 1,
			Rasterize: func(w, h int) image.Image {
				return image.NewGray(image.Rect(0, 0, w, h))
			},
		}, nil
	})
	for range previewImageCount - 1 {
		if err := loader.Load("photo.png", func(image.Image) {}); err != nil {
			t.Fatal(err)
		}
	}
	var svgSize image.Point
	if err := loader.Load("image.svg", func(img image.Image) { svgSize = img.Bounds().Size() }); err != nil || svgSize != image.Pt(3, 1) {
		t.Fatalf("SVG size = %v, err = %v; want 3x1", svgSize, err)
	}
	if err := loader.Load("photo.png", func(image.Image) {}); !errors.Is(err, ErrPreviewImageLimit) {
		t.Fatalf("image count beyond the budget: %v", err)
	}
}

func TestMarkdownSVGPreviewStructureLimits(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, svg string }{
		{"depth", "<svg>" + strings.Repeat("<g>", document.SVGMaxDepth) + strings.Repeat("</g>", document.SVGMaxDepth) + "</svg>"},
		{"elements", "<svg>" + strings.Repeat("<rect/>", document.SVGMaxElements) + "</svg>"},
		{"styles", "<svg><style>" + strings.Repeat("rect{fill:red}", document.SVGMaxStyleBlocks+1) + "</style></svg>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writePreviewSVG(t, ws, "image.svg", tc.svg)
			loader := NewPreviewImages(t.Context(), ws, filepath.Join(ws.Root(), "doc.md"), func([]byte) (SVGPreview, error) {
				t.Fatal("over-budget SVG reached the native parser")
				return SVGPreview{}, nil
			})
			err := loader.Load("image.svg", func(image.Image) { t.Fatal("over-budget SVG reached the preview") })
			if !errors.Is(err, ErrPreviewImageLimit) {
				t.Fatalf("load SVG: %v, want %v", err, ErrPreviewImageLimit)
			}
		})
	}
}

func TestMarkdownSVGPreviewSharedBudgets(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const svg = `<svg viewBox="0 0 1 1"><rect width="1" height="1"/></svg>`
	writePreviewSVG(t, ws, "image.svg", svg)
	pngPath := filepath.Join(ws.Root(), "photo.png")
	putPreviewPNG(t, pngPath, 1, 1)
	info, err := os.Stat(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		bytes, pixels int
		wantParse     bool
	}{
		{"bytes", previewTotalBytes - len(svg) - int(info.Size()) + 1, 0, false},
		{"pixels", 0, previewTotalPixels - 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parsed bool
			loader := NewPreviewImages(t.Context(), ws, filepath.Join(ws.Root(), "doc.md"), func([]byte) (SVGPreview, error) {
				parsed = true
				return SVGPreview{Width: 1, Height: 1, Rasterize: func(int, int) image.Image {
					t.Fatal("over-budget SVG was rasterized")
					return nil
				}}, nil
			})
			if err := loader.reserve(0, tc.bytes, tc.pixels); err != nil {
				t.Fatal(err)
			}
			if err := loader.Load("photo.png", func(image.Image) {}); err != nil {
				t.Fatal(err)
			}
			err := loader.Load("image.svg", func(image.Image) { t.Fatal("over-budget SVG reached the preview") })
			if !errors.Is(err, ErrPreviewImageLimit) || parsed != tc.wantParse {
				t.Fatalf("load SVG: parsed=%v, err=%v; want parsed=%v, err=%v", parsed, err, tc.wantParse, ErrPreviewImageLimit)
			}
		})
	}
}

func writePreviewSVG(t *testing.T, ws *workspace.Workspace, name, svg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(ws.Root(), name), []byte(svg), 0o600); err != nil {
		t.Fatal(err)
	}
}

func putPreviewPNG(t *testing.T, path string, width, height int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(png.Encode(f, image.NewGray(image.Rect(0, 0, width, height))), f.Close()); err != nil {
		t.Fatal(err)
	}
}
