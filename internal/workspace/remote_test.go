package workspace_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

type memNode struct {
	isDir    bool
	data     []byte
	modTime  time.Time
	mode     fs.FileMode
	readOnly bool
}

type fakeRemoteBackend struct {
	mu       sync.Mutex
	root     string
	style    fsutil.PathStyle
	files    map[string]*memNode
	external map[string]*memNode

	readBodyCalls  int
	checkCalls     int
	watchDirsCalls [][]string
	watchFn        func([]workspace.Change)
	watchCtx       context.Context
	closed         bool
	closeErr       error
}

func newFakeRemoteBackend(root string) *fakeRemoteBackend {
	now := time.Unix(1_700_000_000, 0).UTC()
	b := &fakeRemoteBackend{
		root:     path.Clean(root),
		style:    fsutil.POSIXStyle(),
		files:    make(map[string]*memNode),
		external: make(map[string]*memNode),
	}
	b.files[b.root] = &memNode{isDir: true, modTime: now, mode: fs.ModeDir | 0o755}
	return b
}

func (b *fakeRemoteBackend) putFile(p string, data []byte, readOnly bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	b.ensureDirsLocked(b.style.Dir(clean))
	mode := fs.FileMode(0o644)
	if readOnly {
		mode = 0o444
	}
	b.files[clean] = &memNode{
		data:     append([]byte(nil), data...),
		modTime:  time.Unix(1_700_000_000, 0).UTC(),
		mode:     mode,
		readOnly: readOnly,
	}
}

func (b *fakeRemoteBackend) putExternal(p string, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	b.external[clean] = &memNode{
		data:     append([]byte(nil), data...),
		modTime:  time.Unix(1_700_000_000, 0).UTC(),
		mode:     0o444,
		readOnly: true,
	}
}

func (b *fakeRemoteBackend) ensureDirsLocked(dir string) {
	dir = b.style.Clean(dir)
	for cur := dir; b.style.Within(b.root, cur); cur = b.style.Dir(cur) {
		if _, ok := b.files[cur]; !ok {
			b.files[cur] = &memNode{isDir: true, modTime: time.Unix(1_700_000_000, 0).UTC(), mode: fs.ModeDir | 0o755}
		}
		if cur == b.root || b.style.Dir(cur) == cur {
			break
		}
	}
}

func (b *fakeRemoteBackend) relTargetLocked(abs string) string {
	rel, err := b.style.Rel(b.root, abs)
	if err != nil {
		return ""
	}
	return rel
}

func (b *fakeRemoteBackend) List(ctx context.Context, dir string) ([]workspace.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(dir)
	node, ok := b.files[clean]
	if !ok {
		return nil, fs.ErrNotExist
	}
	if !node.isDir {
		return nil, fs.ErrInvalid
	}
	var out []workspace.Entry
	for p, n := range b.files {
		if p == clean {
			continue
		}
		if b.style.Dir(p) == clean {
			out = append(out, workspace.Entry{
				Name:    b.style.Base(p),
				Path:    p,
				IsDir:   n.isDir,
				Size:    int64(len(n.data)),
				ModTime: n.modTime,
			})
		}
	}
	return out, nil
}

func (b *fakeRemoteBackend) CreateFile(ctx context.Context, p string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	if _, exists := b.files[clean]; exists {
		return workspace.ErrExists
	}
	b.ensureDirsLocked(b.style.Dir(clean))
	b.files[clean] = &memNode{modTime: time.Unix(1_700_000_000, 0).UTC(), mode: 0o644}
	return nil
}

func (b *fakeRemoteBackend) CreateDir(ctx context.Context, p string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	if _, exists := b.files[clean]; exists {
		return workspace.ErrExists
	}
	b.ensureDirsLocked(clean)
	return nil
}

func (b *fakeRemoteBackend) Rename(ctx context.Context, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	src, dst := b.style.Clean(from), b.style.Clean(to)
	node, ok := b.files[src]
	if !ok {
		return fs.ErrNotExist
	}
	if _, exists := b.files[dst]; exists {
		return workspace.ErrExists
	}
	if node.isDir && b.style.Within(src, dst) {
		return workspace.ErrIntoSelf
	}
	delete(b.files, src)
	b.files[dst] = node
	return nil
}

