package markdown

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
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

	richPreviewImageCount   = 128
	richPreviewTotalBytes   = 128 << 20
	richPreviewTotalPixels  = 64 << 20
	richPreviewDecodeSide   = 8192
	richPreviewDecodePixels = 32 << 20
	richPreviewDisplaySide  = 2048
	remoteImageTimeout      = 15 * time.Second
	remoteImageMaxRedirects = 10
	remoteImageUserAgent    = "Huncrow/1.0"
)

// RemoteImagePolicy controls whether remote HTTP(S) Markdown preview images are allowed.
type RemoteImagePolicy uint8

const (
	// RemoteImagesOff allows only local workspace files (and inline data:image URIs).
	RemoteImagesOff RemoteImagePolicy = iota
	// RemoteImagesHTTPS allows local files and HTTPS remote images.
	RemoteImagesHTTPS
	// RemoteImagesAll allows local files as well as HTTP and HTTPS remote images.
	RemoteImagesAll
)

var (
	ErrPreviewImageLimit     = errors.New("markdown: image preview resource limit reached")
	ErrPreviewImageLocal     = errors.New("markdown: image must be a local workspace file")
	ErrPreviewImageHTTPSOnly = errors.New("markdown: remote image requires HTTPS")
	previewQueue             = make(chan struct{}, 2*richPreviewImageCount)
	previewWorkers           = make(chan struct{}, 2)
	previewRemoteWorkers     = make(chan struct{}, 6)
)

// PreviewImageHTTPError reports an unsuccessful HTTP status when fetching a remote image.
type PreviewImageHTTPError struct {
	StatusCode int
}

func (e *PreviewImageHTTPError) Error() string {
	return fmt.Sprintf("markdown: remote image HTTP %d", e.StatusCode)
}

// SVGPreview is a parsed SVG that can be rasterized after admission to the
// pixel budget. Rasterize must produce a bitmap of the requested size.
type SVGPreview struct {
	Width, Height float32
	Rasterize     func(width, height int) image.Image
}

// PreviewImageOptions configures a PreviewImages loader.
type PreviewImageOptions struct {
	ParseSVG         func([]byte) (SVGPreview, error)
	RemotePolicy     RemoteImagePolicy
	HTTPClient       func(context.Context) (*http.Client, error)
	DiskCache        *RemoteImageDiskCache
	Timeout          time.Duration
	MaxImages        int
	MaxBytesPerImage int
	MaxTotalBytes    int
	MaxDecodeSide    int
	MaxDecodePixels  int
	MaxDisplaySide   int
	MaxTotalPixels   int
}

// PreviewImages is a concurrent-safe image loader for one preview's cache.
type PreviewImages struct {
	ctx             context.Context
	ws              *workspace.Workspace
	document        string
	parseSVG        func([]byte) (SVGPreview, error)
	remotePolicy    RemoteImagePolicy
	httpClient      func(context.Context) (*http.Client, error)
	diskCache       *RemoteImageDiskCache
	timeout         time.Duration
	maxImages       int
	maxImageBytes   int
	maxTotalBytes   int
	maxDecodeSide   int
	maxDecodePixels int
	maxDisplaySide  int
	maxTotalPixels  int

	mu       sync.Mutex
	requests int
	bytes    int
	pixels   int
}

// NewPreviewImages accepts a concurrent-safe SVG parser from the UI layer and
// creates a local-only image loader with strict legacy budgets.
func NewPreviewImages(ctx context.Context, ws *workspace.Workspace, document string, parseSVG func([]byte) (SVGPreview, error)) *PreviewImages {
	if ctx == nil {
		ctx = context.Background()
	}
	return &PreviewImages{
		ctx:             ctx,
		ws:              ws,
		document:        document,
		parseSVG:        parseSVG,
		remotePolicy:    RemoteImagesOff,
		timeout:         remoteImageTimeout,
		maxImages:       previewImageCount,
		maxImageBytes:   previewImageBytes,
		maxTotalBytes:   previewTotalBytes,
		maxDecodeSide:   previewImageSide,
		maxDecodePixels: previewImagePixels,
		maxDisplaySide:  0,
		maxTotalPixels:  previewTotalPixels,
	}
}

