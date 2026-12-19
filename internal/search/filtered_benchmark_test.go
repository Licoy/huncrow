package search

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
)

// Mix 224 scripts (67,842 lines) with 16,384 metadata files, declarations
// and generated directories. Only the scripts should reach the text scanner.
func BenchmarkFilteredSearch(b *testing.B) {
	root, git, env := listingGitRepo(b)
	writeFilteredProject(b, root)
	q := Query{
		Pattern: "updateScene", UseIgnoreFiles: true, WorkspaceOnly: true,
		Exclude: []string{
			".git", ".DS_Store", "**/Thumbs.db", "**/*.meta", "**/.DS_Store",
			"**/.git", "library/", "local/", "temp/",
			"**/node_modules", "**/dist", "**/build", "**/bower_components",
			"build/", "library/", "temp/", "*.d.ts",
		},
	}
	b.Run("Walk", func(b *testing.B) { benchmarkFullSearch(b, root, q) })
	runListingGit(b, git, env, root, "add", ".")
	id, err := gitx.InspectWorkspace(root)
	if err != nil {
		b.Fatal(err)
	}
	q.Git, q.Env, q.GitTrust = git, env, &id
	b.Run("Git", func(b *testing.B) { benchmarkFullSearch(b, root, q) })
}

func writeFilteredProject(b *testing.B, root string) {
	write := func(dir, name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	for _, name := range []string{"build", "library", "local", "temp"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		write(dir, "generated.ts", "updateScene()\n")
	}
	for group := range 32 {
		dir := filepath.Join(root, "assets", fmt.Sprintf("level-%02d", group))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		for i := range 512 {
			write(dir, fmt.Sprintf("asset-%03d.png.meta", i), "{}\n")
		}
		write(dir, "scene.d.ts", "declare function updateScene(): void\n")
		for i := range 7 {
			lines := 302
			if group*7+i < 194 {
				lines++
			}
			body := strings.Repeat("    this.node.setPosition(x, y, z)\n", lines-1) + "    this.updateScene()\n"
			write(dir, fmt.Sprintf("script-%d.ts", i), body)
		}
	}
}