func (b *fakeRemoteBackend) Move(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	dst := b.style.Clean(dstDir)
	dirNode, ok := b.files[dst]
	if !ok || !dirNode.isDir {
		return nil, fs.ErrNotExist
	}
	var moved []string
	var errs []error
	for _, src := range srcs {
		clean := b.style.Clean(src)
		node, ok := b.files[clean]
		if !ok {
			errs = append(errs, fs.ErrNotExist)
			continue
		}
		target := b.style.Join(dst, b.style.Base(clean))
		if _, exists := b.files[target]; exists {
			errs = append(errs, workspace.ErrExists)
			continue
		}
		delete(b.files, clean)
		b.files[target] = node
		moved = append(moved, target)
	}
	return moved, errors.Join(errs...)
}

func (b *fakeRemoteBackend) Copy(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	dst := b.style.Clean(dstDir)
	dirNode, ok := b.files[dst]
	if !ok || !dirNode.isDir {
		return nil, fs.ErrNotExist
	}
	var copied []string
	var errs []error
	for _, src := range srcs {
		clean := b.style.Clean(src)
		node, ok := b.files[clean]
		if !ok {
			errs = append(errs, fs.ErrNotExist)
			continue
		}
		target := b.style.Join(dst, b.style.Base(clean))
		clone := *node
		clone.data = append([]byte(nil), node.data...)
		b.files[target] = &clone
		copied = append(copied, target)
	}
	return copied, errors.Join(errs...)
}

func (b *fakeRemoteBackend) Trash(ctx context.Context, paths []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var errs []error
	for _, p := range paths {
		clean := b.style.Clean(p)
		if _, ok := b.files[clean]; !ok {
			errs = append(errs, fs.ErrNotExist)
			continue
		}
		delete(b.files, clean)
	}
	return errors.Join(errs...)
}

func (b *fakeRemoteBackend) Readme(ctx context.Context) string {
	entries, err := b.List(ctx, b.root)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir && strings.EqualFold(e.Name, "README.md") {
			return e.Path
		}
	}
	return ""
}

func (b *fakeRemoteBackend) readNodeLocked(p string, node *memNode, target string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	if node.isDir {
		return workspace.FileReadResult{}, fsutil.ErrNotRegular
	}
	size := int64(len(node.data))
	if opts.HashOnly {
		return workspace.FileReadResult{
			Size:    size,
			ModTime: node.modTime,
			Sum:     sha256.Sum256(node.data),
			Target:  target,
			Mode:    node.mode,
		}, nil
	}
	if opts.ProbeMedia {
		if mk := workspace.ProbeMediaHeader(b.style.Ext(p), node.data); mk != workspace.FileMediaNone {
			return workspace.FileReadResult{
				Size:     size,
				ModTime:  node.modTime,
				Target:   target,
				ReadOnly: true,
				Media:    mk,
				Mode:     node.mode,
			}, nil
		}
	}
	if opts.MaxSize > 0 && size > opts.MaxSize {
		return workspace.FileReadResult{
			Size:     size,
			ModTime:  node.modTime,
			Target:   target,
			ReadOnly: true,
			TooLarge: true,
			Mode:     node.mode,
		}, nil
	}
	b.readBodyCalls++
	readOnly := (opts.ReadOnlyOver > 0 && size > opts.ReadOnlyOver) || (opts.CheckReadOnly && node.readOnly)
	return workspace.FileReadResult{
		Data:     append([]byte(nil), node.data...),
		Size:     size,
		ModTime:  node.modTime,
		Sum:      sha256.Sum256(node.data),
		Target:   target,
		ReadOnly: readOnly,
		Mode:     node.mode,
	}, nil
}

