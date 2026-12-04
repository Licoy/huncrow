package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAbsAndEqualPath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := strings.Join([]string{"directory", "..", "File"}, string(filepath.Separator))
	abs, err := Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if abs != filepath.Join(wd, "File") {
		t.Errorf("Abs(%q) = %q, want %q", path, abs, filepath.Join(wd, "File"))
	}
	if !EqualPath(path, "File") {
		t.Error("lexically equivalent paths compare unequal")
	}
	caseInsensitive := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	if got := EqualPath("File", "file"); got != caseInsensitive {
		t.Errorf("EqualPath(File, file) = %v, want %v", got, caseInsensitive)
	}
	if EqualPath("File", "Filename") {
		t.Error("distinct paths with a common prefix compare equal")
	}
}

func TestWithin(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Root")
	child := filepath.Join(root, "file")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(child, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	caseInsensitive := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"existing file", child, true},
		{"root itself", root, true},
		{"missing descendants", filepath.Join(root, "missing", "nested", "data"), true},
		{"parent traversal", root + sep + ".." + sep + "file", false},
		{"common prefix", filepath.Join(base, "Root-sibling", "file"), false},
		{"case variant", filepath.Join(base, "ROOT", "File"), caseInsensitive},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertWithin(t, root, test.path, test.want)
		})
	}
}

func TestWithinSymlinks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	deep := filepath.Join(outside, "deep")
	for _, dir := range []string{root, deep} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "existing"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(deep, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	assertWithin(t, root, link, false)
	assertWithin(t, root, filepath.Join(link, "new", "file"), false)
	assertWithin(t, root, link+sep+".."+sep+"existing", false)
	assertWithin(t, root, link+sep+".."+sep+"new", false)
	missingTraversal := strings.Join([]string{root, "missing", ".."}, sep)
	assertWithin(t, root, missingTraversal+sep+"link"+sep+"new", false)
	assertWithin(t, root, missingTraversal+sep+"link"+sep+".."+sep+"existing", false)
	assertWithin(t, root, missingTraversal+sep+"link"+sep+".."+sep+"new", false)

	alias := filepath.Join(base, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	assertWithin(t, alias, filepath.Join(root, "new"), true)
	assertWithin(t, root, filepath.Join(alias, "new"), true)

	dangling := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(outside, "missing"), dangling); err != nil {
		t.Fatal(err)
	}
	if got, err := Within(root, dangling); got || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Within for dangling link = %v, %v, want false and fs.ErrNotExist", got, err)
	}
	if got, err := Within(root, dangling+sep+"new"); got || err == nil {
		t.Errorf("Within for dangling link descendant = %v, %v, want false and an error", got, err)
	}
}

func TestWithinMissingBeforeParentTraversal(t *testing.T) {
	root := t.TempDir()
	sep := string(filepath.Separator)
	path := strings.Join([]string{root, "missing", ".."}, sep)
	assertWithin(t, root, path+sep+"data", true)
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := Within(root, path+sep+"file"+sep+"data"); ok || err == nil {
		t.Errorf("Within for a file used as a directory = %v, %v, want false and an error", ok, err)
	}
}

func TestCaseInsensitiveFS(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(filepath.Join(dir, "SAMPLE"))
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatal(statErr)
	}
	if got, err := CaseInsensitiveFS(dir); err != nil || got != (statErr == nil) {
		t.Errorf("CaseInsensitiveFS = %v, %v, want %v, nil", got, err, statErr == nil)
	}
	assertEntries(t, dir, 1)
	if _, err := CaseInsensitiveFS(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("CaseInsensitiveFS for missing directory = %v, want fs.ErrNotExist", err)
	}
}

func assertWithin(t *testing.T, root, path string, want bool) {
	t.Helper()
	if got, err := Within(root, path); got != want || err != nil {
		t.Errorf("Within(%q, %q) = %v, %v, want %v, nil", root, path, got, err, want)
	}
	err := CheckWithin(root, path)
	if want && err != nil || !want && !errors.Is(err, ErrOutside) {
		t.Errorf("CheckWithin(%q, %q) = %v, want within = %v", root, path, err, want)
	}
}

func TestWithinConcurrentFileCreate(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		target := filepath.Join(root, fmt.Sprintf("item-%d", i))
		var done atomic.Bool
		started := make(chan struct{})
		errCh := make(chan error, 1)
		go func() {
			defer close(errCh)
			within, err := Within(root, target)
			close(started)
			if err != nil || !within {
				errCh <- fmt.Errorf("iteration %d: Within(%q, %q) = (%v, %v), want (true, nil)", i, root, target, within, err)
				return
			}
			for !done.Load() {
				within, err := Within(root, target)
				if err != nil || !within {
					errCh <- fmt.Errorf("iteration %d: Within(%q, %q) = (%v, %v), want (true, nil)", i, root, target, within, err)
					return
				}
			}
		}()
		<-started
		writeErr := os.WriteFile(target, []byte("data"), 0o600)
		done.Store(true)
		checkErr := <-errCh
		if writeErr != nil {
			t.Fatal(writeErr)
		}
		if checkErr != nil {
			t.Fatal(checkErr)
		}
	}
}
