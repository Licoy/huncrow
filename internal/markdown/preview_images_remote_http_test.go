package markdown

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/document"
)

func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{R: 242, G: 169, B: 59, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testSVGParser(data []byte) (SVGPreview, error) {
	return SVGPreview{
		Width:  20,
		Height: 10,
		Rasterize: func(w, h int) image.Image {
			return image.NewGray(image.Rect(0, 0, w, h))
		},
	}, nil
}

func TestPreviewImagesRemoteHTTPAndSniffing(t *testing.T) {
	pngBytes := encodeTestPNG(t, 16, 12)
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10"><rect width="20" height="10"/></svg>`)
	retinaPNG := encodeTestPNG(t, 3000, 1500)

	var gotUserAgent atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUserAgent.Store(r.Header.Get("User-Agent"))
		switch r.URL.Path {
		case "/assets/no-ext-png":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(pngBytes)
		case "/assets/no-ext-svg":
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			_, _ = w.Write(svgBytes)
		case "/assets/sniff-svg":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("  \n" + string(svgBytes)))
		case "/assets/redirect":
			http.Redirect(w, r, "/assets/no-ext-png", http.StatusFound)
		case "/assets/retina":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(retinaPNG)
		case "/assets/huge":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(bytes.Repeat([]byte("A"), previewImageBytes+64))
		case "/assets/not-found":
			http.Error(w, "missing", http.StatusNotFound)
		case "/assets/bad-svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte("<svg>" + strings.Repeat("<g>", document.SVGMaxDepth) + strings.Repeat("</g>", document.SVGMaxDepth) + "</svg>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	loader := NewPreviewImagesWithOptions(t.Context(), nil, "", PreviewImageOptions{
		ParseSVG:     testSVGParser,
		RemotePolicy: RemoteImagesAll,
		HTTPClient: func(context.Context) (*http.Client, error) {
			return srv.Client(), nil
		},
	})

	// Extensionless PNG (like GitHub user-attachments).
	var got image.Rectangle
	if err := loader.Load(srv.URL+"/assets/no-ext-png", func(img image.Image) { got = img.Bounds() }); err != nil || got.Dx() != 16 || got.Dy() != 12 {
		t.Fatalf("no-ext-png = %v, %v; want 16x12", got, err)
	}
	if ua, _ := gotUserAgent.Load().(string); ua != remoteImageUserAgent {
		t.Fatalf("User-Agent = %q, want %q", ua, remoteImageUserAgent)
	}

	// Extensionless SVG via Content-Type and byte sniffing.
	for _, p := range []string{"/assets/no-ext-svg", "/assets/sniff-svg"} {
		var sz image.Point
		if err := loader.Load(srv.URL+p, func(img image.Image) { sz = img.Bounds().Size() }); err != nil || sz != image.Pt(20, 10) {
			t.Fatalf("%s = %v, %v; want 20x10", p, sz, err)
		}
	}

	// 302 redirect (GitHub user-attachments -> S3).
	got = image.Rectangle{}
	if err := loader.Load(srv.URL+"/assets/redirect", func(img image.Image) { got = img.Bounds() }); err != nil || got.Dx() != 16 || got.Dy() != 12 {
		t.Fatalf("redirect = %v, %v; want 16x12", got, err)
	}

	// Retina high-res PNG downsampled to richPreviewDisplaySide (2048x1024).
	var retinaSize image.Point
	if err := loader.Load(srv.URL+"/assets/retina", func(img image.Image) { retinaSize = img.Bounds().Size() }); err != nil {
		t.Fatalf("retina load failed: %v", err)
	}
	if retinaSize.X != richPreviewDisplaySide || retinaSize.Y != richPreviewDisplaySide/2 {
		t.Fatalf("retina downsampled size = %v, want %dx%d", retinaSize, richPreviewDisplaySide, richPreviewDisplaySide/2)
	}

	// Oversized payload rejected.
	if err := loader.Load(srv.URL+"/assets/huge", func(image.Image) { t.Fatal("huge reached use") }); !errors.Is(err, ErrPreviewImageLimit) {
		t.Fatalf("huge err = %v, want ErrPreviewImageLimit", err)
	}

	// Remote SVG bomb rejected.
	if err := loader.Load(srv.URL+"/assets/bad-svg", func(image.Image) { t.Fatal("bad-svg reached use") }); !errors.Is(err, ErrPreviewImageLimit) {
		t.Fatalf("bad-svg err = %v, want ErrPreviewImageLimit", err)
	}

	// 404 returns PreviewImageHTTPError.
	var httpErr *PreviewImageHTTPError
	if err := loader.Load(srv.URL+"/assets/not-found", func(image.Image) { t.Fatal("404 reached use") }); !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Fatalf("404 err = %v, want HTTP 404", err)
	}
}

