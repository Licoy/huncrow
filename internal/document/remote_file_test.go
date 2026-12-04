package document

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

type remoteDocEntry struct {
	data     []byte
	size     int64 // Optional virtual size (for >20MiB / >256MiB tests without huge allocations).
	modTime  time.Time
	readOnly bool
}

func (e *remoteDocEntry) effectiveSize() int64 {
	if e.size > 0 {
		return e.size
	}
	return int64(len(e.data))
}

type fakeDocBackend struct {
	mu            sync.Mutex
	root          string
	style         fsutil.PathStyle
	files         map[string]*remoteDocEntry
	external      map[string]*remoteDocEntry
	readBodyCalls int
	checkCalls    int
	hashCalls     int
}

func newFakeDocBackend(root string) *fakeDocBackend {
	return &fakeDocBackend{
		root:     path.Clean(root),
		style:    fsutil.POSIXStyle(),
		files:    make(map[string]*remoteDocEntry),
		external: make(map[string]*remoteDocEntry),
	}
}

func (b *fakeDocBackend) put(p string, data []byte, readOnly bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files[b.style.Clean(p)] = &remoteDocEntry{
		data:     append([]byte(nil), data...),
		modTime:  time.Unix(1_700_000_000, 0).UTC(),
		readOnly: readOnly,
	}
}

func (b *fakeDocBackend) putSized(p string, size int64, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files[b.style.Clean(p)] = &remoteDocEntry{
		data:    append([]byte(nil), data...),
		size:    size,
		modTime: time.Unix(1_700_000_000, 0).UTC(),
	}
}

func (b *fakeDocBackend) putExternal(p string, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.external[b.style.Clean(p)] = &remoteDocEntry{
		data:     append([]byte(nil), data...),
		modTime:  time.Unix(1_700_000_000, 0).UTC(),
		readOnly: true,
	}
}

func (b *fakeDocBackend) relTarget(abs string) string {
	rel, err := b.style.Rel(b.root, abs)
	if err != nil {
		return ""
	}
	return rel
}

func (b *fakeDocBackend) List(context.Context, string) ([]workspace.Entry, error) { return nil, nil }
func (b *fakeDocBackend) CreateFile(context.Context, string) error                { return nil }
func (b *fakeDocBackend) CreateDir(context.Context, string) error                 { return nil }
func (b *fakeDocBackend) Rename(context.Context, string, string) error            { return nil }
func (b *fakeDocBackend) Move(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b *fakeDocBackend) Copy(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b *fakeDocBackend) Trash(context.Context, []string) error { return nil }
func (b *fakeDocBackend) Readme(context.Context) string         { return "" }
func (b *fakeDocBackend) Watch(context.Context, func([]workspace.Change)) error {
	return nil
}
func (b *fakeDocBackend) WatchDirs([]string) {}
func (b *fakeDocBackend) Close() error       { return nil }

func (b *fakeDocBackend) readEntryLocked(p string, e *remoteDocEntry, target string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	size := e.effectiveSize()
	if opts.HashOnly {
		b.hashCalls++
		return workspace.FileReadResult{
			Size:    size,
			ModTime: e.modTime,
			Sum:     sha256.Sum256(e.data),
			Target:  target,
		}, nil
	}
	if opts.ProbeMedia {
		if mk := workspace.ProbeMediaHeader(b.style.Ext(p), e.data); mk != workspace.FileMediaNone {
			return workspace.FileReadResult{
				Size:     size,
				ModTime:  e.modTime,
				Target:   target,
				ReadOnly: true,
				Media:    mk,
			}, nil
		}
	}
	if opts.MaxSize > 0 && size > opts.MaxSize {
		return workspace.FileReadResult{
			Size:     size,
			ModTime:  e.modTime,
			Target:   target,
			ReadOnly: true,
			TooLarge: true,
		}, nil
	}
	b.readBodyCalls++
	readOnly := (opts.ReadOnlyOver > 0 && size > opts.ReadOnlyOver) || (opts.CheckReadOnly && e.readOnly)
	return workspace.FileReadResult{
		Data:     append([]byte(nil), e.data...),
		Size:     size,
		ModTime:  e.modTime,
		Sum:      sha256.Sum256(e.data),
		Target:   target,
		ReadOnly: readOnly,
	}, nil
}

