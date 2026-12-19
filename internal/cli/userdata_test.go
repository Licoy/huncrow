package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestUserDataOverridePrecedence(t *testing.T) {
	for _, tc := range []struct{ goos, override string }{
		{"windows", "custom directory"},
		{"darwin", ""},
		{"linux", "custom directory"},
	} {
		got, err := UserDataOverride(tc.goos, tc.override, func() (string, error) {
			t.Fatal("unexpected executable lookup")
			return "", nil
		})
		if err != nil || got != tc.override {
			t.Errorf("UserDataOverride(%q, %q) = %q, %v", tc.goos, tc.override, got, err)
		}
	}
}

func TestUserDataOverridePortable(t *testing.T) {
	exe, marker := portablePaths(t)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("HuncrowData", 0o700); err != nil {
		t.Fatal(err)
	}
	executable := func() (string, error) { return exe, nil }
	if got, err := UserDataOverride("windows", "", executable); err != nil || got != "" {
		t.Fatalf("without marker = %q, %v, want default", got, err)
	}
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCLIFile(t, marker, "settings.json")
	if got, err := UserDataOverride("windows", "", executable); err != nil || got != marker {
		t.Fatalf("with marker = %q, %v, want %q", got, err, marker)
	}
	if entries, err := os.ReadDir(marker); err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("unexpected portable data entries: %v, %v", entries, err)
	}
}

func TestUserDataOverrideExecutableLink(t *testing.T) {
	exe, marker := portablePaths(t)
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "shortcut.exe")
	if err := os.Symlink(exe, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	writeCLIFile(t, filepath.Dir(link), "HuncrowData")
	got, err := UserDataOverride("windows", "", func() (string, error) { return link, nil })
	if err != nil || got != marker {
		t.Fatalf("executable link = %q, %v, want %q", got, err, marker)
	}
}

func TestUserDataOverrideInvalidExecutable(t *testing.T) {
	for _, tc := range []struct {
		path      string
		err, want error
	}{
		{"", fs.ErrPermission, fs.ErrPermission},
		{"Huncrow.exe", nil, fs.ErrInvalid},
		{filepath.Join(t.TempDir(), "missing.exe"), nil, fs.ErrNotExist},
	} {
		got, err := UserDataOverride("windows", "", func() (string, error) { return tc.path, tc.err })
		if got != "" || !errors.Is(err, tc.want) {
			t.Errorf("executable %q = %q, %v, want error %v", tc.path, got, err, tc.want)
		}
	}
}

func TestUserDataOverrideInvalidMarker(t *testing.T) {
	for _, name := range []string{"file", "directory symlink", "read-only directory"} {
		t.Run(name, func(t *testing.T) {
			exe, marker := portablePaths(t)
			var want error = syscall.ENOTDIR
			switch name {
			case "file":
				writeCLIFile(t, filepath.Dir(marker), "HuncrowData")
			case "directory symlink":
				if err := os.Symlink(t.TempDir(), marker); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "read-only directory":
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("requires unprivileged Unix permissions")
				}
				if err := os.Mkdir(marker, 0o555); err != nil {
					t.Fatal(err)
				}
				want = fs.ErrPermission
			}
			got, err := UserDataOverride("windows", "", func() (string, error) { return exe, nil })
			if got != "" || !errors.Is(err, want) {
				t.Errorf("invalid marker = %q, %v, want error %v", got, err, want)
			}
		})
	}
}

func portablePaths(t *testing.T) (string, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeCLIFile(t, dir, "Huncrow.exe")
	return filepath.Join(dir, "Huncrow.exe"), filepath.Join(dir, "HuncrowData")
}
