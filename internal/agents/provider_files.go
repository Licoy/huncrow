package agents

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// The UI can report an unavailable workspace separately from a closed file,
// and compare and edit a buffer in the same main-thread operation.
type providerEditor interface {
	OpenProviderDocument(ctx context.Context, path string) (string, bool, error)
	ApplyProviderEdit(ctx context.Context, path, expected, content string) error
}

type providerFile struct {
	*providerChat
	name string // Clean, relative to root.
	path string // Absolute, used only with the editor and UI.
}

// Reject symlinks before consulting editor buffers too. All actual disk access
// stays rooted even if a path component is swapped after validation.
func (p *providerChat) file(name string) (providerFile, error) {
	if len(name) > 4096 || !filepath.IsLocal(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return providerFile{}, fsutil.ErrOutside
	}
	for part := range strings.SplitSeq(filepath.ToSlash(name), "/") {
		if part == ".." {
			return providerFile{}, fsutil.ErrOutside
		}
	}
	f := providerFile{providerChat: p, name: filepath.Clean(name), path: filepath.Join(p.root.Name(), name)}
	var prefix string
	for part := range strings.SplitSeq(filepath.ToSlash(f.name), "/") {
		prefix = filepath.Join(prefix, part)
		info, err := p.root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return providerFile{}, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return providerFile{}, fsutil.ErrOutside
		}
	}
	return f, nil
}

func checkProviderText(text string) error {
	if len(text) > maxEmbeddedFileBytes {
		return ErrProviderFileTooLarge
	}
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return ErrProviderInvalidText
	}
	return nil
}

const providerDirectoryLimit = 256

var errProviderDirectoryLimit = errors.New("agents: directory exceeds 256 entries")

func (f providerFile) list() (_ string, err error) {
	info, err := f.root.Lstat(f.name)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errProviderArgs
	}
	root, err := f.root.OpenRoot(f.name)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	dir, err := root.Open(".")
	if err != nil {
		return "", err
	}
	entries, err := dir.ReadDir(providerDirectoryLimit + 1)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err := errors.Join(err, dir.Close()); err != nil {
		return "", err
	}
	if len(entries) > providerDirectoryLimit {
		return "", errProviderDirectoryLimit
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(names, "\n"), nil
}

type providerSnapshot struct {
	info fs.FileInfo
	text string
	open bool
}

func (snap providerSnapshot) exists() bool { return snap.info != nil || snap.open }

func (snap providerSnapshot) matches(now providerSnapshot) bool {
	if snap.text != now.text || snap.open != now.open {
		return false
	}
	if snap.info == nil || now.info == nil {
		return snap.info == nil && now.info == nil
	}
	return os.SameFile(snap.info, now.info) && snap.info.Mode() == now.info.Mode() &&
		snap.info.Size() == now.info.Size() && snap.info.ModTime().Equal(now.info.ModTime())
}

func (f providerFile) snapshot(ctx context.Context) (providerSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return providerSnapshot{}, err
	}
	info, err := f.root.Lstat(f.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return providerSnapshot{}, err
	}
	if info != nil && !info.Mode().IsRegular() {
		return providerSnapshot{}, fsutil.ErrNotRegular
	}
	host := f.service.opts.Host
	if editor, ok := host.(providerEditor); ok {
		text, open, err := editor.OpenProviderDocument(ctx, f.path)
		if err != nil {
			return providerSnapshot{}, err
		}
		if open {
			return providerSnapshot{info: info, text: text, open: true}, checkProviderText(text)
		}
	} else if host != nil {
		if text, open := host.OpenDocument(f.path); open {
			return providerSnapshot{info: info, text: text, open: true}, checkProviderText(text)
		}
	}
	if info == nil {
		return providerSnapshot{}, nil
	}
	return f.disk()
}

func (f providerFile) disk() (providerSnapshot, error) {
	file, info, err := fsutil.OpenRegular(f.root, f.name)
	if err != nil {
		return providerSnapshot{}, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxEmbeddedFileBytes+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return providerSnapshot{}, err
	}
	text := string(data)
	return providerSnapshot{info: info, text: text}, checkProviderText(text)
}

func (f providerFile) read(ctx context.Context) (string, error) {
	current, err := f.snapshot(ctx)
	if err != nil {
		return "", err
	}
	if !current.exists() {
		return "", fs.ErrNotExist
	}
	return current.text, nil
}

func (f providerFile) apply(ctx context.Context, before providerSnapshot, content string) error {
	if _, err := f.providerChat.file(f.name); err != nil {
		return errors.Join(ErrProviderFileChanged, err)
	}
	current, err := f.snapshot(ctx)
	if err != nil {
		return err
	}
	if !before.matches(current) {
		return ErrProviderFileChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if before.open {
		editor, ok := f.service.opts.Host.(providerEditor)
		if !ok {
			return ErrProviderPermissionDenied
		}
		return editor.ApplyProviderEdit(ctx, f.path, before.text, content)
	}
	return f.publish(ctx, before, content)
}

func (f providerFile) publish(ctx context.Context, before providerSnapshot, content string) (err error) {
	parent := filepath.Dir(f.name)
	if !before.exists() {
		if err := f.root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	dir, err := f.root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	_, err = fsutil.WriteRootAtomic(dir, filepath.Base(f.name), []byte(content), fsutil.AtomicWriteOptions{
		Perm: 0o644, NoReplace: !before.exists(),
		BeforeCommit: func() error {
			// This runs under fsutil's publication lock. Never wait for the UI here.
			if before.exists() {
				current, err := f.disk()
				if err != nil {
					return errors.Join(ErrProviderFileChanged, err)
				}
				if !before.matches(current) {
					return ErrProviderFileChanged
				}
			}
			return ctx.Err()
		},
	})
	if errors.Is(err, fs.ErrExist) || errors.Is(err, fsutil.ErrDestinationChanged) {
		return errors.Join(ErrProviderFileChanged, err)
	}
	return err
}
