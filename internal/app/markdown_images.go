package app

import (
	"container/list"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const (
	mdImageMemBudget  = 96 << 20 // 96 MiB decoded bitmap cache per window
	mdImageDiskLimit  = 128 << 20
	mdImageMaxEntries = 512
	// mdSVGRasterScale rasterizes SVG images at 2 pixels per DIP so badges
	// and diagrams stay sharp on high-DPI displays (#104).
	mdSVGRasterScale = 2
)

type mdImageState uint8

const (
	mdImageLoading mdImageState = iota
	mdImageReady
	mdImageBlocked
	mdImageFailed
)

type mdImageKey struct {
	ws      *workspace.Workspace // nil for remote/data URIs
	source  string               // resolved local path or canonical remote/data URI
	isLocal bool
}

type mdImageEntry struct {
	key     mdImageKey
	state   mdImageState
	src     ui.ImageSource
	w, h    int // display size in DIPs
	bytes   int64
	err     error
	isSVG   bool
	svgDark bool
	done    chan struct{}
	elem    *list.Element
}

type mdImageSnapshot struct {
	state mdImageState
	src   ui.ImageSource
	w, h  int // display size in DIPs
	err   error
}

// markdownImageStore is a window-scoped concurrent-safe image cache shared by
// native MyGo Markdown images (![]()) and custom HTML / linked-badge renderers.
// It deduplicates in-flight downloads, tracks loading/blocked/failed states,
// reuses proxy-aware HTTP connections, and evicts decoded bitmaps by memory LRU.
type markdownImageStore struct {
	mu       sync.Mutex
	entries  map[mdImageKey]*mdImageEntry
	lru      list.List
	held     int64
	disk     *mdpkg.RemoteImageDiskCache
	diskInit bool

	clientMu   sync.Mutex
	httpClient *http.Client
	clientRev  uint64
	hasProxy   bool
}

func markdownRemotePolicy(setting string) mdpkg.RemoteImagePolicy {
	switch setting {
	case settings.MarkdownRemoteImagesOff:
		return mdpkg.RemoteImagesOff
	case settings.MarkdownRemoteImagesHTTPS:
		return mdpkg.RemoteImagesHTTPS
	default:
		return mdpkg.RemoteImagesAll
	}
}

func (s *markdownImageStore) diskCache(stateDir string) *mdpkg.RemoteImageDiskCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.diskInit {
		s.diskInit = true
		if stateDir != "" {
			s.disk = mdpkg.NewRemoteImageDiskCache(filepath.Join(stateDir, "markdown-images"), mdImageDiskLimit)
		}
	}
	return s.disk
}

func (s *markdownImageStore) httpClientFor(ctx context.Context, proxySvc *netproxy.Service) (*http.Client, error) {
	if proxySvc == nil {
		return nil, nil
	}
	snap := proxySvc.Current()
	s.clientMu.Lock()
	if s.hasProxy && s.httpClient != nil && s.clientRev == snap.Revision {
		client := s.httpClient
		s.clientMu.Unlock()
		return client, nil
	}
	s.clientMu.Unlock()

	client, err := snap.Client(ctx, &http.Client{Timeout: 15 * time.Second})
	if err != nil {
		return nil, err
	}

	s.clientMu.Lock()
	if s.hasProxy && s.httpClient != nil && s.clientRev == snap.Revision {
		existing := s.httpClient
		s.clientMu.Unlock()
		client.CloseIdleConnections()
		return existing, nil
	}
	old := s.httpClient
	s.httpClient = client
	s.clientRev = snap.Revision
	s.hasProxy = true
	s.clientMu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
	return client, nil
}

func (s *markdownImageStore) closeIdleClient() {
	s.clientMu.Lock()
	old := s.httpClient
	s.httpClient = nil
	s.hasProxy = false
	s.clientMu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
}

func (s *markdownImageStore) resolveKey(ws *workspace.Workspace, docPath, rawSource string) (mdImageKey, mdpkg.AssetKind, string) {
	trimmed := strings.TrimSpace(rawSource)
	if trimmed == "" {
		return mdImageKey{}, mdpkg.AssetLocal, ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") {
		return mdImageKey{source: trimmed, isLocal: false}, mdpkg.AssetRemote, trimmed
	}
	kind, resolved := mdpkg.ResolveAsset(docPath, trimmed)
	if kind == mdpkg.AssetLocal {
		return mdImageKey{ws: ws, source: resolved, isLocal: true}, kind, trimmed
	}
	return mdImageKey{source: resolved, isLocal: false}, kind, trimmed
}

