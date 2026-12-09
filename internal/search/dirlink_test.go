package search

import (
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/workspace"
)

// Directory links, junctions on Windows, are listed but not followed, so a
// link back into the tree cannot loop and a link out of it cannot leak.
func TestListingSkipsDirectoryLinks(t *testing.T) {
	root, outside := searchTempDir(t), searchTempDir(t)
	writeSearchFixture(t, root, "target/inside.txt", "inside")
	writeSearchFixture(t, outside, "private.txt", "outside")
	searchDirLink(t, filepath.Join(root, "target"), filepath.Join(root, "inner"))
	searchDirLink(t, root, filepath.Join(root, "target", "loop"))
	searchDirLink(t, outside, filepath.Join(root, "alias"))

	checkListing(t, root, listOptions{}, "target/inside.txt")

	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)
	checkIndex(t, ix, "target/inside.txt")
	ix.Apply([]workspace.Change{
		{Op: workspace.Created, Path: filepath.Join(root, "inner"), IsDir: true},
		{Op: workspace.Created, Path: filepath.Join(root, "inner", "inside.txt")},
		{Op: workspace.Created, Path: filepath.Join(root, "alias", "private.txt")},
	})
	checkIndex(t, ix, "target/inside.txt")
	if ix.NeedsRefresh() {
		t.Fatal("skipping directory links should not require refresh")
	}
}
