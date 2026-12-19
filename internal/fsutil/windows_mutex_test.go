package fsutil

import (
	"syscall"
	"testing"
)

func TestWindowsSaveMutexUnsupportedFileID(t *testing.T) {
	const want = `Global\Huncrow.DocumentSave.0000000012345678.efcdab89674523010000000000000000`
	for _, code := range []syscall.Errno{87, 50, 1, 120} {
		// Failed queries can leave partial data. Use only the legacy handle ID.
		partial := windowsDirectoryID{volume: 9, file: [16]byte{15: 1}}
		got, err := windowsSaveMutexName(partial, code, func() (windowsDirectoryID, error) {
			return legacyWindowsDirectoryID(0x12345678, 0x01234567, 0x89abcdef), nil
		})
		if err != nil || got != want {
			t.Errorf("FileIdInfo error %d: got %q, %v, want %q", code, got, err, want)
		}
	}
}

func TestWindowsSaveMutexDirectoryAliases(t *testing.T) {
	// A mapped path and a UNC path may expose the same index via different
	// APIs. The corresponding 128-bit and 64-bit representations must agree.
	id := windowsDirectoryID{volume: 8, file: [16]byte{0: 6, 4: 7}}
	native, err := windowsSaveMutexName(id, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	compat, err := windowsSaveMutexName(windowsDirectoryID{}, syscall.Errno(87), func() (windowsDirectoryID, error) {
		return legacyWindowsDirectoryID(8, 7, 6), nil
	})
	if err != nil || compat != native {
		t.Fatalf("compatibility mutex = %q, %v, want %q", compat, err, native)
	}
}

func TestWindowsSaveMutexNativeFileID(t *testing.T) {
	id := windowsDirectoryID{volume: 0x123456789abcdef0, file: [16]byte{0: 1, 15: 0xff}}
	const want = `Global\Huncrow.DocumentSave.123456789abcdef0.010000000000000000000000000000ff`
	got, err := windowsSaveMutexName(id, nil, nil)
	if err != nil || got != want {
		t.Fatalf("native mutex = %q, %v, want %q", got, err, want)
	}
}

func TestWindowsSaveMutexErrors(t *testing.T) {
	// Access denied, invalid handle, sharing violation and network errors are
	// not evidence that the provider lacks FileIdInfo.
	for _, code := range []syscall.Errno{5, 6, 32, 53} {
		got, err := windowsSaveMutexName(windowsDirectoryID{}, code, nil)
		if got != "" || err != code {
			t.Errorf("FileIdInfo error %d: got %q, %v", code, got, err)
		}
	}
	got, err := windowsSaveMutexName(windowsDirectoryID{}, syscall.Errno(87), func() (windowsDirectoryID, error) {
		return windowsDirectoryID{}, syscall.Errno(5)
	})
	if got != "" || err != syscall.Errno(5) {
		t.Errorf("legacy lookup failure: got %q, %v", got, err)
	}
}

func TestWindowsSaveMutexMissingFileID(t *testing.T) {
	shared, err := windowsSaveMutexName(windowsDirectoryID{}, nil, nil)
	if err != nil || shared == "" {
		t.Fatalf("missing native ID: got %q, %v", shared, err)
	}
	for _, volume := range []uint32{0, 42} {
		got, err := windowsSaveMutexName(windowsDirectoryID{}, syscall.Errno(87), func() (windowsDirectoryID, error) {
			return legacyWindowsDirectoryID(volume, 0, 0), nil
		})
		if err != nil || got != shared {
			t.Errorf("missing file index on volume %d: got %q, %v, want %q", volume, got, err, shared)
		}
	}
}