func (s *markdownImageStore) newLoader(ctx context.Context, w *Workbench, ws *workspace.Workspace, docPath string, p *theme.Palette, svgHit *bool) *mdpkg.PreviewImages {
	if ctx == nil {
		ctx = context.Background()
	}
	parseSVG := markdownSVGParser(p)
	wrappedSVG := func(data []byte) (mdpkg.SVGPreview, error) {
		if svgHit != nil {
			*svgHit = true
		}
		return parseSVG(data)
	}
	var clientFn func(context.Context) (*http.Client, error)
	if w.opts.Proxy != nil {
		proxySvc := w.opts.Proxy
		clientFn = func(reqCtx context.Context) (*http.Client, error) {
			return s.httpClientFor(reqCtx, proxySvc)
		}
	}
	return mdpkg.NewPreviewImagesWithOptions(ctx, ws, docPath, mdpkg.PreviewImageOptions{
		ParseSVG:     wrappedSVG,
		SVGScale:     mdSVGRasterScale,
		RemotePolicy: markdownRemotePolicy(w.set.MarkdownRemoteImages),
		HTTPClient:   clientFn,
		DiskCache:    s.diskCache(w.stateDir()),
	})
}

func classifyImageLoadErr(err error) mdImageState {
	if err == nil {
		return mdImageReady
	}
	if errors.Is(err, mdpkg.ErrPreviewImageLocal) || errors.Is(err, mdpkg.ErrPreviewImageHTTPSOnly) {
		return mdImageBlocked
	}
	return mdImageFailed
}

// request returns the cached state for rawSource and starts an asynchronous
// background load when absent. notify is invoked once the load settles.
func (s *markdownImageStore) request(
	w *Workbench,
	ws *workspace.Workspace,
	docPath string,
	p *theme.Palette,
	rawSource string,
	notify func(),
) (mdImageSnapshot, mdImageKey) {
	key, _, trimmed := s.resolveKey(ws, docPath, rawSource)
	if trimmed == "" {
		return mdImageSnapshot{state: mdImageFailed, err: mdpkg.ErrPreviewImageLocal}, key
	}

	s.mu.Lock()
	if s.entries == nil {
		s.entries = make(map[mdImageKey]*mdImageEntry)
	}
	if e := s.entries[key]; e != nil {
		// Re-rasterize SVGs if dark/light appearance changed.
		if e.state == mdImageReady && e.isSVG && e.svgDark != p.Dark {
			s.removeLocked(e)
		} else {
			if e.elem != nil {
				s.lru.MoveToFront(e.elem)
			}
			snap := mdImageSnapshot{state: e.state, src: e.src, w: e.w, h: e.h, err: e.err}
			s.mu.Unlock()
			return snap, key
		}
	}

	entry := &mdImageEntry{
		key:   key,
		state: mdImageLoading,
		done:  make(chan struct{}),
	}
	entry.elem = s.lru.PushFront(entry)
	s.entries[key] = entry
	s.mu.Unlock()

	ctx := w.markdownImageContext(ws, key.isLocal)
	var svgUsed bool
	loader := s.newLoader(ctx, w, ws, docPath, p, &svgUsed)
	dark := p.Dark

	go func() {
		var (
			bitmap ui.ImageSource
			bw, bh int // bitmap pixels
			dw, dh int // display DIPs
		)
		err := loader.LoadSized(trimmed, func(img mdpkg.PreviewImage) {
			if img.Image != nil {
				b := img.Image.Bounds()
				bw, bh = b.Dx(), b.Dy()
				dw, dh = img.Width, img.Height
				bitmap = ui.NewBitmap(img.Image)
			}
		})

		s.mu.Lock()
		// Ignore stale result if entry was invalidated or retried while in-flight.
		if s.entries[key] == entry {
			if err != nil || bitmap == nil {
				if err == nil {
					err = errors.New("markdown: empty decoded image")
				}
				entry.state = classifyImageLoadErr(err)
				entry.err = err
			} else {
				entry.state = mdImageReady
				entry.src = bitmap
				entry.w, entry.h = dw, dh
				entry.bytes = int64(bw) * int64(bh) * 4
				entry.isSVG = svgUsed
				entry.svgDark = dark
				s.held += entry.bytes
				s.evictLocked(entry)
			}
		}
		close(entry.done)
		s.mu.Unlock()

		if notify != nil {
			notify()
		}
	}()

	return mdImageSnapshot{state: mdImageLoading}, key
}

