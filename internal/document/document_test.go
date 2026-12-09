package document

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestLoadFileKindsAndStamps(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		kind Kind
		text string
	}{
		{"plain.txt", "\xef\xbb\xbf  one\r\n    two\r\n", Text, "  one\n    two\n"},
		{"plain.bin", "binary\x00data", Binary, ""},
		{"icon.PNG", "\x89PNG\r\n\x1a\n", Image, ""},
		{"icon.SVG", "\xef\xbb\xbf<svg>\r\n  <g>\r\n    <rect/>\r\n  </g>\r\n</svg>", Text, "<svg>\n  <g>\n    <rect/>\n  </g>\n</svg>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, tc.name, tc.raw)
			options := LoadOptions{MaxSize: math.MaxInt64}
			doc, err := Load(path, options)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Path != path || doc.Kind != tc.kind || doc.Text != tc.text || doc.ReadOnly {
				t.Errorf("Load = %+v", doc)
			}
			if tc.kind == Text && (doc.Encoding != UTF8BOM || doc.EOL != CRLF || doc.Indent != (Indent{Size: 2})) {
				t.Errorf("text metadata = %+v", doc)
			}
			if tc.kind != Image && (doc.Data != nil || doc.Width != 0 || doc.Height != 0) {
				t.Errorf("unexpected image metadata = data %x, dimensions %dx%d", doc.Data, doc.Width, doc.Height)
			}
			stamp := fixtureStamp(t, path)
			if doc.Stamp != stamp || stamp.Sum != sha256.Sum256([]byte(tc.raw)) || stamp.Size != int64(len(tc.raw)) {
				t.Errorf("loaded stamp = %+v, disk stamp = %+v", doc.Stamp, stamp)
			}
			assertState(t, path, doc.Stamp, Unchanged)
			assertDecodeMatchesLoad(t, path, tc.raw, options, doc)
		})
	}
}

func TestLoadLogWithNULAsText(t *testing.T) {
	raw := "\x00\x00\x00\x00resumed after rotation\r\nnext\r\n"
	path := writeFixture(t, "server.log", raw)
	doc, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := "\x00\x00\x00\x00resumed after rotation\nnext\n"
	if doc.Kind != Text || doc.Text != want || doc.Encoding != UTF8 || doc.EOL != CRLF || doc.Lossy || doc.ReadOnly {
		t.Errorf("Load = %+v", doc)
	}
	assertDecodeMatchesLoad(t, path, raw, LoadOptions{}, doc)
}

func TestLoadThresholds(t *testing.T) {
	path := writeFixture(t, "threshold.txt", "four")
	for _, tc := range []struct {
		name     string
		options  LoadOptions
		kind     Kind
		readOnly bool
	}{
		{"equals thresholds", LoadOptions{MaxSize: 4, ReadOnlyOver: 4}, Text, false},
		{"above read-only", LoadOptions{MaxSize: 4, ReadOnlyOver: 3}, Text, true},
		{"above maximum", LoadOptions{MaxSize: 3}, TooLarge, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Load(path, tc.options)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Kind != tc.kind || doc.ReadOnly != tc.readOnly || doc.Stamp.Size != 4 {
				t.Errorf("Load = %+v", doc)
			}
			if tc.kind == TooLarge && (doc.Text != "" || doc.Stamp.Sum != [32]byte{} || doc.Stamp.ModTime.IsZero()) {
				t.Errorf("oversized document = %+v", doc)
			}
			assertState(t, path, doc.Stamp, Unchanged)
			assertDecodeMatchesLoad(t, path, "four", tc.options, doc)
		})
	}
	for _, options := range []LoadOptions{{MaxSize: -1}, {ReadOnlyOver: -1}} {
		if _, err := Load(path, options); err == nil {
			t.Errorf("Load accepted negative size limit %+v", options)
		}
		if _, err := Decode(path, []byte("four"), options); err == nil {
			t.Errorf("Decode accepted negative size limit %+v", options)
		}
	}
}

func TestLoadDefaultMaximumBeforeRead(t *testing.T) {
	path := writeFixture(t, "oversized.txt", "")
	if err := os.Truncate(path, (256<<20)+1); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Error(err)
		}
	})
	doc, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != TooLarge || !doc.ReadOnly || doc.Stamp.Size != (256<<20)+1 || doc.Stamp.Sum != [32]byte{} {
		t.Errorf("oversized document = %+v", doc)
	}
}

