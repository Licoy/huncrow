package fileicons

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
)

// Lucide has file types rather than language logos. Reuse Material's name
// and extension classifications, drawing only original lucide-static@1.84.0
// SVGs (ISC/MIT, see resources/licenses/lucide-LICENSE).
var lucideTypes = map[string]string{
	"file": "file", "zip": "file-archive", "audio": "file-audio", "video": "file-play",
	"image": "file-image", "svg": "file-image", "font": "file-type", "table": "file-spreadsheet",
	"key": "file-key", "certificate": "file-key", "lock": "file-lock", "database": "file-database",
	"exe": "file-digit", "lib": "file-digit", "console": "file-terminal", "powershell": "file-terminal",
	"json": "file-braces", "yaml": "file-cog", "toml": "file-cog", "settings": "file-cog",
	"editorconfig": "file-cog", "tsconfig": "file-cog", "tune": "file-cog", "git": "file-cog",
	"eslint": "file-cog", "prettier": "file-cog", "webpack": "file-cog", "vite": "file-cog",
	"test-js": "file-check", "test-jsx": "file-check", "test-ts": "file-check", "todo": "file-check",
	"go-mod": "file-box", "nodejs": "file-box", "npm": "file-box", "pnpm": "file-box",
	"yarn": "file-box", "bun": "file-box", "docker": "file-box", "gemfile": "file-box",
}

func lucideFile(kind string) *ui.SVG {
	if name, ok := lucideTypes[kind]; ok {
		return loadSVG("lucide", name)
	}
	switch kind {
	case "diff":
		return icons.Diff
	case "document", "markdown", "readme", "authors", "license", "log", "changelog", "pdf", "tex":
		return icons.OpenFile
	default:
		return icons.CodeFile
	}
}
