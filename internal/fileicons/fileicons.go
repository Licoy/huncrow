// Package fileicons resolves file and folder icons by name. The default
// icons come from Material Icon Theme 5.40.0 (MIT, see
// resources/licenses/material-icon-theme-LICENSE). Theme selects both
// file and folder icons for a view.
//
// gen/main.go regenerates the Material subset in svg/ and mapping_gen.go
// from the npm package.
package fileicons

import (
	"embed"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed svg/*.svg catppuccin/latte/*.svg catppuccin/mocha/*.svg lucide/*.svg
var files embed.FS

// The default icons.
const (
	defaultFile       = "file"
	defaultFolder     = "folder"
	defaultFolderOpen = "folder-open"
)

// Keep palettes separate without building a path on every cache hit.
type svgKey struct{ dir, name string }

var (
	mu     sync.Mutex
	parsed = map[svgKey]*ui.SVG{}
)

// Lookup returns the Material icon of a file or, with isDir, of a folder named name
// (a base name, not a path), open or closed. It matches as the theme does,
// without regard to case: a file's full name first, then its extensions
// from the longest, as "d.ts" before "ts" in "index.d.ts", then the default
// icon. Icons keep their own colors: draw them with ui.Image. It is safe
// from any goroutine.
func Lookup(name string, isDir, open bool) *ui.SVG {
	return icon(lookupName(strings.ToLower(name), isDir, open))
}

func lookupName(name string, isDir, open bool) string {
	if isDir {
		names, fallback := folderNames, defaultFolder
		if open {
			names, fallback = folderNamesExpanded, defaultFolderOpen
		}
		if n, ok := names[name]; ok {
			return n
		}
		return fallback
	}
	if n := matchFile(name, fileNames, fileExtensions); n != "" {
		return n
	}
	return defaultFile
}

// matchFile checks the complete lower-case name before compound suffixes.
func matchFile(name string, names, extensions map[string]string) string {
	if n, ok := names[name]; ok {
		return n
	}
	for i := 0; i < len(name); i++ {
		if name[i] != '.' {
			continue
		}
		if n, ok := extensions[name[i+1:]]; ok {
			return n
		}
	}
	return ""
}

func icon(name string) *ui.SVG {
	return loadSVG("svg", name)
}

func loadSVG(dir, name string) *ui.SVG {
	key := svgKey{dir, name}
	mu.Lock()
	defer mu.Unlock()
	if s, ok := parsed[key]; ok {
		return s
	}
	data, err := files.ReadFile(dir + "/" + name + ".svg")
	if err != nil {
		panic("fileicons: " + err.Error())
	}
	s := ui.MustParseSVG(data)
	parsed[key] = s
	return s
}
