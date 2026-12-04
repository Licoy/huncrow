package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestHasWindowsDeviceName(t *testing.T) {
	for _, prefix := range []string{"cOm", "LpT"} {
		for _, digit := range "0123456789¹²³" {
			path := `C:\workspace/` + prefix + string(digit) + ` .txt\../child`
			if !hasWindowsDeviceName(path) {
				t.Errorf("allowed %q", path)
			}
		}
	}
	for _, path := range []string{"CoN.log", "prn .txt", "AUX  ", "nul... ", `\\.\NUL`, "CONIN$", "CONOUT$"} {
		if !hasWindowsDeviceName(path) {
			t.Errorf("allowed %q", path)
		}
	}
	for _, path := range []string{".", "..", `C:\workspace/../.nul`, "console.txt", "NULled", "COM10", "LPT10", "COM²x", "LPT⁴"} {
		if hasWindowsDeviceName(path) {
			t.Errorf("rejected %q", path)
		}
	}
}

func TestInvalidWindowsPathVolumes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows volume parsing")
	}
	for _, path := range []string{`C:\work`, `\\?\C:\work`, `\\aux\COM0\work`, `\\?\UNC\aux\COM0\work`, `//?/UNC/aux/COM0/work`} {
		if invalidWindowsPath(path) {
			t.Errorf("rejected %q", path)
		}
	}
	for _, path := range []string{`C:\work\COM0.txt`, `\\.\NUL`, `\\?\AUX.log`, `\??\NUL:stream`, `\\aux\COM0\AUX.log`, `\\?\UNC\aux\COM0\file:stream`} {
		if !invalidWindowsPath(path) {
			t.Errorf("allowed %q", path)
		}
	}
}

func TestCheckedPathsConcurrentFileCreate(t *testing.T) {
	w, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.CreateDir("target"); err != nil {
		t.Fatal(err)
	}
	targetDir := filepath.Join(w.Root(), "target")
	for i := range 200 {
		name := fmt.Sprintf("item-%d", i)
		rel := filepath.Join("target", name)
		want := filepath.Join(targetDir, name)
		var done atomic.Bool
		started := make(chan struct{})
		errCh := make(chan error, 1)
		go func() {
			defer close(errCh)
			entry, target, err := w.local.checkedPaths(rel)
			close(started)
			if err != nil {
				errCh <- fmt.Errorf("iteration %d: checkedPaths(%q) error = %v", i, rel, err)
				return
			}
			if entry != want || target != want {
				errCh <- fmt.Errorf("iteration %d: checkedPaths(%q) = (%q, %q), want (%q, %q)", i, rel, entry, target, want, want)
				return
			}
			for !done.Load() {
				entry, target, err := w.local.checkedPaths(rel)
				if err != nil {
					errCh <- fmt.Errorf("iteration %d: checkedPaths(%q) error = %v", i, rel, err)
					return
				}
				if entry != want || target != want {
					errCh <- fmt.Errorf("iteration %d: checkedPaths(%q) = (%q, %q), want (%q, %q)", i, rel, entry, target, want, want)
					return
				}
			}
		}()
		<-started
		writeErr := os.WriteFile(want, []byte("data"), 0o600)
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