func TestLoadReadOnlyPermissions(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode fs.FileMode
	}{
		{"no write bits", 0o400},
		{"no owner write permission", 0o466},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.mode == 0o466 && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("requires a non-root POSIX file owner")
			}
			path := writeFixture(t, "readonly.txt", "readable")
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(path, 0o600); err != nil {
					t.Error(err)
				}
			})
			doc, err := Load(path, LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !doc.ReadOnly || doc.Text != "readable" {
				t.Errorf("read-only document = %+v", doc)
			}
			decoded, err := Decode(path, []byte("in memory"), LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if decoded.ReadOnly || decoded.Text != "in memory" {
				t.Errorf("Decode with read-only file name = %+v", decoded)
			}
		})
	}
}

func TestCheckFileChanges(t *testing.T) {
	path := writeFixture(t, "check.txt", "test")
	setFixtureTime(t, path, time.Unix(1_700_000_000, 0))
	stamp := fixtureStamp(t, path)
	setFixtureTime(t, path, stamp.ModTime.Add(time.Hour))
	assertState(t, path, stamp, Unchanged)
	if err := os.WriteFile(path, []byte("edit"), 0o600); err != nil {
		t.Fatal(err)
	}
	setFixtureTime(t, path, stamp.ModTime)
	assertState(t, path, stamp, Modified)
	if err := os.Truncate(path, stamp.Size+1); err != nil {
		t.Fatal(err)
	}
	assertState(t, path, stamp, Modified)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	assertState(t, path, stamp, Deleted)
	if _, err := Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat missing file = %v", err)
	}
	if _, err := Load(path, LoadOptions{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load missing file = %v", err)
	}
}

func TestLargeFileReadOnlyAndHashing(t *testing.T) {
	path := writeFixture(t, "large.bin", "")
	if err := os.Truncate(path, (20<<20)+1); err != nil {
		t.Fatal(err)
	}
	setFixtureTime(t, path, time.Unix(1_700_000_000, 0))
	doc, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !doc.ReadOnly || doc.Kind != Binary || doc.Stamp != fixtureStamp(t, path) {
		t.Fatalf("large document = %+v", doc)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteAt([]byte{1}, 0)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	setFixtureTime(t, path, doc.Stamp.ModTime)
	assertState(t, path, doc.Stamp, Unchanged)
	if _, err := Save(path, "new data", UTF8, LF, doc.Stamp, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Errorf("Save with same-size, same-time large file edit = %v", err)
	}
	setFixtureTime(t, path, doc.Stamp.ModTime.Add(time.Hour))
	assertState(t, path, doc.Stamp, Modified)
	updated := fixtureStamp(t, path)
	setFixtureTime(t, path, updated.ModTime.Add(time.Hour))
	assertState(t, path, updated, Unchanged)
}

func TestDocumentSpecialFiles(t *testing.T) {
	paths := []string{t.TempDir()}
	if runtime.GOOS != "windows" {
		paths = append(paths, os.DevNull)
	}
	for _, path := range paths {
		if _, err := Load(path, LoadOptions{}); !errors.Is(err, ErrNotText) {
			t.Errorf("Load(%q) = %v", path, err)
		}
		if _, err := Stat(path); !errors.Is(err, ErrNotText) {
			t.Errorf("Stat(%q) = %v", path, err)
		}
		if _, err := Check(path, Stamp{}); !errors.Is(err, ErrNotText) {
			t.Errorf("Check(%q) = %v", path, err)
		}
	}
}

func writeFixture(t *testing.T, name, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func fixtureStamp(t *testing.T, path string) Stamp {
	t.Helper()
	stamp, err := Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return stamp
}

func setFixtureTime(t *testing.T, path string, stamp time.Time) {
	t.Helper()
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func assertState(t *testing.T, path string, stamp Stamp, want State) {
	t.Helper()
	if got, err := Check(path, stamp); err != nil || got != want {
		t.Errorf("Check = (%v, %v), want (%v, nil)", got, err, want)
	}
}

func assertDecodeMatchesLoad(t *testing.T, path, raw string, options LoadOptions, loaded *Doc) {
	t.Helper()
	// Keep the extension but give Decode a name for a file that does not exist.
	name := filepath.Join(filepath.Dir(path), "absent", filepath.Base(path))
	decoded, err := Decode(name, []byte(raw), options)
	if err != nil {
		t.Fatal(err)
	}
	want := *loaded
	want.Path, want.Stamp = "", Stamp{}
	if !reflect.DeepEqual(*decoded, want) {
		t.Errorf("Decode = %+v, want %+v", *decoded, want)
	}
}