func TestPreviewImagesRemotePolicies(t *testing.T) {
	pngBytes := encodeTestPNG(t, 4, 4)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(pngBytes)
	}))
	defer httpSrv.Close()

	httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/downgrade" {
			http.Redirect(w, r, httpSrv.URL+"/pic", http.StatusFound)
			return
		}
		_, _ = w.Write(pngBytes)
	}))
	defer httpsSrv.Close()

	// RemoteImagesOff blocks both HTTP and HTTPS.
	off := NewPreviewImagesWithOptions(t.Context(), nil, "", PreviewImageOptions{
		RemotePolicy: RemoteImagesOff,
	})
	if err := off.Load(httpsSrv.URL+"/pic", func(image.Image) {}); !errors.Is(err, ErrPreviewImageLocal) {
		t.Fatalf("off policy on https = %v, want ErrPreviewImageLocal", err)
	}
	if err := off.Load(httpSrv.URL+"/pic", func(image.Image) {}); !errors.Is(err, ErrPreviewImageLocal) {
		t.Fatalf("off policy on http = %v, want ErrPreviewImageLocal", err)
	}

	// RemoteImagesHTTPS allows HTTPS, blocks HTTP and HTTPS->HTTP downgrade redirects.
	httpsOnly := NewPreviewImagesWithOptions(t.Context(), nil, "", PreviewImageOptions{
		RemotePolicy: RemoteImagesHTTPS,
		HTTPClient: func(context.Context) (*http.Client, error) {
			return httpsSrv.Client(), nil
		},
	})
	var okLoaded bool
	if err := httpsOnly.Load(httpsSrv.URL+"/pic", func(image.Image) { okLoaded = true }); err != nil || !okLoaded {
		t.Fatalf("https policy on https = %v (loaded=%v)", err, okLoaded)
	}
	if err := httpsOnly.Load(httpSrv.URL+"/pic", func(image.Image) {}); !errors.Is(err, ErrPreviewImageHTTPSOnly) {
		t.Fatalf("https policy on http = %v, want ErrPreviewImageHTTPSOnly", err)
	}
	if err := httpsOnly.Load(httpsSrv.URL+"/downgrade", func(image.Image) {}); !errors.Is(err, ErrPreviewImageHTTPSOnly) {
		t.Fatalf("https policy on downgrade redirect = %v, want ErrPreviewImageHTTPSOnly", err)
	}

	// Non-HTTP schemes always rejected.
	all := NewPreviewImagesWithOptions(t.Context(), nil, "", PreviewImageOptions{
		RemotePolicy: RemoteImagesAll,
	})
	if err := all.Load("ftp://example.com/a.png", func(image.Image) {}); !errors.Is(err, ErrPreviewImageLocal) {
		t.Fatalf("ftp scheme = %v, want ErrPreviewImageLocal", err)
	}
}

func TestPreviewImagesDiskCacheFreshAnd304(t *testing.T) {
	pngBytes := encodeTestPNG(t, 8, 6)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.Header().Set("Cache-Control", "max-age=60")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Cache-Control", "max-age=60")
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	cache := NewRemoteImageDiskCache(t.TempDir(), 1<<20)
	cache.now = func() time.Time { return now }

	newLoader := func() *PreviewImages {
		return NewPreviewImagesWithOptions(t.Context(), nil, "", PreviewImageOptions{
			RemotePolicy: RemoteImagesAll,
			DiskCache:    cache,
			HTTPClient:   func(context.Context) (*http.Client, error) { return srv.Client(), nil },
		})
	}

	// 1st request: downloads from server and caches on disk.
	if err := newLoader().Load(srv.URL+"/logo", func(image.Image) {}); err != nil {
		t.Fatalf("first load: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after 1st load = %d, want 1", hits.Load())
	}

	// 2nd request while fresh: served purely from disk.
	if err := newLoader().Load(srv.URL+"/logo", func(image.Image) {}); err != nil {
		t.Fatalf("second load (cached): %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after fresh cache load = %d, want 1", hits.Load())
	}

	// Advance clock past max-age: revalidates via ETag -> 304 Not Modified.
	now = now.Add(2 * time.Minute)
	var got image.Rectangle
	if err := newLoader().Load(srv.URL+"/logo", func(img image.Image) { got = img.Bounds() }); err != nil || got.Dx() != 8 || got.Dy() != 6 {
		t.Fatalf("revalidated load = %v, %v; want 8x6", got, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits after 304 revalidation = %d, want 2", hits.Load())
	}

	// Corrupt disk entry: recovers by re-fetching from origin.
	bodyPath, _ := cache.paths(srv.URL + "/logo")
	if err := os.WriteFile(bodyPath, []byte("not-a-png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := newLoader().Load(srv.URL+"/logo", func(img image.Image) { got = img.Bounds() }); err != nil || got.Dx() != 8 || got.Dy() != 6 {
		t.Fatalf("corrupt cache recovery = %v, %v; want 8x6", got, err)
	}
	if hits.Load() != 3 {
		t.Fatalf("hits after corrupt cache recovery = %d, want 3", hits.Load())
	}
}

func TestPreviewImagesDataURI(t *testing.T) {
	pngBytes := encodeTestPNG(t, 6, 5)
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	svgURI := "data:image/svg+xml;utf8,%3Csvg%20viewBox%3D%220%200%2020%2010%22%3E%3Crect%20width%3D%2220%22%20height%3D%2210%22/%3E%3C/svg%3E"

	// Data URIs are self-contained and allowed even under RemoteImagesOff.
	loader := NewPreviewImagesWithOptions(t.Context(), nil, "", PreviewImageOptions{
		ParseSVG:     testSVGParser,
		RemotePolicy: RemoteImagesOff,
	})
	var got image.Rectangle
	if err := loader.Load(pngURI, func(img image.Image) { got = img.Bounds() }); err != nil || got.Dx() != 6 || got.Dy() != 5 {
		t.Fatalf("data png = %v, %v; want 6x5", got, err)
	}
	if err := loader.Load(svgURI, func(img image.Image) { got = img.Bounds() }); err != nil || got.Dx() != 20 || got.Dy() != 10 {
		t.Fatalf("data svg = %v, %v; want 20x10", got, err)
	}
	if err := loader.Load("data:text/html;base64,PHNjcmlwdD4=", func(image.Image) {}); !errors.Is(err, ErrPreviewImageLocal) {
		t.Fatalf("non-image data URI = %v, want ErrPreviewImageLocal", err)
	}
}