// NewPreviewImagesWithOptions creates an image loader with configurable remote
// policy, proxy HTTP client, disk cache, and high-DPI downsampling budgets.
func NewPreviewImagesWithOptions(ctx context.Context, ws *workspace.Workspace, document string, opts PreviewImageOptions) *PreviewImages {
	if ctx == nil {
		ctx = context.Background()
	}
	p := &PreviewImages{
		ctx:             ctx,
		ws:              ws,
		document:        document,
		parseSVG:        opts.ParseSVG,
		remotePolicy:    opts.RemotePolicy,
		httpClient:      opts.HTTPClient,
		diskCache:       opts.DiskCache,
		timeout:         opts.Timeout,
		maxImages:       opts.MaxImages,
		maxImageBytes:   opts.MaxBytesPerImage,
		maxTotalBytes:   opts.MaxTotalBytes,
		maxDecodeSide:   opts.MaxDecodeSide,
		maxDecodePixels: opts.MaxDecodePixels,
		maxDisplaySide:  opts.MaxDisplaySide,
		maxTotalPixels:  opts.MaxTotalPixels,
	}
	if p.timeout <= 0 {
		p.timeout = remoteImageTimeout
	}
	if p.maxImages <= 0 {
		p.maxImages = richPreviewImageCount
	}
	if p.maxImageBytes <= 0 {
		p.maxImageBytes = previewImageBytes
	}
	if p.maxTotalBytes <= 0 {
		p.maxTotalBytes = richPreviewTotalBytes
	}
	if p.maxDecodeSide <= 0 {
		p.maxDecodeSide = richPreviewDecodeSide
	}
	if p.maxDecodePixels <= 0 {
		p.maxDecodePixels = richPreviewDecodePixels
	}
	if p.maxDisplaySide < 0 {
		p.maxDisplaySide = 0
	} else if opts.MaxDisplaySide == 0 {
		p.maxDisplaySide = richPreviewDisplaySide
	}
	if p.maxTotalPixels <= 0 {
		p.maxTotalPixels = richPreviewTotalPixels
	}
	return p
}

// Load admits bounded work and decodes one image (local workspace file, inline
// data:image URI, or remote HTTP(S) image according to RemotePolicy).
// The standard GIF decoder reads only the first frame.
func (p *PreviewImages) Load(source string, use func(image.Image)) error {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return ErrPreviewImageLocal
	}
	if isDataImageURI(trimmed) {
		return p.loadDataURI(trimmed, use)
	}
	kind, target := ResolveAsset(p.document, trimmed)
	switch kind {
	case AssetLocal:
		return p.loadLocal(target, use)
	case AssetRemote:
		return p.loadRemote(target, use)
	default:
		return ErrPreviewImageLocal
	}
}

