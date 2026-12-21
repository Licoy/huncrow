package fileicons

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestFolderThemes(t *testing.T) {
	material := Theme{Name: settings.FileIconMaterial}
	light := Theme{Name: settings.FileIconCatppuccin}
	dark := Theme{Name: settings.FileIconCatppuccin, Dark: true}
	lucide := Theme{Name: settings.FileIconLucide}
	if material.Lookup("Src", true, true) != icon("folder-src-open") ||
		material.Root("docs", false) != icon("folder-docs") {
		t.Error("Material lost its existing folder name associations")
	}
	if lucide.Lookup("src", true, false) != icons.Project || lucide.Root("docs", true) != icons.FolderOpen {
		t.Error("Lucide should reuse the closed and open folder icons")
	}
	if light.Lookup("Src", true, false) != loadSVG("catppuccin/latte", "folder_src") ||
		dark.Lookup(".GitHub", true, true) != loadSVG("catppuccin/mocha", "folder_github_open") ||
		light.Root("src", true) != loadSVG("catppuccin/latte", "_root_open") ||
		dark.Lookup("unmapped", true, false) != loadSVG("catppuccin/mocha", "_folder") {
		t.Error("incorrect Catppuccin folder association")
	}
	if light.Lookup("src", true, true) == dark.Lookup("src", true, true) {
		t.Error("the two palettes shared a parsed icon")
	}
}

func TestFileThemes(t *testing.T) {
	material := Theme{Name: settings.FileIconMaterial}
	for _, name := range []string{"go.mod", "src", "index.d.ts", "index.ets", "README.md"} {
		if material.File(name) != Lookup(name, false, false) {
			t.Errorf("changed Material association for %q", name)
		}
	}
	for _, palette := range []string{"latte", "mocha"} {
		style := Theme{Name: settings.FileIconCatppuccin, Dark: palette == "mocha"}
		for name, id := range map[string]string{
			"Go.Mod": "go-mod", "main.go": "go", "README.md": "readme", "package.json": "package-json",
			"index.d.ts": "typescript-def", "view.TEST.ts": "typescript-test", "view.ETS": "typescript",
			"src": "_file", "": "_file", "unknown.noext": "_file",
		} {
			want := loadSVG("catppuccin/"+palette, id)
			if style.File(name) != want || style.Lookup(name, false, false) != want {
				t.Errorf("%s: expected %s for %q in file and tree lookups", palette, id, name)
			}
		}
	}
	lucide := Theme{Name: settings.FileIconLucide}
	for name, id := range map[string]string{
		"Go.Mod": "file-box", "data.json": "file-braces", "data.png": "file-image",
		"build.sh": "file-terminal", "unknown.noext": "file", "": "file",
	} {
		if lucide.Lookup(name, false, false) != loadSVG("lucide", id) {
			t.Errorf("expected Lucide %s for %q", id, name)
		}
	}
	if lucide.File("main.go") != icons.CodeFile || lucide.File("README.md") != icons.OpenFile {
		t.Error("Lucide code and text associations were not applied")
	}
}

func TestThemedIconAssets(t *testing.T) {
	for _, id := range lucideTypes {
		if missing := loadSVG("lucide", id).Unsupported(); len(missing) != 0 {
			t.Errorf("lucide/%s: MyGo leaves out %v", id, missing)
		}
	}
	for _, palette := range []string{"latte", "mocha"} {
		dir := "catppuccin/" + palette
		entries, err := fs.ReadDir(files, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := strings.TrimSuffix(entry.Name(), ".svg")
			if missing := loadSVG(dir, name).Unsupported(); len(missing) != 0 {
				t.Errorf("%s/%s: MyGo leaves out %v", dir, entry.Name(), missing)
			}
		}
		for _, mapping := range []map[string]string{catppuccinFiles, catppuccinExtensions} {
			for name, id := range mapping {
				if _, err := fs.Stat(files, dir+"/"+id+".svg"); err != nil {
					t.Errorf("file association %q: %v", name, err)
				}
			}
		}
		for name, id := range catppuccinFolders {
			for _, suffix := range []string{".svg", "_open.svg"} {
				if _, err := fs.Stat(files, dir+"/"+id+suffix); err != nil {
					t.Errorf("folder %q: %v", name, err)
				}
			}
		}
	}
}
