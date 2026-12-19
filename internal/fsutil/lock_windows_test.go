package fsutil

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDirectoryLockName(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	for _, tc := range []struct {
		name       string
		queryErr   error
		legacyErr  error
		wantLegacy bool
		want       string
		wantErr    error
	}{
		{
			name: "file ID",
			want: `Global\Huncrow.DocumentSave.0000000100000002.ab0000000000000000000000000000cd`,
		},
		{
			name: "legacy index", queryErr: windows.ERROR_NOT_SUPPORTED, wantLegacy: true,
			want: `Global\Huncrow.DocumentSave.00000012.abcdef0100000023`,
		},
		{
			name: "access denied", queryErr: windows.ERROR_ACCESS_DENIED,
			wantErr: windows.ERROR_ACCESS_DENIED,
		},
		{
			name: "legacy failure", queryErr: windows.ERROR_NOT_SUPPORTED, wantLegacy: true,
			legacyErr: windows.ERROR_INVALID_HANDLE, wantErr: windows.ERROR_INVALID_HANDLE,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := func(_ windows.Handle, id *directoryID) error {
				id.volume = 0x100000002
				id.file[0], id.file[15] = 0xab, 0xcd
				return tc.queryErr
			}
			called := false
			legacy := func(_ windows.Handle, info *windows.ByHandleFileInformation) error {
				called = true
				info.VolumeSerialNumber = 0x12
				info.FileIndexHigh, info.FileIndexLow = 0xabcdef01, 0x23
				return tc.legacyErr
			}
			got, err := directoryLockName(dir, query, legacy)
			if called != tc.wantLegacy || got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("legacy = %v, name = %q, err = %v; want %v, %q, %v", called, got, err, tc.wantLegacy, tc.want, tc.wantErr)
			}
			if err != nil {
				var pe *os.PathError
				if !errors.As(err, &pe) || pe.Op != "identify save directory" || pe.Path != dir.Name() {
					t.Fatalf("unexpected path error: %v", err)
				}
			}
		})
	}
}

func TestDirectoryLockNameStable(t *testing.T) {
	path := t.TempDir()
	name := func() string {
		dir, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		got, err := directoryLockName(dir, queryDirectoryID, windows.GetFileInformationByHandle)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if a, b := name(), name(); a == "" || a != b {
		t.Fatalf("lock names for the same directory: %q, %q", a, b)
	}
}
