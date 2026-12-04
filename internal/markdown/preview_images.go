package markdown

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"strings"
	"sync"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
	"golang.org/x/text/encoding/charmap"

	"github.com/Licoy/huncrow/internal/workspace"
)

const (
	previewImageBytes  = 8 << 20
	previewTotalBytes  = 32 << 20
	previewImagePixels = 4 << 20
	previewTotalPixels = 16 << 20
	previewImageSide   = 4096
	previewImageCount  = 24
	previewSVGDepth    = 32
	previewSVGElements = 8192
	previewSVGBlocks   = 512
)

var (
	ErrPreviewImageLimit = errors.New("markdown: image preview resource limit reached")
	ErrPreviewImageLocal = errors.New("markdown: image must be a local workspace file")
	previewQueue         = make(chan struct{}, 2*previewImageCount)
	previewWorkers       = make(chan struct{}, 2)
)

// SVGPreview is a parsed SVG that can be rasterized after admission to the
// pixel budget. Rasterize must produce a bitmap of the requested size.
type SVGPreview struct {
	Width, Height float32
	Rasterize     func(width, height int) image.Image
}

// PreviewImages is a concurrent-safe image loader for one preview's cache.
type PreviewImages struct {
	ctx      context.Context
	ws       *workspace.Workspace
	document string
	parseSVG func([]byte) (SVGPreview, error)
	mu       sync.Mutex
	requests int
	bytes    int
	pixels   int
}

// NewPreviewImages accepts a concurrent-safe SVG parser from the UI layer.
func NewPreviewImages(ctx context.Context, ws *workspace.Workspace, document string, parseSVG func([]byte) (SVGPreview, error)) *PreviewImages {
	return &PreviewImages{ctx: ctx, ws: ws, document: document, parseSVG: parseSVG}
}

// Load admits bounded work and decodes one image. The standard GIF decoder
// reads only the first frame.
func (p *PreviewImages) Load(source string, use func(image.Image)) error {
	kind, path := ResolveAsset(p.document, source)
	if p.ws == nil || kind != AssetLocal || path == "" {
		return ErrPreviewImageLocal
	}
	if err := p.reserve(1, 0, 0); err != nil {
		return err
	}
	select {
	case previewQueue <- struct{}{}:
		defer func() { <-previewQueue }()
	default:
		return ErrPreviewImageLimit
	}
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case previewWorkers <- struct{}{}:
		defer func() { <-previewWorkers }()
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	data, err := readPreviewImage(p.ctx, p.ws, path)
	if err != nil {
		return err
	}
	if err := p.reserve(0, len(data), 0); err != nil {
		return err
	}
	img, err := p.decode(path, data)
	if err != nil {
		return err
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	use(img)
	return nil
}

func (p *PreviewImages) decode(path string, data []byte) (image.Image, error) {
	if strings.EqualFold(p.ws.Style().Ext(path), ".svg") {
		if p.parseSVG == nil {
			return nil, errors.New("markdown: no SVG preview parser")
		}
		if err := checkPreviewSVG(data); err != nil {
			return nil, err
		}
		svg, err := p.parseSVG(data)
		if err != nil {
			return nil, err
		}
		w, h, err := p.reservePixels(float64(svg.Width), float64(svg.Height))
		if err != nil {
			return nil, err
		}
		if err := p.ctx.Err(); err != nil {
			return nil, err
		}
		return svg.Rasterize(w, h), nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if _, _, err := p.reservePixels(float64(config.Width), float64(config.Height)); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

func (p *PreviewImages) reservePixels(width, height float64) (int, int, error) {
	if !(width > 0 && width <= previewImageSide && height > 0 && height <= previewImageSide) {
		return 0, 0, ErrPreviewImageLimit
	}
	w, h := int(math.Ceil(width)), int(math.Ceil(height))
	if w*h > previewImagePixels {
		return 0, 0, ErrPreviewImageLimit
	}
	return w, h, p.reserve(0, 0, w*h)
}

// MyGo v0.10.0 only resolves in-document references. Bound XML and stylesheet
// complexity before parsing; nested drawing groups can require full-size layers.
func checkPreviewSVG(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.CharsetReader = previewSVGCharset
	depth, elements, styleDepth, blocks := 0, 0, 0, 0
	for {
		token, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch node := token.(type) {
		case xml.StartElement:
			depth++
			elements++
			if depth > previewSVGDepth || elements > previewSVGElements {
				return ErrPreviewImageLimit
			}
			if styleDepth == 0 && node.Name.Local == "style" {
				styleDepth = depth
			}
		case xml.EndElement:
			if styleDepth == depth {
				styleDepth = 0
			}
			depth--
		case xml.CharData:
			if styleDepth > 0 {
				blocks += bytes.Count(node, []byte("{"))
				if blocks > previewSVGBlocks {
					return ErrPreviewImageLimit
				}
			}
		}
	}
}

func previewSVGCharset(label string, r io.Reader) (io.Reader, error) {
	// Match MyGo v0.10.0's handling of legacy SVG XML declarations.
	switch strings.ToLower(label) {
	case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
		return charmap.ISO8859_1.NewDecoder().Reader(r), nil
	default:
		return r, nil
	}
}

func (p *PreviewImages) reserve(requests, bytes, pixels int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.requests+requests > previewImageCount || p.bytes+bytes > previewTotalBytes ||
		p.pixels+pixels > previewTotalPixels {
		return ErrPreviewImageLimit
	}
	p.requests += requests
	p.bytes += bytes
	p.pixels += pixels
	return nil
}

func readPreviewImage(ctx context.Context, ws *workspace.Workspace, path string) ([]byte, error) {
	res, err := ws.ReadFile(ctx, path, workspace.ReadFileOptions{MaxSize: previewImageBytes})
	if err != nil {
		return nil, err
	}
	if res.TooLarge {
		return nil, ErrPreviewImageLimit
	}
	return res.Data, nil
}
