package document

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

func TestOversizeSaveConflictAndReadOnly(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) { testOversizeSave(t, false) })
	t.Run("workspace", func(t *testing.T) { testOversizeSave(t, true) })
}

func testOversizeSave(t *testing.T, scoped bool) {
	file, original, updated := oversizeSaveFixture(t, scoped)
	metadata := original
	metadata.Sum = [32]byte{}
	for _, tc := range []struct {
		name  string
		stamp Stamp
		force bool
		want  error
	}{
		{"disk edit", original, false, ErrConflict},
		{"forced disk edit", original, true, ErrReadOnly},
		{"unchanged", updated, false, ErrReadOnly},
		{"metadata only", metadata, false, ErrReadOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := file.Save("replacement", UTF8, LF, tc.stamp, SaveOptions{Force: tc.force})
			if !errors.Is(err, tc.want) {
				t.Errorf("Save = %v, want %v", err, tc.want)
			}
			if got, err := file.Stat(); err != nil || got != updated {
				t.Fatalf("disk stamp after rejected save = (%+v, %v), want %+v", got, err, updated)
			}
		})
	}
}

func oversizeSaveFixture(t *testing.T, scoped bool) (File, Stamp, Stamp) {
	t.Helper()
	path := writeFixture(t, "large.txt", "original")
	file := File{Path: path}
	if scoped {
		ws, err := workspace.Open(filepath.Dir(path), workspace.Options{})
		if err != nil {
			t.Fatal(err)
		}
		file = File{Path: filepath.Base(path), Workspace: ws}
	}
	if err := os.Truncate(path, defaultReadOnlyOver+1); err != nil {
		t.Fatal(err)
	}
	setFixtureTime(t, path, time.Unix(1_700_000_000, 0))
	original, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteAt([]byte("!"), original.Size-1)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		t.Fatal(err)
	}
	setFixtureTime(t, path, original.ModTime)
	updated, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return file, original, updated
}

func TestWorkspaceDocumentScope(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(ws.Root(), "first.txt"), filepath.Join(ws.Root(), "second.txt")
	outside := filepath.Join(t.TempDir(), "manual.txt")
	for _, path := range []string{first, second, outside} {
		if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(ws.Root(), "note.txt")
	if err := os.Symlink("first.txt", link); err != nil {
		t.Skip(err)
	}
	file := File{Path: link, Workspace: ws}
	original, err := file.Load(LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Save("updated", UTF8, LF, original.Stamp, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	relink := func(target string) {
		t.Helper()
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	relink("second.txt")
	if _, err := file.Save("changes", UTF8, LF, original.Stamp, SaveOptions{Force: true}); !errors.Is(err, ErrConflict) {
		t.Fatalf("save after link changed target: %v", err)
	}
	relink(outside)
	if _, err := file.Load(LoadOptions{}); !errors.Is(err, workspace.ErrOutsideWorkspace) {
		t.Fatalf("workspace link to external document: %v", err)
	}
	if _, err := file.Save("changes", UTF8, LF, original.Stamp, SaveOptions{Recreate: true}); !errors.Is(err, workspace.ErrOutsideWorkspace) {
		t.Fatalf("recreate after link moved out of scope: %v", err)
	}
	if doc, err := (File{Path: outside}).Load(LoadOptions{}); err != nil || doc.Text != "original" {
		t.Fatalf("explicit external open: %v, %v", doc, err)
	}
}

func TestWorkspaceDocumentRecreate(t *testing.T) {
	t.Run("workspace", func(t *testing.T) { testRecreate(t, true) })
	t.Run("ordinary", func(t *testing.T) { testRecreate(t, false) })
}

func testRecreate(t *testing.T, scoped bool) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ws.Root(), "notes.txt")
	file := File{Path: path}
	if scoped {
		file.Workspace = ws
	}
	stamp, err := file.Save("first", UTF8, LF, Stamp{}, SaveOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Save("occupied", UTF8, LF, Stamp{}, SaveOptions{Force: true}); !errors.Is(err, ErrConflict) {
		t.Fatalf("forced new document on an existing path: %v", err)
	}
	assertContents(t, path, "first")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	opts := SaveOptions{Recreate: true, Force: true}
	if _, err := file.Save("second", UTF8, LF, stamp, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Save("third", UTF8, LF, stamp, opts); !errors.Is(err, ErrConflict) || (scoped && !errors.Is(err, fs.ErrExist)) {
		t.Fatalf("occupied target was not preserved: %v", err)
	}
	assertContents(t, path, "second")
	if runtime.GOOS != "windows" && mustFileMode(t, path).Perm() != newFileMode {
		t.Fatalf("recreated file mode = %o, want %o", mustFileMode(t, path).Perm(), newFileMode)
	}
}

func TestWorkspaceScanTextPreservesFallbackEncoding(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ws.Close(); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(ws.Root(), "legacy.txt")
	if err := os.WriteFile(path, []byte("\xc4\xe3\xba\xc3\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := (File{Path: path, Workspace: ws}).ScanText(LoadOptions{Fallback: GBK}, func([]byte) bool {
		t.Error("UTF-8 probe called for legacy text")
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != Text || doc.Encoding != GBK || doc.Lossy || doc.Text != "你好\n" {
		t.Fatalf("scan = %+v", doc)
	}
}

func TestWorkspaceLoadTextOnly(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(ws.Root(), name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A NUL past the probed bytes leaves a file text, as a full read does.
	late := append(bytes.Repeat([]byte("a"), workspace.ContentProbeSize), 0)
	for _, tc := range []struct {
		name     string
		data     []byte
		want     Kind
		wantText string
	}{
		{"text.txt", []byte("hello\n"), Text, "hello\n"},
		{"empty.txt", nil, Text, ""},
		{"blob.bin", []byte("head\x00tail"), Binary, ""},
		{"app.log", []byte("start\x00\x00end"), Text, "start\x00\x00end"},
		{"late.dat", late, Text, string(late)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := write(tc.name, tc.data)
			doc, err := File{Path: path, Workspace: ws}.Load(LoadOptions{TextOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			if doc.Kind != tc.want || doc.Text != tc.wantText {
				t.Fatalf("Load = kind %v with %d bytes of text, want kind %v with %d", doc.Kind, len(doc.Text), tc.want, len(tc.wantText))
			}
			probed := tc.want == Binary
			if probed && (doc.Stamp.Sum != [32]byte{} || doc.Stamp.Size != int64(len(tc.data))) {
				t.Fatalf("probed binary stamp = %+v, want size %d and no sum", doc.Stamp, len(tc.data))
			}
			if !probed && doc.Stamp.Sum == [32]byte{} {
				t.Fatal("a file read whole has no sum")
			}
		})
	}
}
