package markdown

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultDiskCacheLimit = 128 << 20 // 128 MiB
	defaultDiskCacheFresh = 24 * time.Hour
	maxDiskCacheFresh     = 7 * 24 * time.Hour
)

type diskImageMeta struct {
	ContentType  string    `json:"contentType,omitempty"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"lastModified,omitempty"`
	FreshUntil   time.Time `json:"freshUntil"`
}

type diskCacheEntry struct {
	Data        []byte
	ContentType string
	ETag        string
	LastMod     string
	Fresh       bool
}

// RemoteImageDiskCache is a concurrent-safe on-disk cache for downloaded
// Markdown preview images with ETag/Cache-Control validation and bounded size.
type RemoteImageDiskCache struct {
	dir   string
	limit int64
	now   func() time.Time

	mu     sync.Mutex
	pruned bool
}

// NewRemoteImageDiskCache creates a disk cache rooted at dir. When limit <= 0,
// it defaults to 128 MiB. Returns nil when dir is empty.
func NewRemoteImageDiskCache(dir string, limit int64) *RemoteImageDiskCache {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	if limit <= 0 {
		limit = defaultDiskCacheLimit
	}
	return &RemoteImageDiskCache{
		dir:   dir,
		limit: limit,
		now:   time.Now,
	}
}

func (c *RemoteImageDiskCache) paths(rawURL string) (bodyPath, metaPath string) {
	sum := sha256.Sum256([]byte(rawURL))
	name := hex.EncodeToString(sum[:])
	return filepath.Join(c.dir, name+".bin"), filepath.Join(c.dir, name+".json")
}

func (c *RemoteImageDiskCache) get(rawURL string, maxBytes int64) (diskCacheEntry, bool) {
	if c == nil {
		return diskCacheEntry{}, false
	}
	bodyPath, metaPath := c.paths(rawURL)
	info, err := os.Stat(bodyPath)
	if err != nil || info.IsDir() || (maxBytes > 0 && info.Size() > maxBytes) {
		return diskCacheEntry{}, false
	}
	data, err := os.ReadFile(bodyPath)
	if err != nil || len(data) == 0 || (maxBytes > 0 && int64(len(data)) > maxBytes) {
		return diskCacheEntry{}, false
	}
	var meta diskImageMeta
	if rawMeta, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(rawMeta, &meta)
	}
	return diskCacheEntry{
		Data:        data,
		ContentType: meta.ContentType,
		ETag:        meta.ETag,
		LastMod:     meta.LastModified,
		Fresh:       !meta.FreshUntil.IsZero() && c.now().Before(meta.FreshUntil),
	}, true
}

func (c *RemoteImageDiskCache) put(rawURL string, data []byte, res *http.Response) {
	if c == nil || len(data) == 0 || res == nil || responseNoStore(res) {
		return
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	bodyPath, metaPath := c.paths(rawURL)
	tmp, err := os.CreateTemp(c.dir, "img-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmpName, bodyPath)
	}
	if err != nil {
		_ = os.Remove(tmpName)
		return
	}
	meta := c.metaFromResponse(res, "")
	c.writeMeta(metaPath, meta)

	c.mu.Lock()
	shouldPrune := !c.pruned
	c.pruned = true
	c.mu.Unlock()
	if shouldPrune {
		go c.prune()
	}
}

func (c *RemoteImageDiskCache) refreshMeta(rawURL string, prev diskCacheEntry, res *http.Response) {
	if c == nil || res == nil || responseNoStore(res) {
		return
	}
	_, metaPath := c.paths(rawURL)
	meta := c.metaFromResponse(res, prev.ContentType)
	if meta.ETag == "" {
		meta.ETag = prev.ETag
	}
	if meta.LastModified == "" {
		meta.LastModified = prev.LastMod
	}
	c.writeMeta(metaPath, meta)
}

func (c *RemoteImageDiskCache) remove(rawURL string) {
	if c == nil {
		return
	}
	bodyPath, metaPath := c.paths(rawURL)
	_ = os.Remove(bodyPath)
	_ = os.Remove(metaPath)
}

func (c *RemoteImageDiskCache) writeMeta(metaPath string, meta diskImageMeta) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(c.dir, "meta-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	_, err = tmp.Write(raw)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmpName, metaPath)
	}
	if err != nil {
		_ = os.Remove(tmpName)
	}
}

func (c *RemoteImageDiskCache) metaFromResponse(res *http.Response, fallbackCT string) diskImageMeta {
	ct := strings.TrimSpace(res.Header.Get("Content-Type"))
	if ct == "" {
		ct = fallbackCT
	}
	meta := diskImageMeta{
		ContentType:  ct,
		ETag:         strings.TrimSpace(res.Header.Get("ETag")),
		LastModified: strings.TrimSpace(res.Header.Get("Last-Modified")),
	}
	now := c.now()
	fresh := defaultDiskCacheFresh
	found := false
	for part := range strings.SplitSeq(strings.ToLower(res.Header.Get("Cache-Control")), ",") {
		part = strings.TrimSpace(part)
		if part == "no-cache" {
			fresh, found = 0, true
			break
		}
		if v, ok := strings.CutPrefix(part, "max-age="); ok {
			if secs, err := strconv.Atoi(strings.Trim(v, `"`)); err == nil && secs >= 0 {
				fresh, found = time.Duration(secs)*time.Second, true
			}
		}
	}
	if !found {
		if exp, err := http.ParseTime(res.Header.Get("Expires")); err == nil {
			if delta := exp.Sub(now); delta > 0 {
				fresh = delta
			} else {
				fresh = 0
			}
		}
	}
	if fresh > maxDiskCacheFresh {
		fresh = maxDiskCacheFresh
	}
	meta.FreshUntil = now.Add(fresh)
	return meta
}

func responseNoStore(res *http.Response) bool {
	return strings.Contains(strings.ToLower(res.Header.Get("Cache-Control")), "no-store")
}

func (c *RemoteImageDiskCache) prune() {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type diskItem struct {
		path string
		size int64
		mod  time.Time
	}
	var items []diskItem
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		full := filepath.Join(c.dir, name)
		if strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(full)
			continue
		}
		if !strings.HasSuffix(name, ".bin") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.IsDir() {
			continue
		}
		items = append(items, diskItem{path: full, size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}
	if total <= c.limit {
		return
	}
	slices.SortFunc(items, func(a, b diskItem) int { return a.mod.Compare(b.mod) })
	for _, item := range items {
		if total <= c.limit {
			return
		}
		_ = os.Remove(item.path)
		_ = os.Remove(strings.TrimSuffix(item.path, ".bin") + ".json")
		total -= item.size
	}
}