func (p *PreviewImages) loadLocal(path string, use func(image.Image)) error {
	if p.ws == nil || path == "" {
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
	data, err := readPreviewImage(p.ctx, p.ws, path, p.maxImageBytes)
	if err != nil {
		return err
	}
	if err := p.reserve(0, len(data), 0); err != nil {
		return err
	}
	ext := p.ws.Style().Ext(path)
	img, err := p.decode(ext, "", data)
	if err != nil {
		return err
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	use(img)
	return nil
}

func (p *PreviewImages) loadDataURI(raw string, use func(image.Image)) error {
	mimeType, data, err := decodeDataImageURI(raw, p.maxImageBytes)
	if err != nil {
		return err
	}
	if err := p.reserve(1, len(data), 0); err != nil {
		return err
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	img, err := p.decode("", mimeType, data)
	if err != nil {
		return err
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	use(img)
	return nil
}

func (p *PreviewImages) loadRemote(rawURL string, use func(image.Image)) error {
	parsed, err := p.validateRemoteURL(rawURL)
	if err != nil {
		return err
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
	case previewRemoteWorkers <- struct{}{}:
		defer func() { <-previewRemoteWorkers }()
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}

	canonical := parsed.String()
	data, contentType, storeFn, fromCache, err := p.fetchRemoteBytes(canonical)
	if err != nil {
		return err
	}
	if err := p.reserve(0, len(data), 0); err != nil {
		return err
	}
	img, err := p.decode(parsed.Path, contentType, data)
	if err != nil && fromCache && p.diskCache != nil {
		// Corrupted disk cache entry: evict and retry once from network.
		p.diskCache.remove(canonical)
		data, contentType, storeFn, _, err = p.fetchRemoteBytes(canonical)
		if err != nil {
			return err
		}
		img, err = p.decode(parsed.Path, contentType, data)
	}
	if err != nil {
		return err
	}
	if storeFn != nil {
		storeFn()
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	use(img)
	return nil
}

func (p *PreviewImages) validateRemoteURL(rawURL string) (*url.URL, error) {
	if p.remotePolicy == RemoteImagesOff {
		return nil, ErrPreviewImageLocal
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return nil, ErrPreviewImageLocal
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
	case "http":
		if p.remotePolicy == RemoteImagesHTTPS {
			return nil, ErrPreviewImageHTTPSOnly
		}
	default:
		return nil, ErrPreviewImageLocal
	}
	parsed.Scheme = scheme
	return parsed, nil
}

func (p *PreviewImages) fetchRemoteBytes(canonical string) (data []byte, contentType string, storeFn func(), fromCache bool, err error) {
	var cached diskCacheEntry
	var hasCache bool
	if p.diskCache != nil {
		cached, hasCache = p.diskCache.get(canonical, int64(p.maxImageBytes))
		if hasCache && cached.Fresh {
			return cached.Data, cached.ContentType, nil, true, nil
		}
	}

	reqCtx, cancel := context.WithTimeout(p.ctx, p.timeout)
	defer cancel()

	client, err := p.buildHTTPClient(reqCtx)
	if err != nil {
		if hasCache {
			return cached.Data, cached.ContentType, nil, true, nil
		}
		return nil, "", nil, false, err
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, canonical, nil)
	if err != nil {
		return nil, "", nil, false, err
	}
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/gif,image/svg+xml,image/*;q=0.8")
	req.Header.Set("User-Agent", remoteImageUserAgent)
	if hasCache {
		if cached.ETag != "" {
			req.Header.Set("If-None-Match", cached.ETag)
		}
		if cached.LastMod != "" {
			req.Header.Set("If-Modified-Since", cached.LastMod)
		}
	}

	res, err := client.Do(req)
	if err != nil {
		if hasCache && p.ctx.Err() == nil {
			return cached.Data, cached.ContentType, nil, true, nil
		}
		return nil, "", nil, false, err
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusNotModified && hasCache {
		if p.diskCache != nil {
			p.diskCache.refreshMeta(canonical, cached, res)
		}
		return cached.Data, cached.ContentType, nil, true, nil
	}
	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		if hasCache && res.StatusCode >= http.StatusInternalServerError {
			return cached.Data, cached.ContentType, nil, true, nil
		}
		return nil, "", nil, false, &PreviewImageHTTPError{StatusCode: res.StatusCode}
	}

	if res.ContentLength > int64(p.maxImageBytes) {
		return nil, "", nil, false, ErrPreviewImageLimit
	}
	payload, err := io.ReadAll(io.LimitReader(res.Body, int64(p.maxImageBytes)+1))
	if err != nil {
		if hasCache && p.ctx.Err() == nil {
			return cached.Data, cached.ContentType, nil, true, nil
		}
		return nil, "", nil, false, err
	}
	if len(payload) > p.maxImageBytes {
		return nil, "", nil, false, ErrPreviewImageLimit
	}

	ct := strings.TrimSpace(res.Header.Get("Content-Type"))
	if p.diskCache != nil && !responseNoStore(res) {
		respCopy := &http.Response{Header: res.Header.Clone()}
		storeFn = func() {
			p.diskCache.put(canonical, payload, respCopy)
		}
	}
	return payload, ct, storeFn, false, nil
}

func (p *PreviewImages) buildHTTPClient(ctx context.Context) (*http.Client, error) {
	base := &http.Client{Timeout: p.timeout}
	var client *http.Client
	if p.httpClient != nil {
		var err error
		client, err = p.httpClient(ctx)
		if err != nil {
			return nil, err
		}
	}
	if client == nil {
		client = base
	} else {
		cloned := *client
		if cloned.Timeout <= 0 || cloned.Timeout > p.timeout {
			cloned.Timeout = p.timeout
		}
		client = &cloned
	}
	client.Jar = nil
	prevCheck := client.CheckRedirect
	policy := p.remotePolicy
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= remoteImageMaxRedirects {
			return fmt.Errorf("markdown: remote image exceeded %d redirects", remoteImageMaxRedirects)
		}
		if req.URL == nil || req.URL.Host == "" {
			return ErrPreviewImageLocal
		}
		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "https" && scheme != "http" {
			return ErrPreviewImageLocal
		}
		if policy == RemoteImagesHTTPS && scheme != "https" {
			return ErrPreviewImageHTTPSOnly
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		return nil
	}
	return client, nil
}

func (p *PreviewImages) decode(pathHint, contentType string, data []byte) (img image.Image, err error) {
	defer func() {
		if r := recover(); r != nil {
			img = nil
			err = fmt.Errorf("markdown: image decode panic: %v", r)
		}
	}()
	if isSVGPayload(pathHint, contentType, data) {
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
		w, h, err := p.reserveSVGPixels(float64(svg.Width), float64(svg.Height))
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
	if err := p.checkDecodeBounds(config.Width, config.Height); err != nil {
		return nil, err
	}
	outW, outH := scaledDimensions(config.Width, config.Height, p.maxDisplaySide)
	if err := p.reserve(0, 0, outW*outH); err != nil {
		return nil, err
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if outW < config.Width || outH < config.Height {
		return downsampleImage(decoded, outW, outH), nil
	}
	return decoded, nil
}

func (p *PreviewImages) checkDecodeBounds(width, height int) error {
	if width <= 0 || height <= 0 || width > p.maxDecodeSide || height > p.maxDecodeSide {
		return ErrPreviewImageLimit
	}
	if int64(width)*int64(height) > int64(p.maxDecodePixels) {
		return ErrPreviewImageLimit
	}
	return nil
}

func (p *PreviewImages) reserveSVGPixels(width, height float64) (int, int, error) {
	if !(width > 0 && width <= previewImageSide && height > 0 && height <= previewImageSide) {
		return 0, 0, ErrPreviewImageLimit
	}
	w, h := int(math.Ceil(width)), int(math.Ceil(height))
	if w*h > previewImagePixels {
		return 0, 0, ErrPreviewImageLimit
	}
	return w, h, p.reserve(0, 0, w*h)
}

func scaledDimensions(w, h, maxSide int) (int, int) {
	if maxSide <= 0 || (w <= maxSide && h <= maxSide) {
		return w, h
	}
	if w >= h {
		nh := max(1, int(math.Round(float64(h)*float64(maxSide)/float64(w))))
		return maxSide, nh
	}
	nw := max(1, int(math.Round(float64(w)*float64(maxSide)/float64(h))))
	return nw, maxSide
}

func downsampleImage(src image.Image, dstW, dstH int) image.Image {
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func isSVGPayload(pathHint, contentType string, data []byte) bool {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(pathHint)), ".svg") {
		return true
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if mediaType, _, ok := strings.Cut(ct, ";"); ok {
		ct = strings.TrimSpace(mediaType)
	}
	if ct == "image/svg+xml" {
		return true
	}
	// Sniff leading bytes (ignoring UTF-8 BOM and whitespace) for extensionless URLs.
	head := data[:min(len(data), 4096)]
	head = bytes.TrimPrefix(head, []byte{0xEF, 0xBB, 0xBF})
	head = bytes.TrimLeft(head, " \t\r\n")
	if len(head) < 4 || head[0] != '<' {
		return false
	}
	lower := bytes.ToLower(head)
	if bytes.HasPrefix(lower, []byte("<svg")) {
		return true
	}
	if bytes.HasPrefix(lower, []byte("<?xml")) || bytes.HasPrefix(lower, []byte("<!doctype svg")) || bytes.HasPrefix(lower, []byte("<!--")) {
		return bytes.Contains(lower, []byte("<svg"))
	}
	return false
}

func isDataImageURI(raw string) bool {
	if len(raw) < len("data:image/") {
		return false
	}
	return strings.HasPrefix(strings.ToLower(raw[:len("data:image/")]), "data:image/")
}

func decodeDataImageURI(raw string, maxBytes int) (string, []byte, error) {
	rest := raw[len("data:"):]
	header, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return "", nil, ErrPreviewImageLocal
	}
	parts := strings.Split(header, ";")
	mimeType := strings.ToLower(strings.TrimSpace(parts[0]))
	switch mimeType {
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp", "image/bmp", "image/tiff", "image/svg+xml":
	default:
		return "", nil, ErrPreviewImageLocal
	}
	isBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			isBase64 = true
		}
	}
	if isBase64 {
		// Base64 expands by 4/3; bound encoded input before allocation.
		cleaned := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return -1
			}
			return r
		}, payload)
		if base64.StdEncoding.DecodedLen(len(cleaned)) > maxBytes+4 {
			return "", nil, ErrPreviewImageLimit
		}
		data, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(cleaned)
			if err != nil {
				return "", nil, err
			}
		}
		if len(data) > maxBytes {
			return "", nil, ErrPreviewImageLimit
		}
		return mimeType, data, nil
	}
	if mimeType != "image/svg+xml" {
		return "", nil, ErrPreviewImageLocal
	}
	if len(payload) > maxBytes*3 {
		return "", nil, ErrPreviewImageLimit
	}
	unescaped, err := url.PathUnescape(payload)
	if err != nil {
		unescaped = payload
	}
	if len(unescaped) > maxBytes {
		return "", nil, ErrPreviewImageLimit
	}
	return mimeType, []byte(unescaped), nil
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
	if p.requests+requests > p.maxImages || p.bytes+bytes > p.maxTotalBytes ||
		p.pixels+pixels > p.maxTotalPixels {
		return ErrPreviewImageLimit
	}
	p.requests += requests
	p.bytes += bytes
	p.pixels += pixels
	return nil
}

func readPreviewImage(ctx context.Context, ws *workspace.Workspace, path string, maxSize int) ([]byte, error) {
	res, err := ws.ReadFile(ctx, path, workspace.ReadFileOptions{MaxSize: int64(maxSize)})
	if err != nil {
		return nil, err
	}
	if res.TooLarge {
		return nil, ErrPreviewImageLimit
	}
	return res.Data, nil
}
