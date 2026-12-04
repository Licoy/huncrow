package workspace

import (
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// readmeExts ranks the extensions of README files, the most preferred first.
var readmeExts = []string{".md", ".markdown", ".mdx", ".txt", "", ".rst", ".adoc", ".org"}

func selectReadme(entries []Entry, style fsutil.PathStyle) string {
	best, rank := "", len(readmeExts)
	for _, e := range entries {
		if e.IsDir || e.Outside {
			continue
		}
		ext := style.Ext(e.Name)
		if !strings.EqualFold(strings.TrimSuffix(e.Name, ext), "readme") {
			continue
		}
		if i := slices.Index(readmeExts, strings.ToLower(ext)); i >= 0 && i < rank {
			best, rank = e.Path, i
		}
	}
	return best
}
