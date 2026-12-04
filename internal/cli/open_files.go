package cli

import (
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/remoteuri"
)

// ArgumentOpenFiles tracks expected OnOpenFile callbacks for files in a CLI
// request. It must only be used on the application's main goroutine.
type ArgumentOpenFiles struct {
	counts map[string]int
}

// ArgumentOpenFiles counts the paths MyGo v0.10.0 will redeliver from raw
// arguments. MyGo checks each argument on its own, even when Parse deduplicates
// equivalent paths or strips its --goto suffix.
func (r Request) ArgumentOpenFiles(args []string, wd string, extensions []string) *ArgumentOpenFiles {
	if len(r.Files) == 0 || len(extensions) == 0 {
		return nil
	}
	files := make(map[string]struct{}, len(r.Files))
	for _, f := range r.Files {
		if remoteuri.IsSSH(f.Path) {
			continue
		}
		files[filepath.Clean(f.Path)] = struct{}{}
	}
	if len(files) == 0 {
		return nil
	}
	counts := make(map[string]int)
	for _, path := range args {
		if hasSSHScheme(path) {
			continue
		}
		if u, err := url.Parse(path); err == nil && u.Scheme == "file" {
			path = nativeURIPath(u.Path)
		}
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
		if !slices.Contains(extensions, ext) {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(wd, path)
		}
		path = filepath.Clean(path)
		if _, ok := files[path]; ok {
			counts[path]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	return &ArgumentOpenFiles{counts: counts}
}

// Consume skips one expected callback for path.
func (f *ArgumentOpenFiles) Consume(path string) bool {
	if f == nil {
		return false
	}
	path = filepath.Clean(path)
	switch f.counts[path] {
	case 0:
		return false
	case 1:
		delete(f.counts, path)
	default:
		f.counts[path]--
	}
	return true
}

// Clear forgets any callbacks MyGo did not deliver.
func (f *ArgumentOpenFiles) Clear() { f.counts = nil }
