package document

import (
	"testing"

	"golang.org/x/sys/windows"
)

// holdForWriting opens path for writing and shares only reads, as a running
// logger commonly does, until the test ends.
func holdForWriting(t *testing.T, path string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
}

func TestLoadLogHeldByWriterIsReadOnly(t *testing.T) {
	path := writeFixture(t, "server.log", "first\nsecond\n")
	holdForWriting(t, path)
	doc, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if doc.Kind != Text || doc.Text != "first\nsecond\n" || !doc.ReadOnly {
		t.Errorf("Load = %+v", doc)
	}
}
