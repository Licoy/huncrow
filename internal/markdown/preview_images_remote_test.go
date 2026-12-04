package markdown

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"path"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

type remoteImageEntry struct {
	isDir bool
	data  []byte
	size  int64
}

type fakePreviewBackend struct {
	mu          sync.Mutex
	files       map[string]remoteImageEntry
	lastMaxSize int64
}

func (b *fakePreviewBackend) List(context.Context, string) ([]workspace.Entry, error) {
	return nil, nil
}
func (b *fakePreviewBackend) CreateFile(context.Context, string) error     { return nil }
func (b *fakePreviewBackend) CreateDir(context.Context, string) error      { return nil }
func (b *fakePreviewBackend) Rename(context.Context, string, string) error { return nil }
func (b *fakePreviewBackend) Move(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b *fakePreviewBackend) Copy(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b *fakePreviewBackend) Trash(context.Context, []string) error { return nil }
func (b *fakePreviewBackend) Readme(context.Context) string         { return "" }
func (b *fakePreviewBackend) Watch(context.Context, func([]workspace.Change)) error {
	return nil
}
func (b *fakePreviewBackend) WatchDirs([]string) {}
func (b *fakePreviewBackend) Close() error       { return nil }

func (b *fakePreviewBackend) StatFile(context.Context, string) (workspace.FileStat, error) {
	return workspace.FileStat{}, fs.ErrNotExist
}
func (b *fakePreviewBackend) StatBatch(context.Context, []string) (map[string]workspace.FileStat, error) {
	return map[string]workspace.FileStat{}, nil
}
func (b *fakePreviewBackend) CheckFile(context.Context, string, workspace.FileStamp) (workspace.FileCheckResult, error) {
	return workspace.FileCheckResult{State: workspace.FileDeleted}, nil
}
func (b *fakePreviewBackend) WriteFile(context.Context, string, []byte, *workspace.FileStamp, workspace.WriteFileOptions) (workspace.FileStamp, error) {
	return workspace.FileStamp{}, workspace.ErrReadOnly
}

func (b *fakePreviewBackend) ReadFile(ctx context.Context, p string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileReadResult{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastMaxSize = opts.MaxSize
	entry, ok := b.files[path.Clean(p)]
	if !ok {
		return workspace.FileReadResult{}, fs.ErrNotExist
	}
	if entry.isDir {
		return workspace.FileReadResult{}, fsutil.ErrNotRegular
	}
	size := entry.size
	if size == 0 {
		size = int64(len(entry.data))
	}
	if opts.MaxSize > 0 && size > opts.MaxSize {
		return workspace.FileReadResult{Size: size, ReadOnly: true, TooLarge: true}, nil
	}
	return workspace.FileReadResult{
		Data: append([]byte(nil), entry.data...),
		Size: size,
		Sum:  sha256.Sum256(entry.data),
	}, nil
}

func TestMarkdownPreviewImagesRemoteBackend(t *testing.T) {
	const root = "/remote-only/alice/repo"
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewGray(image.Rect(0, 0, 5, 4))); err != nil {
		t.Fatal(err)
	}
	backend := &fakePreviewBackend{
		files: map[string]remoteImageEntry{
			root + "/docs":               {isDir: true},
			root + "/docs/img/photo.png": {data: pngBuf.Bytes()},
			root + "/assets/logo.svg":    {data: []byte(`<svg viewBox="0 0 3 2"><rect width="3" height="2"/></svg>`)},
			root + "/docs/large.png":     {size: previewImageBytes + 1},
		},
	}

	ws, err := workspace.OpenRemote("ssh://dev"+root, root, fsutil.POSIXStyle(), backend, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	loader := NewPreviewImages(t.Context(), ws, root+"/docs/README.md", func([]byte) (SVGPreview, error) {
		return SVGPreview{
			Width: 3, Height: 2,
			Rasterize: func(w, h int) image.Image {
				return image.NewGray(image.Rect(0, 0, w, h))
			},
		}, nil
	})

	var gotPNG image.Rectangle
	if err := loader.Load("./img/photo.png", func(img image.Image) { gotPNG = img.Bounds() }); err != nil {
		t.Fatalf("remote PNG load: %v", err)
	}
	if gotPNG.Dx() != 5 || gotPNG.Dy() != 4 {
		t.Fatalf("remote PNG bounds = %v, want 5x4", gotPNG)
	}
	if backend.lastMaxSize != previewImageBytes {
		t.Fatalf("ReadFile MaxSize = %d, want %d", backend.lastMaxSize, previewImageBytes)
	}

	var gotSVG image.Point
	if err := loader.Load("../assets/logo.svg", func(img image.Image) { gotSVG = img.Bounds().Size() }); err != nil {
		t.Fatalf("remote SVG load: %v", err)
	}
	if gotSVG != image.Pt(3, 2) {
		t.Fatalf("remote SVG size = %v, want 3x2", gotSVG)
	}

	for _, tc := range []struct {
		src  string
		want error
	}{
		{"large.png", ErrPreviewImageLimit},
		{".", fsutil.ErrNotRegular},
		{"../../etc/secret.png", workspace.ErrOutsideWorkspace},
		{"/etc/secret.png", workspace.ErrOutsideWorkspace},
		{"https://example.test/image.png", ErrPreviewImageLocal},
	} {
		if err := loader.Load(tc.src, func(image.Image) { t.Fatalf("invalid source %q reached preview", tc.src) }); !errors.Is(err, tc.want) {
			t.Errorf("remote load %q = %v, want %v", tc.src, err, tc.want)
		}
	}
}
