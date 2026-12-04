package snippets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

const maxRemoteSnippetFileSize int64 = 4 << 20

func snippetDirectory(d Dirs, level Level) (string, error) {
	if level == LevelProject && d.isRemoteProject() {
		dir := d.ProjectDir()
		if dir == "" {
			return "", ErrNoProject
		}
		return d.Workspace.Style().Clean(dir), nil
	}
	dir := d.LevelDir(level)
	if dir != "" {
		return filepath.Abs(dir)
	}
	switch level {
	case LevelBuiltin:
		return "", ErrReadOnly
	case LevelProject:
		return "", ErrNoProject
	default:
		return "", fmt.Errorf("snippet directory unavailable for level %d: %w", level, fs.ErrInvalid)
	}
}

func openSnippetDir(d Dirs, level Level, create bool) (*os.Root, error) {
	dir, err := snippetDirectory(d, level)
	if err != nil {
		return nil, err
	}
	if level == LevelUser {
		return openUserSnippetDir(dir, create)
	}
	parent, err := openProjectSnippetParent(filepath.Dir(dir), create)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return openProjectSnippetComponent(parent, filepath.Base(dir), create)
}

func openProjectSnippetParent(dir string, create bool) (*os.Root, error) {
	workspace := filepath.Dir(dir)
	if create {
		if err := os.MkdirAll(workspace, 0o755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openProjectSnippetComponent(root, filepath.Base(dir), create)
}

func openUserSnippetDir(path string, create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open snippets directory", Path: path, Err: fs.ErrInvalid}
	}
	return checkOpenDir(info, func() (*os.Root, error) { return os.OpenRoot(path) })
}

func openProjectSnippetComponent(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open snippets directory", Path: filepath.Join(parent.Name(), name), Err: fs.ErrInvalid}
	}
	return checkOpenDir(info, func() (*os.Root, error) { return parent.OpenRoot(name) })
}

func checkOpenDir(want fs.FileInfo, open func() (*os.Root, error)) (*os.Root, error) {
	root, err := open()
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err == nil && !os.SameFile(want, info) {
		err = fsutil.ErrDestinationChanged
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}

func readSnippetFile(root *os.Root, name string) ([]byte, fs.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, &fs.PathError{Op: "read snippet file", Path: name, Err: fsutil.ErrNotRegular}
	}
	file, opened, err := fsutil.OpenRegular(root, name)
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, nil, errors.Join(fsutil.ErrDestinationChanged, file.Close())
	}
	data, err := io.ReadAll(file)
	return data, info, errors.Join(err, file.Close())
}

type snippetFile struct {
	path  string
	level Level
	root  *os.Root
	info  fs.FileInfo // nil when the local file doesn't exist
	ws    *workspace.Workspace
	stamp *workspace.FileStamp // nil when the remote file doesn't exist
	doc   document
}

func (f snippetFile) hasBacking() bool {
	return f.root != nil || f.ws != nil
}

type snippetWriteResult struct {
	info  fs.FileInfo
	stamp *workspace.FileStamp
}

var errInvalidSnippetDocument = errors.New("invalid snippets file")

func openSnippetFile(d Dirs, level Level, path string) (snippetFile, error) {
	return openSnippetFileCtx(context.Background(), d, level, path)
}

func openSnippetFileCtx(ctx context.Context, d Dirs, level Level, path string) (snippetFile, error) {
	if level == LevelProject && d.isRemoteProject() {
		return openRemoteSnippetFile(ctx, d.Workspace, path)
	}
	file := snippetFile{path: path, level: level}
	root, err := openSnippetDir(d, level, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return snippetFile{}, err
	}
	source := []byte("{\n}\n")
	if root != nil {
		file.root = root
		data, info, err := readSnippetFile(root, filepath.Base(path))
		switch {
		case err == nil:
			source, file.info = data, info
		case !errors.Is(err, fs.ErrNotExist):
			return snippetFile{}, errors.Join(err, root.Close())
		}
	}
	file.doc, err = parseDocument(source)
	if err != nil {
		return snippetFile{}, errors.Join(fmt.Errorf("%w: %w", errInvalidSnippetDocument, err), file.close())
	}
	return file, nil
}

