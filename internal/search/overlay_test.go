package search

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
)

func TestRunUsesOverlay(t *testing.T) {
	root := searchTempDir(t)
	buffer := writeSearchFixture(t, root, "buffer.txt", "disk only\n")
	disk := writeSearchFixture(t, root, "disk.txt", "needle on disk\n")
	cleared := writeSearchFixture(t, root, "cleared.txt", "needle on disk\n")
	doc, err := document.Load(buffer, document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	alias := root + string(filepath.Separator) + "." + string(filepath.Separator) + "buffer.txt"
	results, summary := collectSearch(t, root, Query{
		Pattern: "needle",
		Overlay: map[string]string{alias: "first line\n字 needle in buffer\n", cleared: ""},
	})
	if len(results) != 2 || summary.Files != 2 || summary.Searched != 3 || summary.Matches != 2 {
		t.Fatalf("Run = %+v, %+v", results, summary)
	}
	for _, result := range results {
		switch result.Path {
		case buffer:
			want := Match{Line: 1, Col: 4, Len: 6, Preview: "字 needle in buffer", PreviewCol: 4}
			if len(result.Matches) != 1 || result.Matches[0] != want || !sameStamp(result.Stamp, doc.Stamp) {
				t.Fatalf("overlay result = %+v, want match %+v and disk stamp %+v", result, want, doc.Stamp)
			}
		case disk:
			if len(result.Matches) != 1 || result.Matches[0].Preview != "needle on disk" {
				t.Fatalf("disk result = %+v", result)
			}
		default:
			t.Fatalf("unexpected result: %+v", result)
		}
	}
}

func TestRunOverlayHonorsListing(t *testing.T) {
	root := searchTempDir(t)
	keep := writeSearchFixture(t, root, "src/keep.go", "disk")
	excluded := writeSearchFixture(t, root, "src/build/drop.go", "disk")
	notIncluded := writeSearchFixture(t, root, "src/drop.txt", "disk")
	ignored := writeSearchFixture(t, root, "src/ignored.go", "disk")
	writeSearchFixture(t, root, ".ignore", "ignored.go\n")
	newFile := filepath.Join(root, "src", "new.go")
	results, summary := collectSearch(t, root, Query{
		Pattern: "buffer", Include: []string{"src/**/*.go"}, Exclude: []string{"build/"}, UseIgnoreFiles: true,
		Overlay: map[string]string{keep: "buffer", excluded: "buffer", notIncluded: "buffer", ignored: "buffer", newFile: "buffer"},
	})
	if len(results) != 1 || results[0].Path != keep || summary.Searched != 1 {
		t.Fatalf("Run = %+v, %+v", results, summary)
	}
}

func TestRunOverlaySizeAndKinds(t *testing.T) {
	root := searchTempDir(t)
	binary := writeSearchFixture(t, root, "binary.txt", "\x00a")
	largeDisk := writeSearchFixture(t, root, "large-disk.txt", strings.Repeat("a", 16))
	largeBuffer := writeSearchFixture(t, root, "large-buffer.txt", "a")
	results, summary := collectSearch(t, root, Query{
		Pattern: "a", MaxFileSize: 5,
		Overlay: map[string]string{binary: "猫\x00a", largeDisk: "a", largeBuffer: "猫猫a"},
	})
	if len(results) != 2 || summary.Searched != 2 || summary.Matches != 2 {
		t.Fatalf("Run = %+v, %+v", results, summary)
	}
	previews := map[string]string{binary: "猫\x00a", largeDisk: "a"}
	for _, result := range results {
		if want, ok := previews[result.Path]; !ok || len(result.Matches) != 1 || result.Matches[0].Preview != want {
			t.Fatalf("unexpected match = %+v", result)
		}
		delete(previews, result.Path)
		stamp, err := document.Stat(result.Path)
		if err != nil || result.Stamp.WorkspaceTarget != filepath.Base(result.Path) || !sameStamp(result.Stamp, stamp) {
			t.Fatalf("%q result stamp = %+v, disk stamp = %+v, error = %v", result.Path, result.Stamp, stamp, err)
		}
	}
}

func TestRunOverlayPathCase(t *testing.T) {
	root := searchTempDir(t)
	insensitive, err := fsutil.CaseInsensitiveFS(root)
	if err != nil {
		t.Fatal(err)
	}
	if !insensitive || !fsutil.EqualPath("k", "K") {
		t.Skip("requires a case-insensitive filesystem and Unicode path comparison")
	}
	path := writeSearchFixture(t, root, "buffer-k.txt", "disk")
	alias := filepath.Join(root, "BUFFER-K.txt")
	results, _ := collectSearch(t, root, Query{Pattern: "needle", Overlay: map[string]string{alias: "needle"}})
	if len(results) != 1 || results[0].Path != path {
		t.Fatalf("Run = %+v", results)
	}
}

func TestOverlayIndexPrefersExactPathThenStableAlias(t *testing.T) {
	root := searchTempDir(t)
	path := filepath.Join(root, "buffer.txt")
	sep := string(filepath.Separator)
	alias := root + sep + "." + sep + "buffer.txt"
	other := root + sep + "unused" + sep + ".." + sep + "buffer.txt"
	index := newOverlayIndex(map[string]string{path: "exact", alias: "clean alias", other: "parent alias"}, fsutil.LocalStyle())
	if text, ok := index.text(path); !ok || text != "exact" {
		t.Fatalf("exact overlay = %q, %t", text, ok)
	}
	if text, ok := index.text(root + sep + "." + sep + "." + sep + "buffer.txt"); !ok || text != "clean alias" {
		t.Fatalf("alias overlay = %q, %t", text, ok)
	}
}

func TestSearchFileOverlayAfterDiskChange(t *testing.T) {
	root := searchTempDir(t)
	path := writeSearchFixture(t, root, "removed.txt", "disk")
	o, err := searchConfig(Query{Pattern: "needle", Overlay: map[string]string{path: "needle"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	result, err := searchFile(t.Context(), path, o)
	if err != nil || result.Path != path || len(result.Matches) != 1 || result.Stamp != (document.Stamp{}) {
		t.Fatalf("searchFile after removal = %+v, %v", result, err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := searchFile(t.Context(), path, o); !errors.Is(err, document.ErrNotText) {
		t.Fatalf("searchFile after file became a directory = %v", err)
	}
}