// loadSync loads rawSource synchronously (reusing the shared cache and
// deduplicating concurrent requests) for MyGo's Options.LoadImage callback.
// It is a fallback: renderMarkdownCustomBlock builds every paragraph holding
// an image, at its DIP size, before MyGo's own image paragraphs could.
func (s *markdownImageStore) loadSync(
	w *Workbench,
	ws *workspace.Workspace,
	docPath string,
	p *theme.Palette,
	rawSource string,
) (ui.ImageSource, error) {
	snap, key := s.request(w, ws, docPath, p, rawSource, nil)
	if snap.state == mdImageReady {
		return snap.src, nil
	}
	if snap.state != mdImageLoading {
		return nil, snap.err
	}
	s.mu.Lock()
	entry := s.entries[key]
	s.mu.Unlock()
	if entry == nil {
		return nil, mdpkg.ErrPreviewImageLocal
	}
	ctx := w.markdownImageContext(ws, key.isLocal)
	select {
	case <-entry.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.state == mdImageReady {
		return entry.src, nil
	}
	if entry.err != nil {
		return nil, entry.err
	}
	return nil, mdpkg.ErrPreviewImageLocal
}

// retry drops a cached entry so the next frame re-fetches it.
func (s *markdownImageStore) retry(key mdImageKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[key]; e != nil {
		s.removeLocked(e)
	}
}

// invalidateRemote clears remote entries matching onlyFailed (all remote entries
// when onlyFailed is false) and resets the cached proxy client.
func (s *markdownImageStore) invalidateRemote(onlyFailed bool) {
	s.closeIdleClient()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.key.isLocal {
			continue
		}
		if onlyFailed && e.state != mdImageFailed && e.state != mdImageBlocked {
			continue
		}
		s.removeLocked(e)
	}
}

// invalidateWorkspace drops cached local entries belonging to ws.
func (s *markdownImageStore) invalidateWorkspace(ws *workspace.Workspace) {
	if ws == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.key.isLocal && e.key.ws == ws {
			s.removeLocked(e)
		}
	}
}

func (s *markdownImageStore) removeLocked(e *mdImageEntry) {
	if e == nil {
		return
	}
	if cur := s.entries[e.key]; cur == e {
		delete(s.entries, e.key)
	}
	if e.elem != nil {
		s.lru.Remove(e.elem)
		e.elem = nil
	}
	s.held -= e.bytes
	if s.held < 0 {
		s.held = 0
	}
	e.bytes = 0
}

func (s *markdownImageStore) evictLocked(keep *mdImageEntry) {
	for (s.held > mdImageMemBudget || len(s.entries) > mdImageMaxEntries) && s.lru.Len() > 0 {
		back := s.lru.Back()
		if back == nil {
			return
		}
		victim := back.Value.(*mdImageEntry)
		if victim == keep {
			return
		}
		if victim.state == mdImageLoading {
			s.lru.MoveToFront(back)
			// Avoid infinite loop if every entry is still loading.
			if s.lru.Back().Value.(*mdImageEntry) == victim {
				return
			}
			continue
		}
		s.removeLocked(victim)
	}
}

func (w *Workbench) markdownImageContext(ws *workspace.Workspace, isLocal bool) context.Context {
	if isLocal && ws != nil && w.ws == ws && w.wsCtx != nil {
		return w.wsCtx
	}
	if w.ctx != nil {
		return w.ctx
	}
	return context.Background()
}

func (w *Workbench) onMarkdownImagePolicyChanged() {
	w.mdImages.invalidateRemote(false)
	w.mdImageVer++
	if w.win != nil {
		w.win.Invalidate()
	}
}

func (w *Workbench) onMarkdownImageProxyChanged() {
	w.mdImages.invalidateRemote(true)
	w.mdImageVer++
	if w.win != nil {
		w.win.Invalidate()
	}
}

func markdownImageErrorMessage(err error) string {
	if err == nil {
		return locales.MarkdownImageLoadFailed()
	}
	switch {
	case errors.Is(err, mdpkg.ErrPreviewImageHTTPSOnly):
		return locales.MarkdownImageHTTPSOnly()
	case errors.Is(err, mdpkg.ErrPreviewImageLocal):
		return locales.MarkdownImageBlocked()
	case errors.Is(err, mdpkg.ErrPreviewImageLimit):
		return locales.MarkdownImageTooLarge()
	}
	var httpErr *mdpkg.PreviewImageHTTPError
	if errors.As(err, &httpErr) {
		return locales.MarkdownImageHTTPFailed(httpErr.StatusCode)
	}
	return locales.MarkdownImageLoadFailed()
}
