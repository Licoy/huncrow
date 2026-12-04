package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

func encodeInotifyEvent(order binary.ByteOrder, wd int32, mask, cookie uint32, name string) []byte {
	var nameBytes []byte
	if name != "" {
		nameBytes = append([]byte(name), 0)
		// Linux pads inotify names to a multiple of 4/16 bytes with trailing NULs.
		for len(nameBytes)%4 != 0 {
			nameBytes = append(nameBytes, 0)
		}
	}
	var buf bytes.Buffer
	var hdr [inotifyEventHeaderSize]byte
	order.PutUint32(hdr[0:4], uint32(wd))
	order.PutUint32(hdr[4:8], mask)
	order.PutUint32(hdr[8:12], cookie)
	order.PutUint32(hdr[12:16], uint32(len(nameBytes)))
	buf.Write(hdr[:])
	buf.Write(nameBytes)
	return buf.Bytes()
}

func TestInotifyBufferParsingAndRenamePairing(t *testing.T) {
	order := binary.LittleEndian
	var rawBuf bytes.Buffer
	// 1. Create file in root
	rawBuf.Write(encodeInotifyEvent(order, 1, inCreate, 0, "a.txt"))
	// 2. Paired rename from root/old.go -> sub/new.go with cookie 42
	rawBuf.Write(encodeInotifyEvent(order, 1, inMovedFrom, 42, "old.go"))
	rawBuf.Write(encodeInotifyEvent(order, 2, inMovedTo, 42, "new.go"))
	// 3. Unpaired move out (cookie 99) -> Removed
	rawBuf.Write(encodeInotifyEvent(order, 2, inMovedFrom, 99, "gone.txt"))
	// 4. Ignored file -> skipped
	rawBuf.Write(encodeInotifyEvent(order, 1, inModify, 0, "ignored.log"))
	// 5. Queue overflow -> Hint on "."
	rawBuf.Write(encodeInotifyEvent(order, -1, inQOverflow, 0, ""))

	parsed := parseInotifyBuffer(rawBuf.Bytes(), order)
	if len(parsed) != 6 {
		t.Fatalf("parsed %d events, want 6", len(parsed))
	}

	wdMap := map[int32]string{1: ".", 2: "sub"}
	dirForWD := func(wd int32) (string, bool) {
		rel, ok := wdMap[wd]
		return rel, ok
	}

	events := translateInotifyEvents(parsed, dirForWD, workspace.WatchOptions{
		Recursive: true,
		Ignore: func(rel string, _ bool) bool {
			return rel == "ignored.log"
		},
	})

	want := []workspace.WatchEvent{
		{Op: workspace.Created, Path: "a.txt"},
		{Op: workspace.Renamed, Path: "sub/new.go", OldPath: "old.go"},
		{Op: workspace.Hint, Path: ".", IsDir: true},
		{Op: workspace.Removed, Path: "sub/gone.txt"},
	}
	if !slices.Equal(events, want) {
		t.Fatalf("translateInotifyEvents:\ngot  %+v\nwant %+v", events, want)
	}

	// HintsOnly mode collapses file changes to parent directory hints.
	hints := translateInotifyEvents(parsed[:1], dirForWD, workspace.WatchOptions{
		Recursive: true,
		HintsOnly: true,
	})
	if len(hints) != 1 || hints[0] != (workspace.WatchEvent{Op: workspace.Hint, Path: ".", IsDir: true}) {
		t.Fatalf("HintsOnly got %+v", hints)
	}
}

func TestInotifyRecursiveHintsOnlyWatchSync(t *testing.T) {
	order := binary.LittleEndian
	var rawBuf bytes.Buffer
	// Directory created, renamed, and removed plus a file modification in root.
	rawBuf.Write(encodeInotifyEvent(order, 1, inCreate|inIsDir, 0, "newdir"))
	rawBuf.Write(encodeInotifyEvent(order, 1, inMovedFrom|inIsDir, 77, "oldsub"))
	rawBuf.Write(encodeInotifyEvent(order, 1, inMovedTo|inIsDir, 77, "renamedsub"))
	rawBuf.Write(encodeInotifyEvent(order, 1, inDelete|inIsDir, 0, "deadsub"))
	rawBuf.Write(encodeInotifyEvent(order, 1, inModify, 0, "file.go"))

	parsed := parseInotifyBuffer(rawBuf.Bytes(), order)
	wdMap := map[int32]string{1: "."}
	dirForWD := func(wd int32) (string, bool) {
		rel, ok := wdMap[wd]
		return rel, ok
	}

	ignore := func(rel string, isDir bool) bool {
		if !isDir {
			t.Errorf("HintsOnly must only invoke Ignore for directories, got file %q", rel)
		}
		return false
	}

	// Detailed translation retains dir lifecycle ops needed by syncWatches.
	detailed := translateInotifyDetailed(parsed, dirForWD, ignore, true)
	wantDetailed := []workspace.WatchEvent{
		{Op: workspace.Created, Path: "newdir", IsDir: true},
		{Op: workspace.Renamed, Path: "renamedsub", OldPath: "oldsub", IsDir: true},
		{Op: workspace.Removed, Path: "deadsub", IsDir: true},
		{Op: workspace.Modified, Path: "file.go", IsDir: false},
	}
	if !slices.Equal(detailed, wantDetailed) {
		t.Fatalf("detailed for syncWatches:\ngot  %+v\nwant %+v", detailed, wantDetailed)
	}

	// Collapsing detailed + extra dir hints deduplicates hints cleanly.
	collapsed := collapseWatchEventsToHints(append(detailed, workspace.WatchEvent{
		Op: workspace.Hint, Path: "newdir", IsDir: true,
	}), ignore)
	wantCollapsed := []workspace.WatchEvent{
		{Op: workspace.Hint, Path: "newdir", IsDir: true},
		{Op: workspace.Hint, Path: ".", IsDir: true},
		{Op: workspace.Hint, Path: "renamedsub", IsDir: true},
		{Op: workspace.Hint, Path: "deadsub", IsDir: true},
	}
	if !slices.Equal(collapsed, wantCollapsed) {
		t.Fatalf("collapsed hints:\ngot  %+v\nwant %+v", collapsed, wantCollapsed)
	}
}