func (b *fakeRemoteBackend) ReadFile(ctx context.Context, p string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileReadResult{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	node, ok := b.files[clean]
	if !ok {
		return workspace.FileReadResult{}, fs.ErrNotExist
	}
	return b.readNodeLocked(clean, node, b.relTargetLocked(clean), opts)
}

func (b *fakeRemoteBackend) StatFile(ctx context.Context, p string) (workspace.FileStat, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileStat{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	node, ok := b.files[clean]
	if !ok {
		return workspace.FileStat{}, fs.ErrNotExist
	}
	return workspace.FileStat{
		Path:      clean,
		Target:    b.relTargetLocked(clean),
		Size:      int64(len(node.data)),
		ModTime:   node.modTime,
		IsDir:     node.isDir,
		IsRegular: !node.isDir,
		Mode:      node.mode,
		ReadOnly:  node.readOnly,
		Exists:    true,
	}, nil
}

func (b *fakeRemoteBackend) StatBatch(ctx context.Context, paths []string) (map[string]workspace.FileStat, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]workspace.FileStat, len(paths))
	for _, p := range paths {
		clean := b.style.Clean(p)
		node, ok := b.files[clean]
		if !ok {
			out[p] = workspace.FileStat{Path: p}
			continue
		}
		out[p] = workspace.FileStat{
			Path:      clean,
			Target:    b.relTargetLocked(clean),
			Size:      int64(len(node.data)),
			ModTime:   node.modTime,
			IsDir:     node.isDir,
			IsRegular: !node.isDir,
			Mode:      node.mode,
			ReadOnly:  node.readOnly,
			Exists:    true,
		}
	}
	return out, nil
}

func (b *fakeRemoteBackend) CheckFile(ctx context.Context, p string, expect workspace.FileStamp) (workspace.FileCheckResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileCheckResult{State: workspace.FileModified}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.checkCalls++
	clean := b.style.Clean(p)
	node, ok := b.files[clean]
	if !ok {
		return workspace.FileCheckResult{State: workspace.FileDeleted}, nil
	}
	if node.isDir {
		return workspace.FileCheckResult{State: workspace.FileModified}, fsutil.ErrNotRegular
	}
	target := b.relTargetLocked(clean)
	size := int64(len(node.data))
	if expect.Sum == ([32]byte{}) {
		cur := workspace.FileStamp{Size: size, ModTime: node.modTime, Target: target}
		if target == expect.Target && size == expect.Size && node.modTime.Equal(expect.ModTime) {
			return workspace.FileCheckResult{State: workspace.FileUnchanged, Current: cur}, nil
		}
		return workspace.FileCheckResult{State: workspace.FileModified, Current: cur}, nil
	}
	sum := sha256.Sum256(node.data)
	cur := workspace.FileStamp{Size: size, ModTime: node.modTime, Sum: sum, Target: target}
	if target != expect.Target || size != expect.Size || sum != expect.Sum {
		return workspace.FileCheckResult{State: workspace.FileModified, Current: cur}, nil
	}
	return workspace.FileCheckResult{State: workspace.FileUnchanged, Current: cur}, nil
}

func (b *fakeRemoteBackend) WriteFile(ctx context.Context, p string, data []byte, expect *workspace.FileStamp, opts workspace.WriteFileOptions) (workspace.FileStamp, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileStamp{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	target := b.relTargetLocked(clean)
	if expect != nil && expect.Target != "" && expect.Target != target {
		return workspace.FileStamp{}, workspace.ErrConflict
	}
	node, exists := b.files[clean]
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
			if node.isDir {
				return workspace.FileStamp{}, workspace.ErrConflict
			}
			size := int64(len(node.data))
			if !opts.Force && expect != nil && (size != expect.Size || sha256.Sum256(node.data) != expect.Sum) {
				return workspace.FileStamp{}, workspace.ErrConflict
			}
			if opts.MaxEditableSize > 0 && size > opts.MaxEditableSize {
				return workspace.FileStamp{}, workspace.ErrReadOnly
			}
			if opts.CheckReadOnly && node.readOnly {
				return workspace.FileStamp{}, errors.Join(workspace.ErrReadOnly, fs.ErrPermission)
			}
		}
	}
	b.ensureDirsLocked(b.style.Dir(clean))
	now := time.Unix(1_700_000_100, 0).UTC()
	perm := opts.Perm
	if perm == 0 {
		perm = 0o644
	}
	b.files[clean] = &memNode{
		data:    append([]byte(nil), data...),
		modTime: now,
		mode:    perm,
	}
	return workspace.FileStamp{
		Size:    int64(len(data)),
		ModTime: now,
		Sum:     sha256.Sum256(data),
		Target:  target,
	}, nil
}

