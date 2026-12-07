package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestRecentFilesOrderingAndDeduplication(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	parent := t.TempDir()
	first := filepath.Join(parent, "First.go")
	second := filepath.Join(parent, "Second.go")
	writeSessionFixture(t, first, "package a\n")
	writeSessionFixture(t, second, "package b\n")

	for _, path := range []string{first, second} {
		if err := AddRecentFile(dir, path, parent); err != nil {
			t.Fatal(err)
		}
	}
	entries := RecentFiles(dir)
	if len(entries) != 2 || entries[0].Path != second || entries[1].Path != first {
		t.Fatalf("RecentFiles() = %+v, want second then first", entries)
	}
	if entries[0].Workspace != parent {
		t.Fatalf("entries[0].Workspace = %q, want %q", entries[0].Workspace, parent)
	}
	opened := entries[1].Opened
	if opened.IsZero() {
		t.Fatal("the initial opening time is empty")
	}

	reopened := first
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		reopened = filepath.Join(parent, "FIRST.GO")
	}
	sep := string(os.PathSeparator)
	dirtyPath := filepath.Dir(reopened) + sep + "unused" + sep + ".." + sep + filepath.Base(reopened)
	if err := AddRecentFile(dir, dirtyPath, ""); err != nil {
		t.Fatal(err)
	}
	entries = RecentFiles(dir)
	if len(entries) != 2 || entries[0].Path != reopened || entries[1].Path != second {
		t.Fatalf("RecentFiles() = %+v, want deduplicated first then second", entries)
	}
	if entries[0].Opened.Before(opened) {
		t.Fatalf("reopened time %v precedes original %v", entries[0].Opened, opened)
	}
}

func TestRecentFilesLimit(t *testing.T) {
	dir, parent := t.TempDir(), t.TempDir()
	const opens = RecentFilesLimit + 5
	for i := range opens {
		if err := AddRecentFile(dir, filepath.Join(parent, fmt.Sprintf("file-%02d.txt", i)), ""); err != nil {
			t.Fatal(err)
		}
	}
	entries := RecentFiles(dir)
	if len(entries) != RecentFilesLimit {
		t.Fatalf("len(RecentFiles()) = %d, want %d", len(entries), RecentFilesLimit)
	}
	for i, entry := range entries {
		want := filepath.Join(parent, fmt.Sprintf("file-%02d.txt", opens-1-i))
		if entry.Path != want {
			t.Errorf("RecentFiles()[%d].Path = %q, want %q", i, entry.Path, want)
		}
	}
}

func TestRecentFilesMissingAndDirectoryCheck(t *testing.T) {
	dir, parent := t.TempDir(), t.TempDir()
	file := filepath.Join(parent, "notes.md")
	folder := filepath.Join(parent, "sub")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{folder, file} {
		if err := AddRecentFile(dir, p, ""); err != nil {
			t.Fatal(err)
		}
	}
	entries := RecentFiles(dir)
	if len(entries) != 2 || !entries[0].Missing || !entries[1].Missing {
		t.Fatalf("RecentFiles() = %+v, want missing file and directory entry marked missing", entries)
	}
	writeSessionFixture(t, file, "hello")
	entries = RecentFiles(dir)
	if len(entries) != 2 || entries[0].Missing || !entries[1].Missing {
		t.Fatalf("RecentFiles() after file creation = %+v, want file present and directory missing", entries)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	entries = RecentFiles(dir)
	if len(entries) != 2 || !entries[0].Missing {
		t.Fatalf("RecentFiles() after file deletion = %+v, want missing refreshed", entries)
	}
}

func TestRecentFilesSSHURIs(t *testing.T) {
	dir := t.TempDir()
	uri := "ssh://dev@EXAMPLE.COM:22/srv/app/../app/main.go"
	if err := AddRecentFile(dir, uri, "ssh://dev@EXAMPLE.COM:22/srv/app"); err != nil {
		t.Fatal(err)
	}
	if err := AddRecentFile(dir, "ssh://invalid host/bad", ""); err == nil {
		t.Fatal("expected error for invalid SSH URI")
	}
	entries := RecentFiles(dir)
	if len(entries) != 1 || entries[0].Missing {
		t.Fatalf("RecentFiles() = %+v, want 1 non-missing SSH entry", entries)
	}
	if entries[0].Path != "ssh://dev@example.com:22/srv/app/main.go" {
		t.Fatalf("canonical SSH path = %q", entries[0].Path)
	}
	if err := RemoveRecentFile(dir, "ssh://dev@example.com:22/srv/app/main.go"); err != nil {
		t.Fatal(err)
	}
	if entries := RecentFiles(dir); len(entries) != 0 {
		t.Fatalf("RecentFiles() after SSH remove = %+v, want empty", entries)
	}
}

func TestRecentFilesCorrupt(t *testing.T) {
	for _, source := range []string{`[{"path":`, `[null]`, `[{}]`} {
		t.Run(source, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(t.TempDir(), "a.go")
			path := filepath.Join(dir, "recent-files.json")
			writeSessionFixture(t, path, source)
			if entries := RecentFiles(dir); len(entries) != 0 {
				t.Fatalf("RecentFiles() = %+v, want empty for corrupt JSON", entries)
			}
			if err := AddRecentFile(dir, file, ""); err == nil {
				t.Fatal("AddRecentFile() overwrote an invalid list without returning an error")
			}
			if err := RemoveRecentFile(dir, file); err == nil {
				t.Fatal("RemoveRecentFile() did not report the invalid list")
			}
			if got, err := os.ReadFile(path); string(got) != source || err != nil {
				t.Fatalf("recent-files.json after failed mutations = %q, %v", got, err)
			}
			if err := ClearRecentFiles(dir); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("corrupt recent-files.json still present: %v", err)
			}
		})
	}
}

func TestRecentFilesRemoveClearAndConcurrent(t *testing.T) {
	dir, parent := t.TempDir(), t.TempDir()
	keep := filepath.Join(parent, "keep.go")
	remove := filepath.Join(parent, "remove.go")
	if err := RemoveRecentFile(dir, remove); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{keep, remove} {
		if err := AddRecentFile(dir, p, ""); err != nil {
			t.Fatal(err)
		}
	}
	alias := remove
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		alias = filepath.Join(parent, strings.ToUpper(filepath.Base(remove)))
	}
	if err := RemoveRecentFile(dir, alias); err != nil {
		t.Fatal(err)
	}
	if entries := RecentFiles(dir); len(entries) != 1 || entries[0].Path != keep {
		t.Fatalf("RecentFiles() after remove = %+v, want only %q", entries, keep)
	}
	if err := ClearRecentFiles(dir); err != nil {
		t.Fatal(err)
	}
	if entries := RecentFiles(dir); len(entries) != 0 {
		t.Fatalf("RecentFiles() after clear = %+v, want empty", entries)
	}

	const opens = 8
	var wg sync.WaitGroup
	for i := range opens {
		wg.Go(func() {
			p := filepath.Join(parent, fmt.Sprintf("f-%d.go", i))
			if err := AddRecentFile(dir, p, ""); err != nil {
				t.Errorf("AddRecentFile(%q): %v", p, err)
			}
		})
	}
	wg.Wait()
	if entries := RecentFiles(dir); len(entries) != opens {
		t.Fatalf("concurrent count = %d, want %d", len(entries), opens)
	}
}