func TestRemoteWatcherLiveEvents(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	w, err := newRemoteWatcher(ctx, dir, workspace.WatchOptions{
		Recursive: true,
		Ignore: func(rel string, _ bool) bool {
			return rel == "skip.tmp"
		},
	})
	if err != nil {
		t.Fatalf("newRemoteWatcher: %v", err)
	}
	defer w.Close()

	// Create an ignored file and a watched file.
	if err := os.WriteFile(filepath.Join(dir, "skip.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "nested")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(sub, "hello.txt")
	if err := os.WriteFile(target, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	sawCreate := false
	for !sawCreate {
		evs, err := w.Next(ctx)
		if err != nil {
			t.Fatalf("Next waiting for create: %v", err)
		}
		for _, ev := range evs {
			if ev.Path == "skip.tmp" {
				t.Fatalf("received event for ignored path: %+v", ev)
			}
			if ev.Path == "nested/hello.txt" && (ev.Op == workspace.Created || ev.Op == workspace.Modified) {
				sawCreate = true
			}
		}
	}

	// Modify then remove target.
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(target, []byte("v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	sawMod := false
	for !sawMod {
		evs, err := w.Next(ctx)
		if err != nil {
			t.Fatalf("Next waiting for modify: %v", err)
		}
		for _, ev := range evs {
			if ev.Path == "nested/hello.txt" && ev.Op == workspace.Modified {
				sawMod = true
			}
		}
	}

	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	sawDel := false
	for !sawDel {
		evs, err := w.Next(ctx)
		if err != nil {
			t.Fatalf("Next waiting for delete: %v", err)
		}
		for _, ev := range evs {
			if ev.Path == "nested/hello.txt" && ev.Op == workspace.Removed {
				sawDel = true
			}
		}
	}

	// Canceled context must unblock Next promptly.
	cCtx, cCancel := context.WithCancel(t.Context())
	cCancel()
	if _, err := w.Next(cCtx); err == nil {
		t.Fatal("expected error from canceled Next")
	}
}

func TestRemoteWatcherAtomicRenameAndSubsequentEdit(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(target, []byte("initial"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	w, err := newRemoteWatcher(ctx, dir, workspace.WatchOptions{Recursive: true})
	if err != nil {
		t.Fatalf("newRemoteWatcher: %v", err)
	}
	defer func() { _ = w.Close() }()

	// Atomic save: write temp file and rename over target (replaces inode!).
	time.Sleep(20 * time.Millisecond)
	tmp := filepath.Join(dir, "doc.txt.tmp")
	if err := os.WriteFile(tmp, []byte("atomic-v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, target); err != nil {
		t.Fatal(err)
	}

	sawAtomic := false
	for !sawAtomic {
		evs, err := w.Next(ctx)
		if err != nil {
			t.Fatalf("Next waiting for atomic replace: %v", err)
		}
		for _, ev := range evs {
			if ev.Path == "doc.txt" && (ev.Op == workspace.Modified || ev.Op == workspace.Created || ev.Op == workspace.Renamed) {
				sawAtomic = true
			}
		}
	}

	// Verify watcher reopened the new inode so an in-place edit still wakes immediately!
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(target, []byte("in-place-v3-even-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	sawInPlace := false
	for !sawInPlace {
		evs, err := w.Next(ctx)
		if err != nil {
			t.Fatalf("Next waiting for post-rename in-place write: %v", err)
		}
		for _, ev := range evs {
			if ev.Path == "doc.txt" && ev.Op == workspace.Modified {
				sawInPlace = true
			}
		}
	}
}

func TestRemoteWatcherConcurrentCloseAndCancel(t *testing.T) {
	extDir := t.TempDir()
	dir := t.TempDir()
	// Include a symlink to an external dir to verify symlink handling does not fail or follow externally.
	if err := os.Symlink(extDir, filepath.Join(dir, "extlink")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	for i := 0; i < 25; i++ {
		ctx, cancel := context.WithCancel(t.Context())
		w, err := newRemoteWatcher(ctx, dir, workspace.WatchOptions{Recursive: true})
		if err != nil {
			cancel()
			t.Fatalf("iter %d newRemoteWatcher: %v", i, err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = w.Next(ctx)
		}()
		// Race context cancellation and Close concurrently under -race.
		go cancel()
		_ = w.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("iter %d watcher Next hung on concurrent cancel+Close", i)
		}
	}
}