func (b *fakeDocBackend) ReadFile(ctx context.Context, p string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileReadResult{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	e, ok := b.files[clean]
	if !ok {
		return workspace.FileReadResult{}, fs.ErrNotExist
	}
	return b.readEntryLocked(clean, e, b.relTarget(clean), opts)
}

func (b *fakeDocBackend) StatFile(ctx context.Context, p string) (workspace.FileStat, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileStat{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	e, ok := b.files[clean]
	if !ok {
		return workspace.FileStat{}, fs.ErrNotExist
	}
	return workspace.FileStat{
		Path:      clean,
		Target:    b.relTarget(clean),
		Size:      e.effectiveSize(),
		ModTime:   e.modTime,
		IsRegular: true,
		ReadOnly:  e.readOnly,
		Exists:    true,
	}, nil
}

func (b *fakeDocBackend) StatBatch(ctx context.Context, paths []string) (map[string]workspace.FileStat, error) {
	out := make(map[string]workspace.FileStat, len(paths))
	for _, p := range paths {
		if st, err := b.StatFile(ctx, p); err == nil {
			out[p] = st
		}
	}
	return out, nil
}

func (b *fakeDocBackend) CheckFile(ctx context.Context, p string, expect workspace.FileStamp) (workspace.FileCheckResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileCheckResult{State: workspace.FileModified}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.checkCalls++
	clean := b.style.Clean(p)
	e, ok := b.files[clean]
	if !ok {
		return workspace.FileCheckResult{State: workspace.FileDeleted}, nil
	}
	target := b.relTarget(clean)
	size := e.effectiveSize()
	if expect.Sum == ([32]byte{}) {
		cur := workspace.FileStamp{Size: size, ModTime: e.modTime, Target: target}
		if target == expect.Target && size == expect.Size && e.modTime.Equal(expect.ModTime) {
			return workspace.FileCheckResult{State: workspace.FileUnchanged, Current: cur}, nil
		}
		return workspace.FileCheckResult{State: workspace.FileModified, Current: cur}, nil
	}
	sum := sha256.Sum256(e.data)
	cur := workspace.FileStamp{Size: size, ModTime: e.modTime, Sum: sum, Target: target}
	if target != expect.Target || size != expect.Size || sum != expect.Sum {
		return workspace.FileCheckResult{State: workspace.FileModified, Current: cur}, nil
	}
	return workspace.FileCheckResult{State: workspace.FileUnchanged, Current: cur}, nil
}

func (b *fakeDocBackend) WriteFile(ctx context.Context, p string, data []byte, expect *workspace.FileStamp, opts workspace.WriteFileOptions) (workspace.FileStamp, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileStamp{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	target := b.relTarget(clean)
	if expect != nil && expect.Target != "" && expect.Target != target {
		return workspace.FileStamp{}, workspace.ErrConflict
	}
	e, exists := b.files[clean]
	createOnly := opts.CreateOnly || (expect == nil && !opts.Force)
	if createOnly {
		if exists {
			return workspace.FileStamp{}, errors.Join(workspace.ErrConflict, fs.ErrExist)
		}
	} else {
		if !exists {
			if !opts.Force {
				return workspace.FileStamp{}, workspace.ErrConflict
			}
		} else {
			size := e.effectiveSize()
			if !opts.Force && expect != nil && (size != expect.Size || sha256.Sum256(e.data) != expect.Sum) {
				return workspace.FileStamp{}, workspace.ErrConflict
			}
			if opts.MaxEditableSize > 0 && size > opts.MaxEditableSize {
				return workspace.FileStamp{}, workspace.ErrReadOnly
			}
			if opts.CheckReadOnly && e.readOnly {
				return workspace.FileStamp{}, errors.Join(workspace.ErrReadOnly, fs.ErrPermission)
			}
		}
	}
	now := time.Unix(1_700_000_200, 0).UTC()
	b.files[clean] = &remoteDocEntry{
		data:    append([]byte(nil), data...),
		modTime: now,
	}
	return workspace.FileStamp{
		Size:    int64(len(data)),
		ModTime: now,
		Sum:     sha256.Sum256(data),
		Target:  target,
	}, nil
}

func (b *fakeDocBackend) ReadExternal(ctx context.Context, p string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileReadResult{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	e, ok := b.external[clean]
	if !ok {
		return workspace.FileReadResult{}, fs.ErrNotExist
	}
	return b.readEntryLocked(clean, e, "", opts)
}

func (b *fakeDocBackend) StatExternal(ctx context.Context, p string) (workspace.FileStat, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileStat{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	e, ok := b.external[clean]
	if !ok {
		return workspace.FileStat{}, fs.ErrNotExist
	}
	return workspace.FileStat{
		Path:      clean,
		Size:      e.effectiveSize(),
		ModTime:   e.modTime,
		IsRegular: true,
		ReadOnly:  true,
		Exists:    true,
	}, nil
}

func TestRemoteDocumentLoadCheckSaveAndThresholds(t *testing.T) {
	const root = "/remote-only/alice/project"
	backend := newFakeDocBackend(root)
	backend.put(root+"/main.go", []byte("package main\r\nfunc main() {}\r\n"), false)
	backend.put(root+`/icon\v1.svg`, []byte(`<svg width="16" height="12"></svg>`), false)
	backend.put(root+"/readonly.txt", []byte("locked"), true)
	backend.put(root+"/video.mp4", []byte("\x00\x00\x00\x14ftypisom"), false)
	backend.putSized(root+"/over20m.txt", defaultReadOnlyOver+1, []byte("big-editable"))
	backend.putSized(root+"/over256m.log", defaultMaxSize+1, nil)

	ws, err := workspace.OpenRemote("ssh://dev"+root, root, fsutil.POSIXStyle(), backend, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	// 1. Load text document.
	mainFile := File{Path: root + "/main.go", Workspace: ws}
	doc, err := mainFile.Load(LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != Text || doc.EOL != CRLF || doc.Text != "package main\nfunc main() {}\n" || doc.ReadOnly || doc.Stamp.WorkspaceTarget != "main.go" {
		t.Fatalf("remote Load = %+v", doc)
	}

	// 2. Check computes hash on backend without re-reading full body bytes.
	readsBeforeCheck := backend.readBodyCalls
	if state, err := mainFile.Check(doc.Stamp); err != nil || state != Unchanged {
		t.Fatalf("Check unchanged = (%v, %v)", state, err)
	}
	if backend.readBodyCalls != readsBeforeCheck || backend.checkCalls != 1 {
		t.Fatalf("Check re-read body bytes: readBodyCalls %d -> %d, checkCalls %d", readsBeforeCheck, backend.readBodyCalls, backend.checkCalls)
	}

	// Modify on remote host and verify Check detects Modified without pulling body.
	backend.put(root+"/main.go", []byte("package main\n// edited remotely\n"), false)
	if state, err := mainFile.Check(doc.Stamp); err != nil || state != Modified {
		t.Fatalf("Check modified = (%v, %v)", state, err)
	}
	if backend.readBodyCalls != readsBeforeCheck {
		t.Fatalf("Check modified re-read body bytes: %d -> %d", readsBeforeCheck, backend.readBodyCalls)
	}

	// 3. Atomic save conflict with stale stamp, then successful save with fresh stamp.
	if _, err := mainFile.Save("local edit", UTF8, LF, doc.Stamp, SaveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Save = %v, want ErrConflict", err)
	}
	freshStamp, err := mainFile.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if backend.readBodyCalls != readsBeforeCheck || backend.hashCalls != 1 {
		t.Fatalf("Stat pulled body bytes: readBodyCalls=%d, hashCalls=%d", backend.readBodyCalls, backend.hashCalls)
	}
	savedStamp, err := mainFile.Save("local edit", UTF8, LF, freshStamp, SaveOptions{})
	if err != nil || savedStamp.WorkspaceTarget != "main.go" {
		t.Fatalf("Save with fresh stamp = (%+v, %v)", savedStamp, err)
	}

	// 4. POSIX path style respected for extension/image detection (backslash is part of name).
	svgFile := File{Path: root + `/icon\v1.svg`, Workspace: ws}
	svgDoc, err := svgFile.Load(LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if svgDoc.Kind != Image || svgDoc.Width != 16 || svgDoc.Height != 12 {
		t.Fatalf("POSIX SVG Load = %+v", svgDoc)
	}

	// 5. Media probe works without reading body even with small MaxSize.
	mediaFile := File{Path: root + "/video.mp4", Workspace: ws}
	mediaDoc, err := mediaFile.Load(LoadOptions{MaxSize: 4})
	if err != nil || mediaDoc.Kind != Video || !mediaDoc.ReadOnly || mediaDoc.Stamp.Sum != ([32]byte{}) {
		t.Fatalf("remote media Load = (%+v, %v)", mediaDoc, err)
	}
	if state, err := mediaFile.Check(mediaDoc.Stamp); err != nil || state != Unchanged {
		t.Fatalf("remote media Check = (%v, %v)", state, err)
	}

	// 6. >20 MiB read-only threshold & >256 MiB TooLarge.
	over20File := File{Path: root + "/over20m.txt", Workspace: ws}
	over20Doc, err := over20File.Load(LoadOptions{})
	if err != nil || over20Doc.Kind != Text || !over20Doc.ReadOnly {
		t.Fatalf(">20MiB Load = (%+v, %v)", over20Doc, err)
	}
	if _, err := over20File.Save("nope", UTF8, LF, over20Doc.Stamp, SaveOptions{Force: true}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf(">20MiB Save = %v, want ErrReadOnly", err)
	}

	readsBefore256 := backend.readBodyCalls
	over256File := File{Path: root + "/over256m.log", Workspace: ws}
	over256Doc, err := over256File.Load(LoadOptions{})
	if err != nil || over256Doc.Kind != TooLarge || !over256Doc.ReadOnly || over256Doc.Stamp.Sum != ([32]byte{}) {
		t.Fatalf(">256MiB Load = (%+v, %v)", over256Doc, err)
	}
	if backend.readBodyCalls != readsBefore256 {
		t.Fatalf(">256MiB Load transferred body bytes")
	}

	// 7. Read-only file save rejected with ErrReadOnly + fs.ErrPermission.
	roFile := File{Path: root + "/readonly.txt", Workspace: ws}
	roDoc, err := roFile.Load(LoadOptions{})
	if err != nil || !roDoc.ReadOnly {
		t.Fatalf("readonly Load = (%+v, %v)", roDoc, err)
	}
	if _, err := roFile.Save("overwrite", UTF8, LF, roDoc.Stamp, SaveOptions{Force: true}); !errors.Is(err, ErrReadOnly) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("readonly Save = %v, want ErrReadOnly+ErrPermission", err)
	}
}

func TestRemoteExternalDocumentNeverFallsBackToLocalOS(t *testing.T) {
	const root = "/remote-only/alice/project"
	backend := newFakeDocBackend(root)

	// Create a real local file at a temp path, and put DIFFERENT content at the
	// same path in the remote external store to prove local os.Open is NEVER used.
	localFile := filepath.Join(t.TempDir(), "stdlib.go")
	if err := os.WriteFile(localFile, []byte("LOCAL CONTENT MUST NOT BE READ"), 0o600); err != nil {
		t.Fatal(err)
	}
	const remoteStdlib = "/usr/local/go/src/fmt/print.go"
	backend.putExternal(remoteStdlib, []byte("package fmt\n// remote stdlib\n"))

	ws, err := workspace.OpenRemote("ssh://dev"+root, root, fsutil.POSIXStyle(), backend, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	// Remote external file loads from remote backend as read-only.
	extFile := File{Path: remoteStdlib, Workspace: ws, ExternalRemote: true}
	doc, err := extFile.Load(LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != Text || !doc.ReadOnly || doc.Text != "package fmt\n// remote stdlib\n" || doc.Stamp.WorkspaceTarget != "" {
		t.Fatalf("remote external Load = %+v", doc)
	}
	if state, err := extFile.Check(doc.Stamp); err != nil || state != Unchanged {
		t.Fatalf("remote external Check = (%v, %v)", state, err)
	}
	if st, err := extFile.Stat(); err != nil || st.Sum != doc.Stamp.Sum {
		t.Fatalf("remote external Stat = (%+v, %v)", st, err)
	}
	if _, err := extFile.Save("hack", UTF8, LF, doc.Stamp, SaveOptions{Force: true}); !errors.Is(err, ErrReadOnly) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("remote external Save = %v, want ErrReadOnly+ErrPermission", err)
	}

	// Missing remote external file returns fs.ErrNotExist — NEVER falls back to local disk!
	missingRemote := File{Path: "/etc/missing-remote-stdlib.go", Workspace: ws, ExternalRemote: true}
	if _, err := missingRemote.Load(LoadOptions{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ExternalRemote missing POSIX path on remote = %v, want fs.ErrNotExist", err)
	}
	// A path corresponding to a real local file must NEVER fall back to local os.Open
	// (on Unix it is a valid POSIX path returning fs.ErrNotExist; on Windows it is not
	// a POSIX absolute path and is rejected with fs.ErrInvalid before any disk access).
	localShadow := File{Path: filepath.ToSlash(localFile), Workspace: ws, ExternalRemote: true}
	_, shadowErr := localShadow.Load(LoadOptions{})
	if runtime.GOOS == "windows" {
		if !errors.Is(shadowErr, fs.ErrInvalid) {
			t.Fatalf("ExternalRemote Windows drive path on POSIX remote = %v, want fs.ErrInvalid", shadowErr)
		}
	} else if !errors.Is(shadowErr, fs.ErrNotExist) {
		t.Fatalf("ExternalRemote missing on remote fell back or returned unexpected err: %v", shadowErr)
	}

	// ExternalRemote with nil workspace or local workspace MUST NEVER read localFile.
	if _, err := (File{Path: localFile, ExternalRemote: true}).Load(LoadOptions{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("ExternalRemote with nil workspace = %v, want ErrUnsupported", err)
	}
	localWS, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (File{Path: localFile, Workspace: localWS, ExternalRemote: true}).Load(LoadOptions{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("ExternalRemote with local workspace = %v, want ErrUnsupported", err)
	}
}