func openRemoteSnippetFile(ctx context.Context, ws *workspace.Workspace, path string) (snippetFile, error) {
	file := snippetFile{path: path, level: LevelProject, ws: ws}
	source := []byte("{\n}\n")
	res, err := ws.ReadFile(ctx, path, workspace.ReadFileOptions{MaxSize: maxRemoteSnippetFileSize})
	switch {
	case err == nil:
		if res.TooLarge {
			return snippetFile{}, errors.New("snippet file too large")
		}
		source = res.Data
		stamp := workspace.FileStamp{Size: res.Size, ModTime: res.ModTime, Sum: res.Sum, Target: res.Target}
		file.stamp = &stamp
	case errors.Is(err, fs.ErrNotExist):
	default:
		return snippetFile{}, err
	}
	file.doc, err = parseDocument(source)
	if err != nil {
		return snippetFile{}, fmt.Errorf("%w: %w", errInvalidSnippetDocument, err)
	}
	return file, nil
}

func (f snippetFile) close() error {
	if f.root != nil {
		return f.root.Close()
	}
	return nil
}

func (f snippetFile) check() error {
	return f.checkCtx(context.Background())
}

func (f snippetFile) checkCtx(ctx context.Context) error {
	if f.ws != nil {
		res, err := f.ws.ReadFile(ctx, f.path, workspace.ReadFileOptions{MaxSize: maxRemoteSnippetFileSize})
		if errors.Is(err, fs.ErrNotExist) {
			if f.stamp == nil {
				return nil
			}
			return ErrConflict
		}
		if err != nil {
			if errors.Is(err, fsutil.ErrNotRegular) {
				return errors.Join(ErrConflict, err)
			}
			return err
		}
		if f.stamp == nil || res.Sum != f.stamp.Sum || !bytes.Equal(f.doc.source, res.Data) {
			return ErrConflict
		}
		return nil
	}
	current, info, err := readSnippetFile(f.root, filepath.Base(f.path))
	if errors.Is(err, fs.ErrNotExist) {
		if f.info == nil {
			return nil
		}
		return ErrConflict
	}
	if errors.Is(err, fsutil.ErrNotRegular) || errors.Is(err, fsutil.ErrDestinationChanged) {
		return errors.Join(ErrConflict, err)
	}
	if err != nil {
		return err
	}
	if f.info == nil || !os.SameFile(f.info, info) || !bytes.Equal(f.doc.source, current) {
		return ErrConflict
	}
	return nil
}

func (f snippetFile) write(ctx context.Context, data []byte, alsoCheck func() error) (snippetWriteResult, error) {
	if f.ws != nil {
		if err := ctx.Err(); err != nil {
			return snippetWriteResult{}, err
		}
		if err := f.checkCtx(ctx); err != nil {
			return snippetWriteResult{}, err
		}
		if alsoCheck != nil {
			if err := alsoCheck(); err != nil {
				return snippetWriteResult{}, err
			}
		}
		dir := f.ws.Style().Dir(f.path)
		if err := f.ws.CreateDir(dir); err != nil && !errors.Is(err, workspace.ErrExists) && !errors.Is(err, fs.ErrExist) {
			return snippetWriteResult{}, err
		}
		stamp, err := f.ws.WriteFile(ctx, f.path, data, f.stamp, workspace.WriteFileOptions{
			Perm:       0o644,
			CreateOnly: f.stamp == nil,
		})
		if errors.Is(err, workspace.ErrConflict) || (f.stamp == nil && errors.Is(err, fs.ErrExist)) {
			return snippetWriteResult{}, errors.Join(ErrConflict, err)
		}
		if err != nil {
			return snippetWriteResult{}, err
		}
		return snippetWriteResult{stamp: &stamp}, nil
	}
	mode := fs.FileMode(0o600)
	if f.level == LevelProject {
		mode = 0o644
	}
	info, err := fsutil.WriteRootAtomic(f.root, filepath.Base(f.path), data, fsutil.AtomicWriteOptions{
		Perm:      mode,
		NoReplace: f.info == nil,
		BeforeCommit: func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := f.checkCtx(ctx); err != nil {
				return err
			}
			if alsoCheck != nil {
				return alsoCheck()
			}
			return nil
		},
	})
	if errors.Is(err, fsutil.ErrDestinationChanged) || f.info == nil && errors.Is(err, fs.ErrExist) {
		return snippetWriteResult{info: info}, errors.Join(ErrConflict, err)
	}
	return snippetWriteResult{info: info}, err
}

