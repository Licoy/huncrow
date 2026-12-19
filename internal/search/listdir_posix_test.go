//go:build darwin || linux

package search

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListingDirectoryKeepsRootIdentity(t *testing.T) {
	parent := searchTempDir(t)
	path := filepath.Join(parent, "project")
	writeListingFile(t, path, "src/inside.ts", "inside")
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	// Replacing the path must not redirect enumeration away from the
	// workspace descriptor or let a directory symlink escape it.
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	writeListingFile(t, path, "src/other.ts", "other")
	searchDirLink(t, path, filepath.Join(moved, "link"))
	dir, err := openListingDir(root, "src")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := dir.ReadDir(-1)
	if closeErr := dir.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil || len(entries) != 1 || entries[0].Name() != "inside.ts" {
		t.Fatalf("ReadDir = %v, %v", entries, err)
	}
	if link, err := openListingDir(root, "link"); err == nil {
		t.Errorf("opened an external link directly: %s", link.Name())
		if err := link.Close(); err != nil {
			t.Error(err)
		}
	}
}