func (b *fakeRemoteBackend) Watch(ctx context.Context, fn func([]workspace.Change)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.watchCtx = ctx
	b.watchFn = fn
	return nil
}

func (b *fakeRemoteBackend) emit(changes ...workspace.Change) {
	b.mu.Lock()
	fn := b.watchFn
	b.mu.Unlock()
	if fn != nil {
		fn(changes)
	}
}

func (b *fakeRemoteBackend) WatchDirs(dirs []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.watchDirsCalls = append(b.watchDirsCalls, slices.Clone(dirs))
}

func (b *fakeRemoteBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return b.closeErr
}

func (b *fakeRemoteBackend) ReadExternal(ctx context.Context, p string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileReadResult{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	node, ok := b.external[clean]
	if !ok {
		return workspace.FileReadResult{}, fs.ErrNotExist
	}
	return b.readNodeLocked(clean, node, "", opts)
}

func (b *fakeRemoteBackend) StatExternal(ctx context.Context, p string) (workspace.FileStat, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileStat{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := b.style.Clean(p)
	node, ok := b.external[clean]
	if !ok {
		return workspace.FileStat{}, fs.ErrNotExist
	}
	return workspace.FileStat{
		Path:      clean,
		Size:      int64(len(node.data)),
		ModTime:   node.modTime,
		IsDir:     node.isDir,
		IsRegular: !node.isDir,
		Mode:      node.mode,
		ReadOnly:  true,
		Exists:    true,
	}, nil
}

// nonExternalBackend wraps fakeRemoteBackend without implementing ExternalBackend.
type nonExternalBackend struct {
	workspace.Backend
}

func TestOpenRemoteValidationAndMetadata(t *testing.T) {
	backend := newFakeRemoteBackend("/remote-only/alice/repo")
	for _, tc := range []struct {
		name  string
		id    string
		root  string
		style fsutil.PathStyle
		b     workspace.Backend
		opts  workspace.Options
	}{
		{"empty id", "", "/remote-only/alice/repo", fsutil.POSIXStyle(), backend, workspace.Options{}},
		{"empty root", "ssh://dev/repo", "", fsutil.POSIXStyle(), backend, workspace.Options{}},
		{"relative root", "ssh://dev/repo", "relative/repo", fsutil.POSIXStyle(), backend, workspace.Options{}},
		{"windows root on posix", "ssh://dev/repo", `C:\repo`, fsutil.POSIXStyle(), backend, workspace.Options{}},
		{"nil backend", "ssh://dev/repo", "/remote-only/alice/repo", fsutil.POSIXStyle(), nil, workspace.Options{}},
		{"invalid exclude", "ssh://dev/repo", "/remote-only/alice/repo", fsutil.POSIXStyle(), backend, workspace.Options{Exclude: []string{"["}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := workspace.OpenRemote(tc.id, tc.root, tc.style, tc.b, tc.opts); err == nil {
				t.Fatalf("OpenRemote(%s) unexpectedly succeeded", tc.name)
			}
		})
	}

	ws, err := workspace.OpenRemote("ssh://dev-box/remote-only/alice/repo", "/remote-only/alice/repo/", fsutil.POSIXStyle(), backend, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if ws.ID() != "ssh://dev-box/remote-only/alice/repo" || ws.Root() != "/remote-only/alice/repo" || !ws.IsRemote() || !ws.Style().IsPOSIX() {
		t.Fatalf("remote metadata = (id=%q, root=%q, remote=%v, posix=%v)", ws.ID(), ws.Root(), ws.IsRemote(), ws.Style().IsPOSIX())
	}
	if _, _, err := ws.FileRoot("README.md"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("remote FileRoot = %v, want errors.ErrUnsupported", err)
	}

	localWS := fileWorkspace(t, workspace.Options{})
	if localWS.ID() != localWS.Root() || localWS.IsRemote() || localWS.Style().IsPOSIX() {
		t.Fatalf("local metadata = (id=%q, root=%q, remote=%v, posix=%v)", localWS.ID(), localWS.Root(), localWS.IsRemote(), localWS.Style().IsPOSIX())
	}
}

func TestRemoteWorkspaceFilesystemAndIO(t *testing.T) {
	const root = "/remote-only/alice/repo"
	backend := newFakeRemoteBackend(root)
	backend.putFile(root+"/README.md", []byte("# Hello\n"), false)
	backend.putFile(root+"/src/Main.go", []byte("package main\n"), false)
	backend.putFile(root+"/src/main.go", []byte("package lower\n"), false)
	backend.putFile(root+"/locked.txt", []byte("secret"), true)
	backend.putFile(root+"/build/out.tmp", []byte("temp"), false)
	backend.putFile(root+"/clip.mp4", []byte("\x00\x00\x00\x14ftypisom"), false)
	backend.putExternal("/usr/local/go/src/fmt/print.go", []byte("package fmt\n"))

	ws, err := workspace.OpenRemote("ssh://dev"+root, root, fsutil.POSIXStyle(), backend, workspace.Options{
		Exclude: []string{"build/**", "**/*.tmp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	// List respects excludes, sorting, and POSIX paths.
	entries, err := ws.List(".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if want := []string{"src", "clip.mp4", "locked.txt", "README.md"}; !slices.Equal(names, want) {
		t.Fatalf("List(.) = %v, want %v", names, want)
	}
	if got := ws.Readme(); got != root+"/README.md" {
		t.Fatalf("Readme() = %q, want %q", got, root+"/README.md")
	}

	// Case-sensitive POSIX paths and outside-workspace rejection.
	resUpper, err := ws.ReadFile(t.Context(), "src/Main.go", workspace.ReadFileOptions{})
	if err != nil || string(resUpper.Data) != "package main\n" || resUpper.Target != "src/Main.go" {
		t.Fatalf("ReadFile(src/Main.go) = %+v, %v", resUpper, err)
	}
	resLower, err := ws.ReadFile(t.Context(), root+"/src/main.go", workspace.ReadFileOptions{})
	if err != nil || string(resLower.Data) != "package lower\n" {
		t.Fatalf("ReadFile(src/main.go) = %+v, %v", resLower, err)
	}
	for _, outside := range []string{"../etc/passwd", "/etc/passwd", "/remote-only/ALICE/repo/README.md"} {
		if _, err := ws.ReadFile(t.Context(), outside, workspace.ReadFileOptions{}); !errors.Is(err, workspace.ErrOutsideWorkspace) || !errors.Is(err, fsutil.ErrOutside) {
			t.Errorf("ReadFile(%q) = %v, want ErrOutsideWorkspace+ErrOutside", outside, err)
		}
		if _, err := ws.StatFile(t.Context(), outside); !errors.Is(err, workspace.ErrOutsideWorkspace) {
			t.Errorf("StatFile(%q) = %v, want ErrOutsideWorkspace", outside, err)
		}
		if _, err := ws.WriteFile(t.Context(), outside, []byte("x"), nil, workspace.WriteFileOptions{CreateOnly: true}); !errors.Is(err, workspace.ErrOutsideWorkspace) {
			t.Errorf("WriteFile(%q) = %v, want ErrOutsideWorkspace", outside, err)
		}
	}

	// Media probe and size limits.
	mediaRes, err := ws.ReadFile(t.Context(), "clip.mp4", workspace.ReadFileOptions{MaxSize: 4, ProbeMedia: true})
	if err != nil || mediaRes.Media != workspace.FileMediaVideo || !mediaRes.ReadOnly || mediaRes.Data != nil {
		t.Fatalf("ReadFile media = %+v, %v", mediaRes, err)
	}
	tooLargeRes, err := ws.ReadFile(t.Context(), "README.md", workspace.ReadFileOptions{MaxSize: 2})
	if err != nil || !tooLargeRes.TooLarge || !tooLargeRes.ReadOnly || tooLargeRes.Data != nil {
		t.Fatalf("ReadFile too large = %+v, %v", tooLargeRes, err)
	}
	roRes, err := ws.ReadFile(t.Context(), "locked.txt", workspace.ReadFileOptions{CheckReadOnly: true})
	if err != nil || !roRes.ReadOnly {
		t.Fatalf("ReadFile read-only = %+v, %v", roRes, err)
	}

	// CheckFile computes hash on backend without transferring body bytes.
	beforeReads := backend.readBodyCalls
	chk, err := ws.CheckFile(t.Context(), "src/Main.go", workspace.FileStamp{
		Size: resUpper.Size, ModTime: resUpper.ModTime, Sum: resUpper.Sum, Target: resUpper.Target,
	})
	if err != nil || chk.State != workspace.FileUnchanged || backend.readBodyCalls != beforeReads || backend.checkCalls != 1 {
		t.Fatalf("CheckFile = (%+v, %v), readBodyCalls=%d->%d, checkCalls=%d", chk, err, beforeReads, backend.readBodyCalls, backend.checkCalls)
	}

	// StatBatch handles existing, missing, and outside-workspace paths cleanly.
	batch, err := ws.StatBatch(t.Context(), []string{"README.md", "missing.txt", "../outside"})
	if err != nil {
		t.Fatal(err)
	}
	if !batch["README.md"].Exists || !batch["README.md"].IsRegular || batch["missing.txt"].Exists || batch["../outside"].Exists {
		t.Fatalf("StatBatch = %+v", batch)
	}

	// WriteFile create, update, and conflict detection.
	createdStamp, err := ws.WriteFile(t.Context(), "new.txt", []byte("v1"), nil, workspace.WriteFileOptions{CreateOnly: true})
	if err != nil || createdStamp.Target != "new.txt" {
		t.Fatalf("WriteFile create = (%+v, %v)", createdStamp, err)
	}
	updatedStamp, err := ws.WriteFile(t.Context(), "new.txt", []byte("v2"), &createdStamp, workspace.WriteFileOptions{})
	if err != nil || updatedStamp.Size != 2 {
		t.Fatalf("WriteFile update = (%+v, %v)", updatedStamp, err)
	}
	if _, err := ws.WriteFile(t.Context(), "new.txt", []byte("stale"), &createdStamp, workspace.WriteFileOptions{}); !errors.Is(err, workspace.ErrConflict) {
		t.Fatalf("WriteFile stale = %v, want ErrConflict", err)
	}

	// Mutations: CreateDir, CreateFile, Rename, Move, Copy, Trash.
	if err := ws.CreateDir("dst"); err != nil {
		t.Fatal(err)
	}
	if err := ws.CreateFile("draft.txt"); err != nil {
		t.Fatal(err)
	}
	if err := ws.Rename("draft.txt", "renamed.txt"); err != nil {
		t.Fatal(err)
	}
	moved, err := ws.Move([]string{"renamed.txt", "../escape"}, "dst")
	if !errors.Is(err, workspace.ErrOutsideWorkspace) || !slices.Equal(moved, []string{root + "/dst/renamed.txt"}) {
		t.Fatalf("Move partial = (%v, %v)", moved, err)
	}
	copied, err := ws.Copy([]string{"README.md"}, "dst")
	if err != nil || !slices.Equal(copied, []string{root + "/dst/README.md"}) {
		t.Fatalf("Copy = (%v, %v)", copied, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := ws.CopyContext(canceled, []string{"README.md"}, "dst"); !errors.Is(err, context.Canceled) || len(got) != 0 {
		t.Fatalf("CopyContext(canceled) = (%v, %v), want ([], context.Canceled)", got, err)
	}
	copiedCtx, err := ws.CopyContext(t.Context(), []string{"README.md"}, "dst")
	if err != nil || !slices.Equal(copiedCtx, []string{root + "/dst/README.md"}) {
		t.Fatalf("CopyContext = (%v, %v)", copiedCtx, err)
	}
	if err := ws.Trash([]string{"dst/README.md", "../escape"}); !errors.Is(err, workspace.ErrOutsideWorkspace) {
		t.Fatalf("Trash partial = %v", err)
	}

	// External read-only file access on remote workspace.
	extRes, err := ws.ReadExternal(t.Context(), "/usr/local/go/src/fmt/print.go", workspace.ReadFileOptions{})
	if err != nil || string(extRes.Data) != "package fmt\n" || !extRes.ReadOnly || extRes.Target != "" {
		t.Fatalf("ReadExternal = (%+v, %v)", extRes, err)
	}
	extStat, err := ws.StatExternal(t.Context(), "/usr/local/go/src/fmt/print.go")
	if err != nil || !extStat.Exists || !extStat.ReadOnly || extStat.Target != "" {
		t.Fatalf("StatExternal = (%+v, %v)", extStat, err)
	}
	if _, err := ws.ReadExternal(t.Context(), "relative/file.go", workspace.ReadFileOptions{}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ReadExternal relative = %v, want fs.ErrInvalid", err)
	}

	// Backends without ExternalBackend reject ReadExternal/StatExternal cleanly.
	wsNoExt, err := workspace.OpenRemote("ssh://dev2"+root, root, fsutil.POSIXStyle(), nonExternalBackend{backend}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wsNoExt.ReadExternal(t.Context(), "/usr/local/go/src/fmt/print.go", workspace.ReadFileOptions{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("ReadExternal without ExternalBackend = %v, want ErrUnsupported", err)
	}
	if _, err := wsNoExt.StatExternal(t.Context(), "/usr/local/go/src/fmt/print.go"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("StatExternal without ExternalBackend = %v, want ErrUnsupported", err)
	}
}

func TestRemoteWorkspaceWatchBypassesLocalFS(t *testing.T) {
	const root = "/nonexistent-remote-host/project"
	backend := newFakeRemoteBackend(root)
	backend.closeErr = errors.New("backend closed")
	ws, err := workspace.OpenRemote("ssh://dev"+root, root, fsutil.POSIXStyle(), backend, workspace.Options{
		Exclude: []string{"build/**", "**/*.tmp"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// WatchDirs normalizes lexically without touching local OS filesystem.
	ws.WatchDirs([]string{"src", "./src", root + "/pkg", "../outside", "node_modules", "build/out"})
	backend.mu.Lock()
	gotDirs := slices.Clone(backend.watchDirsCalls)
	backend.mu.Unlock()
	wantDirs := []string{root + "/src", root + "/pkg"}
	if len(gotDirs) != 1 || !slices.Equal(gotDirs[0], wantDirs) {
		t.Fatalf("WatchDirs forwarded = %v, want [%v]", gotDirs, wantDirs)
	}

	batches := make(chan []workspace.Change, 4)
	if err := ws.Watch(t.Context(), func(changes []workspace.Change) {
		batches <- changes
	}); err != nil {
		t.Fatal(err)
	}
	if err := ws.Watch(t.Context(), func([]workspace.Change) {}); err == nil {
		t.Fatal("duplicate Watch succeeded")
	}

	backend.emit(
		workspace.Change{Op: workspace.Modified, Path: "src/app.go"},
		workspace.Change{Op: workspace.Removed, Path: root + "/src/app.go"},
		workspace.Change{Op: workspace.Created, Path: "node_modules/pkg/index.js"},
		workspace.Change{Op: workspace.Created, Path: ".git/objects/ab/cd"},
		workspace.Change{Op: workspace.Created, Path: "build/app.o"},
		workspace.Change{Op: workspace.Created, Path: "/etc/passwd"},
		workspace.Change{Op: workspace.Renamed, Path: "visible.go", OldPath: "hidden.tmp"},
		workspace.Change{Op: workspace.Renamed, Path: "now.tmp", OldPath: "was-visible.go"},
		workspace.Change{Op: workspace.Degraded},
	)

	select {
	case got := <-batches:
		want := []workspace.Change{
			{Op: workspace.Removed, Path: root + "/src/app.go"},
			{Op: workspace.Created, Path: root + "/visible.go"},
			{Op: workspace.Removed, Path: root + "/was-visible.go"},
			{Op: workspace.Degraded},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("remote watch batch = %+v, want %+v", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for remote watch batch")
	}

	// Close from inside a callback must not deadlock and must propagate closeErr.
	ws2, err := workspace.OpenRemote("ssh://dev2"+root, root, fsutil.POSIXStyle(), newFakeRemoteBackend(root), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	b2 := newFakeRemoteBackend(root)
	b2.closeErr = errors.New("remote close err")
	_ = ws2.Close()
	ws2, err = workspace.OpenRemote("ssh://dev2"+root, root, fsutil.POSIXStyle(), b2, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	closedCh := make(chan error, 1)
	if err := ws2.Watch(t.Context(), func([]workspace.Change) {
		closedCh <- ws2.Close()
	}); err != nil {
		t.Fatal(err)
	}
	b2.emit(workspace.Change{Op: workspace.Created, Path: "trigger.go"})
	select {
	case cerr := <-closedCh:
		if !errors.Is(cerr, b2.closeErr) {
			t.Fatalf("Close from callback = %v, want %v", cerr, b2.closeErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close from remote callback deadlocked")
	}
	if err := ws2.Watch(t.Context(), func([]workspace.Change) {}); err == nil {
		t.Fatal("Watch after Close succeeded")
	}
	if err := ws.Close(); !errors.Is(err, backend.closeErr) {
		t.Fatalf("ws.Close() = %v, want %v", err, backend.closeErr)
	}
}

func TestLocalWorkspaceHighLevelIO(t *testing.T) {
	ws := fileWorkspace(t, workspace.Options{})
	writeWorkspaceFile(t, ws.Root(), "hello.txt", "hello world")
	if err := ws.CreateDir("sub"); err != nil {
		t.Fatal(err)
	}

	res, err := ws.ReadFile(t.Context(), "hello.txt", workspace.ReadFileOptions{CheckReadOnly: true})
	if err != nil || string(res.Data) != "hello world" || res.Target != "hello.txt" || res.ReadOnly {
		t.Fatalf("ReadFile = (%+v, %v)", res, err)
	}
	hashRes, err := ws.ReadFile(t.Context(), "hello.txt", workspace.ReadFileOptions{HashOnly: true})
	if err != nil || hashRes.Data != nil || hashRes.Sum != res.Sum || hashRes.Size != res.Size {
		t.Fatalf("ReadFile(HashOnly) = (%+v, %v)", hashRes, err)
	}

	st, err := ws.StatFile(t.Context(), "hello.txt")
	if err != nil || !st.Exists || !st.IsRegular || st.IsDir || st.Size != 11 {
		t.Fatalf("StatFile = (%+v, %v)", st, err)
	}
	batch, err := ws.StatBatch(t.Context(), []string{"hello.txt", "sub", "missing.txt", "../outside"})
	if err != nil {
		t.Fatal(err)
	}
	if !batch["hello.txt"].IsRegular || !batch["sub"].IsDir || batch["missing.txt"].Exists || batch["../outside"].Exists {
		t.Fatalf("StatBatch = %+v", batch)
	}

	stamp := workspace.FileStamp{Size: res.Size, ModTime: res.ModTime, Sum: res.Sum, Target: res.Target}
	chk, err := ws.CheckFile(t.Context(), "hello.txt", stamp)
	if err != nil || chk.State != workspace.FileUnchanged {
		t.Fatalf("CheckFile unchanged = (%+v, %v)", chk, err)
	}
	newStamp, err := ws.WriteFile(t.Context(), "hello.txt", []byte("updated"), &stamp, workspace.WriteFileOptions{})
	if err != nil || newStamp.Size != 7 {
		t.Fatalf("WriteFile update = (%+v, %v)", newStamp, err)
	}
	chk, err = ws.CheckFile(t.Context(), "hello.txt", stamp)
	if err != nil || chk.State != workspace.FileModified {
		t.Fatalf("CheckFile modified = (%+v, %v)", chk, err)
	}
	if err := os.Remove(filepath.Join(ws.Root(), "hello.txt")); err != nil {
		t.Fatal(err)
	}
	chk, err = ws.CheckFile(t.Context(), "hello.txt", newStamp)
	if err != nil || chk.State != workspace.FileDeleted {
		t.Fatalf("CheckFile deleted = (%+v, %v)", chk, err)
	}

	// Local workspaces do not expose ReadExternal / StatExternal.
	if _, err := ws.ReadExternal(t.Context(), filepath.Join(t.TempDir(), "x.txt"), workspace.ReadFileOptions{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("local ReadExternal = %v, want ErrUnsupported", err)
	}
	if _, err := ws.StatExternal(t.Context(), filepath.Join(t.TempDir(), "x.txt")); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("local StatExternal = %v, want ErrUnsupported", err)
	}
}
