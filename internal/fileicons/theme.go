package fileicons

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
)

// Theme is a per-view selection. Only parsed SVGs are shared across windows.
type Theme struct {
	Name string
	Dark bool
}

// File resolves a base name within the selected icon theme.
func (t Theme) File(name string) *ui.SVG {
	switch t.Name {
	case settings.FileIconLucide:
		return lucideFile(lookupName(strings.ToLower(name), false, false))
	case settings.FileIconCatppuccin:
		id := matchFile(strings.ToLower(name), catppuccinFiles, catppuccinExtensions)
		if id == "" {
			id = "_file"
		}
		return t.catppuccin(id, false)
	default:
		return Lookup(name, false, false)
	}
}

// Lookup selects an entry icon. Only folders have an open variant.
func (t Theme) Lookup(name string, isDir, open bool) *ui.SVG {
	if !isDir {
		return t.File(name)
	}
	switch t.Name {
	case settings.FileIconLucide:
		if open {
			return icons.FolderOpen
		}
		return icons.Project
	case settings.FileIconCatppuccin:
		id, ok := catppuccinFolders[strings.ToLower(name)]
		if !ok {
			id = "_folder"
		}
		return t.catppuccin(id, open)
	default:
		return Lookup(name, true, open)
	}
}

// Root uses the distinct workspace icon supplied by Catppuccin.
func (t Theme) Root(name string, open bool) *ui.SVG {
	if t.Name == settings.FileIconCatppuccin {
		return t.catppuccin("_root", open)
	}
	return t.Lookup(name, true, open)
}

// Original SVGs from Catppuccin Icons 1.26.0 (MIT, see
// resources/licenses/catppuccin-icons-LICENSE and gen/catppuccin.mjs).
func (t Theme) catppuccin(id string, open bool) *ui.SVG {
	dir := "catppuccin/latte"
	if t.Dark {
		dir = "catppuccin/mocha"
	}
	if open {
		return loadSVG(dir, id+"_open")
	}
	return loadSVG(dir, id)
}
