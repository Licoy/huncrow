package markdown

import (
	"encoding/base64"
	"image"
	"testing"
)

func TestPreviewImagesSVGScaleKeepsDisplaySize(t *testing.T) {
	svgURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="20" height="10"/>`))
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encodeTestPNG(t, 16, 12))

	for _, tc := range []struct {
		name         string
		scale        float64
		src          string
		wantPix      image.Point
		wantW, wantH int
	}{
		{"svg unset scale", 0, svgURI, image.Pt(20, 10), 20, 10},
		{"svg 2x", 2, svgURI, image.Pt(40, 20), 20, 10},
		{"svg capped at 4x", 9, svgURI, image.Pt(80, 40), 20, 10},
		{"png ignores svg scale", 2, pngURI, image.Pt(16, 12), 16, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loader := NewPreviewImagesWithOptions(t.Context(), nil, "", PreviewImageOptions{
				ParseSVG: testSVGParser,
				SVGScale: tc.scale,
			})
			var got PreviewImage
			if err := loader.LoadSized(tc.src, func(img PreviewImage) { got = img }); err != nil {
				t.Fatal(err)
			}
			if pix := got.Image.Bounds().Size(); pix != tc.wantPix || got.Width != tc.wantW || got.Height != tc.wantH {
				t.Fatalf("got %v pixels shown at %dx%d, want %v shown at %dx%d",
					pix, got.Width, got.Height, tc.wantPix, tc.wantW, tc.wantH)
			}
		})
	}
}

func TestSVGPreviewSizeLimits(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height float64
		scale         float64
		want          svgSize
		wantErr       bool
	}{
		{name: "fractional size rounds up", width: 90.5, height: 20, scale: 2, want: svgSize{w: 91, h: 20, pixW: 181, pixH: 40}},
		{name: "side limit lowers scale", width: 3000, height: 10, scale: 2, want: svgSize{w: 3000, h: 10, pixW: 4096, pixH: 14}},
		{name: "pixel budget lowers scale", width: 2000, height: 2000, scale: 2, want: svgSize{w: 2000, h: 2000, pixW: 2048, pixH: 2048}},
		{name: "never below 1x", width: 4096, height: 1024, scale: 2, want: svgSize{w: 4096, h: 1024, pixW: 4096, pixH: 1024}},
		{name: "over budget at 1x", width: 4096, height: 2048, scale: 2, wantErr: true},
		{name: "empty", width: 0, height: 10, scale: 2, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svgPreviewSize(tc.width, tc.height, tc.scale)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			if err == nil && (got.pixW*got.pixH > previewImagePixels || got.pixW > previewImageSide || got.pixH > previewImageSide) {
				t.Fatalf("bitmap %dx%d exceeds limits", got.pixW, got.pixH)
			}
		})
	}
}