func (target snippetFile) moveFrom(ctx context.Context, source snippetFile, index int, added, removed []byte) error {
	written, err := target.write(ctx, added, func() error { return source.checkCtx(ctx) })
	if err != nil {
		return errors.Join(err, target.rollback(ctx, source, index, written, added))
	}
	published := target
	published.info, published.stamp, published.doc.source = written.info, written.stamp, added
	if _, err := source.write(ctx, removed, func() error { return published.checkCtx(ctx) }); err != nil {
		return errors.Join(err, target.rollback(ctx, source, index, written, added))
	}
	return nil
}

// Atomic writes can report errors after publication. Revert only the exact
// staged file while the source still contains the original snippet.
func (target snippetFile) rollback(ctx context.Context, source snippetFile, index int, staged snippetWriteResult, added []byte) error {
	if target.ws != nil {
		if staged.stamp == nil {
			return nil
		}
		res, err := target.ws.ReadFile(context.WithoutCancel(ctx), target.path, workspace.ReadFileOptions{MaxSize: maxRemoteSnippetFileSize})
		if errors.Is(err, fs.ErrNotExist) || (err == nil && res.Sum != staged.stamp.Sum) {
			return nil
		}
		if err == nil && !bytes.Equal(res.Data, added) {
			err = ErrConflict
		}
		if err != nil {
			return fmt.Errorf("verify rollback of %q: %w", target.path, err)
		}
		original := target.doc.source
		target.doc.source, target.stamp = res.Data, staged.stamp
		if _, err := target.write(context.WithoutCancel(ctx), original, func() error {
			return source.checkSnippet(context.WithoutCancel(ctx), index)
		}); err != nil {
			return fmt.Errorf("restore %q: %w", target.path, err)
		}
		return nil
	}
	if staged.info == nil {
		return nil
	}
	name := filepath.Base(target.path)
	current, info, err := readSnippetFile(target.root, name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(info, staged.info) {
		return nil
	}
	if err == nil && !bytes.Equal(current, added) {
		err = ErrConflict
	}
	if err != nil {
		return fmt.Errorf("verify rollback of %q: %w", target.path, err)
	}
	// An initially missing target uses the empty document as its original.
	// Publishing it with the same checks avoids deleting a concurrent edit.
	original := target.doc.source
	target.doc.source, target.info = current, info
	if _, err := target.write(context.WithoutCancel(ctx), original, func() error {
		return source.checkSnippet(context.WithoutCancel(ctx), index)
	}); err != nil {
		return fmt.Errorf("restore %q: %w", target.path, err)
	}
	return nil
}

func (f snippetFile) checkSnippet(ctx context.Context, index int) error {
	property := f.doc.properties[index]
	original, err := decodeSnippet(property.name, property.value, f.level, f.path)
	if err != nil {
		return err
	}
	var current []byte
	if f.ws != nil {
		res, readErr := f.ws.ReadFile(ctx, f.path, workspace.ReadFileOptions{MaxSize: maxRemoteSnippetFileSize})
		current, err = res.Data, readErr
	} else {
		current, _, err = readSnippetFile(f.root, filepath.Base(f.path))
	}
	if err == nil {
		f.doc, err = parseDocument(current)
	}
	if err == nil {
		_, err = f.previous(original)
	}
	if err != nil {
		return fmt.Errorf("cannot confirm original snippet in %q: %w", f.path, err)
	}
	return nil
}
