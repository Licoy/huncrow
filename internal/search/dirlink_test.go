package search

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/workspace"
)

// Directory links, junctions on Windows, to directories outside the tree are
// followed. A link into the tree, or to a directory already listed, is not, so
// a link back cannot loop and nothing is listed twice.
func TestListingFollowsDirectoryLinks(t *testing.T) {
	root, outside, other := searchTempDir(t), searchTempDir(t), searchTempDir(t)
	writeSearchFixture(t, root, "target/inside.txt", "inside")
	writeSearchFixture(t, root, ".ignore", "*.log\n")
	writeSearchFixture(t, outside, "module.txt", "outside")
	writeSearchFixture(t, outside, "build/out.txt", "generated")
	writeSearchFixture(t, outside, "skip.log", "log")
	writeSearchFixture(t, outside, ".ignore", "build/\n")
	writeSearchFixture(t, other, "nested.txt", "nested")
	searchDirLink(t, filepath.Join(root, "target"), filepath.Join(root, "inner"))
	searchDirLink(t, root, filepath.Join(root, "target", "loop"))
	searchDirLink(t, outside, filepath.Join(root, "alias"))
	searchDirLink(t, outside, filepath.Join(root, "second"))
	searchDirLink(t, outside, filepath.Join(outside, "self"))
	searchDirLink(t, root, filepath.Join(outside, "back"))
	searchDirLink(t, other, filepath.Join(outside, "other"))

	want := []string{".ignore", "alias/.ignore", "alias/module.txt", "alias/other/nested.txt", "target/inside.txt"}
	checkListing(t, root, listOptions{useIgnoreFiles: true}, want...)

	ix := NewIndex(root, IndexOptions{UseIgnoreFiles: true})
	refreshIndex(t, ix)
	checkIndexSet(t, ix, want...)
	writeSearchFixture(t, outside, "added.txt", "added")
	ix.Apply([]workspace.Change{
		{Op: workspace.Created, Path: filepath.Join(root, "inner"), IsDir: true},
		{Op: workspace.Created, Path: filepath.Join(root, "inner", "inside.txt")},
		{Op: workspace.Created, Path: filepath.Join(root, "alias", "added.txt")},
	})
	checkIndexSet(t, ix, append(want, "alias/added.txt")...)
	if ix.NeedsRefresh() {
		t.Fatal("directory link changes should not require refresh")
	}

	var found []string
	_, err := Run(t.Context(), root, Query{Pattern: "outside"}, func(r FileResult) {
		rel, _ := filepath.Rel(root, r.Path)
		found = append(found, filepath.ToSlash(rel))
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(found, []string{"alias/module.txt"}) {
		t.Fatalf("Run found %q", found)
	}
}

func checkIndexSet(t *testing.T, ix *Index, want ...string) {
	t.Helper()
	var paths []string
	for _, m := range ix.Find("", 0) {
		paths = append(paths, m.Path)
	}
	slices.Sort(paths)
	want = slices.Sorted(slices.Values(want))
	if !slices.Equal(paths, want) || ix.Len() != len(want) {
		t.Fatalf("index contains %q (Len=%d), want %q", paths, ix.Len(), want)
	}
}
