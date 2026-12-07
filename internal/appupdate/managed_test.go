package appupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsScoopManagedExecutable(t *testing.T) {
	t.Run("modern scoop metadata", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "Huncrow.exe"), "exe")
		writeFile(t, filepath.Join(dir, "scoop-install.json"), `{"bucket":"licoy","architecture":"64bit"}`)
		writeFile(t, filepath.Join(dir, "scoop-manifest.json"), `{"version":"0.4.2"}`)
		if !IsScoopManagedExecutable(filepath.Join(dir, "Huncrow.exe")) {
			t.Fatal("expected modern Scoop directory to be detected")
		}
	})

	t.Run("legacy scoop metadata with url install", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "Huncrow.exe"), "exe")
		writeFile(t, filepath.Join(dir, "install.json"), `{"url":"https://example.com/huncrow.json","architecture":"arm64"}`)
		writeFile(t, filepath.Join(dir, "manifest.json"), `{"version":"0.4.2"}`)
		if !IsScoopManagedExecutable(filepath.Join(dir, "Huncrow.exe")) {
			t.Fatal("expected legacy Scoop directory to be detected")
		}
	})

	t.Run("symlink pointing to scoop version dir", func(t *testing.T) {
		root := t.TempDir()
		verDir := filepath.Join(root, "apps", "huncrow", "0.4.2")
		if err := os.MkdirAll(verDir, 0o755); err != nil {
			t.Fatal(err)
		}
		targetExe := filepath.Join(verDir, "Huncrow.exe")
		writeFile(t, targetExe, "exe")
		writeFile(t, filepath.Join(verDir, "scoop-install.json"), `{"bucket":"licoy","architecture":"64bit"}`)
		writeFile(t, filepath.Join(verDir, "scoop-manifest.json"), `{"version":"0.4.2"}`)

		linkDir := filepath.Join(root, "bin")
		if err := os.MkdirAll(linkDir, 0o755); err != nil {
			t.Fatal(err)
		}
		linkExe := filepath.Join(linkDir, "huncrow.exe")
		if err := os.Symlink(targetExe, linkExe); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if !IsScoopManagedExecutable(linkExe) {
			t.Fatal("expected symlink to Scoop version directory to be detected")
		}
	})

	t.Run("standalone portable directory", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "Huncrow.exe"), "exe")
		if IsScoopManagedExecutable(filepath.Join(dir, "Huncrow.exe")) {
			t.Fatal("unexpected Scoop detection for standalone portable copy")
		}
	})

	t.Run("incomplete or unrelated metadata is ignored", func(t *testing.T) {
		cases := []struct {
			name     string
			install  string
			manifest string
		}{
			{"missing manifest", `{"bucket":"licoy","architecture":"64bit"}`, ""},
			{"missing install", "", `{"version":"0.4.2"}`},
			{"missing bucket and url", `{"architecture":"64bit"}`, `{"version":"0.4.2"}`},
			{"invalid architecture", `{"bucket":"licoy","architecture":"mips"}`, `{"version":"0.4.2"}`},
			{"empty manifest version", `{"bucket":"licoy","architecture":"64bit"}`, `{"version":""}`},
			{"corrupt json", `{bad`, `{"version":"0.4.2"}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				writeFile(t, filepath.Join(dir, "Huncrow.exe"), "exe")
				if tc.install != "" {
					writeFile(t, filepath.Join(dir, "scoop-install.json"), tc.install)
				}
				if tc.manifest != "" {
					writeFile(t, filepath.Join(dir, "scoop-manifest.json"), tc.manifest)
				}
				if IsScoopManagedExecutable(filepath.Join(dir, "Huncrow.exe")) {
					t.Fatalf("unexpected Scoop detection for %s", tc.name)
				}
			})
		}
	})

	t.Run("empty path", func(t *testing.T) {
		if IsScoopManagedExecutable("") || IsScoopManagedDir("") {
			t.Fatal("expected empty paths to return false")
		}
	})
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
