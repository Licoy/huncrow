package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

const defaultNewFileMode fs.FileMode = 0o644

func (b *localBackend) ReadFile(ctx context.Context, path string, opts ReadFileOptions) (_ FileReadResult, err error) {
	if err := ctx.Err(); err != nil {
		return FileReadResult{}, err
	}
	opts, err = normalizeReadFileOptions(opts)
	if err != nil {
		return FileReadResult{}, err
	}
	p, err := b.fileRoot(path)
	if err != nil {
		return FileReadResult{}, err
	}
	defer func() { err = errors.Join(err, p.close()) }()
	root, name, target := p.root, p.name, p.target

	if opts.HashOnly {
		file, info, oerr := fsutil.OpenRegular(root, name)
		if oerr != nil {
			return FileReadResult{}, oerr
		}
		defer func() { err = errors.Join(err, file.Close()) }()
		hash := sha256.New()
		size, cerr := io.Copy(hash, file)
		if cerr != nil {
			return FileReadResult{}, cerr
		}
		return FileReadResult{
			Size:    size,
			ModTime: info.ModTime(),
			Sum:     [32]byte(hash.Sum(nil)),
			Target:  target,
			Mode:    info.Mode(),
		}, nil
	}

	var mediaKind FileMediaKind
	var mediaMatch func([]byte) bool
	if opts.ProbeMedia {
		mediaKind, mediaMatch = mediaFormatForExt(strings.ToLower(filepath.Ext(path)))
	}

	statInfo, err := root.Stat(name)
	if err != nil {
		return FileReadResult{}, err
	}
	if !statInfo.Mode().IsRegular() {
		return FileReadResult{}, fmt.Errorf("%w: %s", fsutil.ErrNotRegular, target)
	}
	if mediaMatch == nil && statInfo.Size() > opts.MaxSize {
		return FileReadResult{
			Size:     statInfo.Size(),
			ModTime:  statInfo.ModTime(),
			Target:   target,
			ReadOnly: true,
			TooLarge: true,
			Mode:     statInfo.Mode(),
		}, nil
	}

	file, info, err := fsutil.OpenRegular(root, name)
	if err != nil {
		return FileReadResult{}, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()

	if mediaMatch != nil {
		var header [mediaHeaderSize]byte
		n, rerr := file.ReadAt(header[:], 0)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return FileReadResult{}, rerr
		}
		if mediaMatch(header[:n]) {
			return FileReadResult{
				Size:     info.Size(),
				ModTime:  info.ModTime(),
				Target:   target,
				ReadOnly: true,
				Media:    mediaKind,
				Mode:     info.Mode(),
			}, nil
		}
	}

	if info.Size() > opts.MaxSize {
		return FileReadResult{
			Size:     info.Size(),
			ModTime:  info.ModTime(),
			Target:   target,
			ReadOnly: true,
			TooLarge: true,
			Mode:     info.Mode(),
		}, nil
	}

	if opts.ContentProbe != nil {
		head := make([]byte, min(info.Size(), ContentProbeSize))
		n, rerr := file.ReadAt(head, 0)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return FileReadResult{}, rerr
		}
		if opts.ContentProbe(head[:n]) {
			return FileReadResult{
				Size:     info.Size(),
				ModTime:  info.ModTime(),
				Target:   target,
				ReadOnly: true,
				Rejected: true,
				Mode:     info.Mode(),
			}, nil
		}
	}

	readLimit := opts.MaxSize
	if readLimit < math.MaxInt64 {
		readLimit++
	}
	data, err := io.ReadAll(io.LimitReader(file, readLimit))
	if err != nil {
		return FileReadResult{}, err
	}
	if int64(len(data)) > opts.MaxSize {
		if refreshed, serr := file.Stat(); serr == nil {
			info = refreshed
		} else {
			return FileReadResult{}, serr
		}
		return FileReadResult{
			Size:     info.Size(),
			ModTime:  info.ModTime(),
			Target:   target,
			ReadOnly: true,
			TooLarge: true,
			Mode:     info.Mode(),
		}, nil
	}

	size := int64(len(data))
	readOnly := opts.ReadOnlyOver > 0 && size > opts.ReadOnlyOver
	if !readOnly && opts.CheckReadOnly {
		readOnly, err = readOnlyRootFile(root, name, info.Mode())
		if err != nil {
			return FileReadResult{}, err
		}
	}
	return FileReadResult{
		Data:     data,
		Size:     size,
		ModTime:  info.ModTime(),
		Sum:      sha256.Sum256(data),
		Target:   target,
		ReadOnly: readOnly,
		Mode:     info.Mode(),
	}, nil
}

func (b *localBackend) StatFile(ctx context.Context, path string) (_ FileStat, err error) {
	if err := ctx.Err(); err != nil {
		return FileStat{}, err
	}
	p, err := b.fileRoot(path)
	if err != nil {
		return FileStat{}, err
	}
	defer func() { err = errors.Join(err, p.close()) }()
	return b.statInRoot(p, path)
}

func (b *localBackend) StatBatch(ctx context.Context, paths []string) (map[string]FileStat, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := make(map[string]FileStat, len(paths))
	if len(paths) == 0 {
		return result, nil
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st, serr := b.StatFile(ctx, path)
		if serr != nil {
			st = FileStat{Path: path}
		}
		result[path] = st
	}
	return result, nil
}

func (b *localBackend) statInRoot(p place, input string) (FileStat, error) {
	info, err := p.root.Stat(p.name)
	if err != nil {
		return FileStat{}, err
	}
	target := p.target
	canonical := filepath.Join(b.root, target)
	isSymlink := false
	if rel, rerr := b.fileRelative(input); rerr == nil {
		if entry, eerr := b.entryPlace(input); eerr == nil {
			if linfo, lerr := entry.root.Lstat(entry.name); lerr == nil {
				isSymlink = linfo.Mode()&fs.ModeSymlink != 0
				canonical = filepath.Join(b.root, filepath.Clean(rel))
			}
			_ = entry.close()
		}
	}
	return FileStat{
		Path:      canonical,
		Target:    target,
		Size:      info.Size(),
		ModTime:   info.ModTime(),
		IsDir:     info.IsDir(),
		IsRegular: info.Mode().IsRegular(),
		IsSymlink: isSymlink,
		Mode:      info.Mode(),
		ReadOnly:  info.Mode().IsRegular() && info.Mode().Perm()&0o222 == 0,
		Exists:    true,
	}, nil
}

func (b *localBackend) CheckFile(ctx context.Context, path string, expect FileStamp) (_ FileCheckResult, err error) {
	if err := ctx.Err(); err != nil {
		return FileCheckResult{State: FileModified}, err
	}
	p, err := b.fileRoot(path)
	if errors.Is(err, fs.ErrNotExist) {
		return FileCheckResult{State: FileDeleted}, nil
	}
	if err != nil {
		return FileCheckResult{State: FileModified}, err
	}
	defer func() { err = errors.Join(err, p.close()) }()
	root, name, target := p.root, p.name, p.target

	if expect.Sum == ([32]byte{}) {
		info, lerr := root.Lstat(name)
		if errors.Is(lerr, fs.ErrNotExist) {
			return FileCheckResult{State: FileDeleted}, nil
		}
		if lerr != nil {
			return FileCheckResult{State: FileModified}, lerr
		}
		current := FileStamp{Size: info.Size(), ModTime: info.ModTime(), Target: target}
		if target == expect.Target && info.Mode().IsRegular() &&
			info.Size() == expect.Size && info.ModTime().Equal(expect.ModTime) {
			return FileCheckResult{State: FileUnchanged, Current: current}, nil
		}
		return FileCheckResult{State: FileModified, Current: current}, nil
	}

	file, info, oerr := fsutil.OpenRegular(root, name)
	if errors.Is(oerr, fs.ErrNotExist) {
		return FileCheckResult{State: FileDeleted}, nil
	}
	if oerr != nil {
		return FileCheckResult{State: FileModified}, oerr
	}
	defer func() { err = errors.Join(err, file.Close()) }()

	if target != expect.Target || info.Size() != expect.Size {
		return FileCheckResult{
			State:   FileModified,
			Current: FileStamp{Size: info.Size(), ModTime: info.ModTime(), Target: target},
		}, nil
	}

	hash := sha256.New()
	size, cerr := io.Copy(hash, file)
	if cerr != nil {
		return FileCheckResult{State: FileModified}, cerr
	}
	sum := [32]byte(hash.Sum(nil))
	current := FileStamp{Size: size, ModTime: info.ModTime(), Sum: sum, Target: target}
	if size != expect.Size || sum != expect.Sum {
		return FileCheckResult{State: FileModified, Current: current}, nil
	}
	return FileCheckResult{State: FileUnchanged, Current: current}, nil
}

func (b *localBackend) WriteFile(ctx context.Context, path string, data []byte, expect *FileStamp, opts WriteFileOptions) (_ FileStamp, err error) {
	if err := ctx.Err(); err != nil {
		return FileStamp{}, err
	}
	p, err := b.fileRoot(path)
	if err != nil {
		return FileStamp{}, err
	}
	defer func() { err = errors.Join(err, p.close()) }()
	target := p.target

	createOnly := opts.CreateOnly || (expect == nil && !opts.Force)
	if !matchesLocalWriteTarget(b.root, path, target, expect, createOnly) {
		return FileStamp{}, ErrConflict
	}

	parent, name := filepath.Dir(p.name), filepath.Base(p.name)
	dir, err := p.root.OpenRoot(parent)
	if err != nil {
		return FileStamp{}, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()

	locked, err := dir.Open(".")
	if err != nil {
		return FileStamp{}, err
	}
	defer func() { err = errors.Join(err, locked.Close()) }()

	unlock, err := fsutil.LockDirectory(locked)
	if err != nil {
		return FileStamp{}, err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	expectedParent, err := locked.Stat()
	if err != nil {
		return FileStamp{}, err
	}

	perm := opts.Perm
	if perm == 0 {
		perm = defaultNewFileMode
	}
	written, err := fsutil.WriteRootAtomic(dir, name, data, fsutil.AtomicWriteOptions{
		Perm:      perm,
		NoReplace: createOnly,
		BeforeCommit: func() error {
			if err := b.checkWriteCommit(dir, path, name, target, expectedParent, expect, opts, createOnly); err != nil {
				return err
			}
			return ctx.Err()
		},
	})
	if err != nil {
		if errors.Is(err, fsutil.ErrDestinationChanged) || errors.Is(err, fs.ErrExist) {
			return FileStamp{}, errors.Join(ErrConflict, err)
		}
		return FileStamp{}, err
	}
	return FileStamp{
		Size:    int64(len(data)),
		ModTime: written.ModTime(),
		Sum:     sha256.Sum256(data),
		Target:  target,
	}, nil
}

func (b *localBackend) checkWriteCommit(
	dir *os.Root,
	inputPath, name, target string,
	expectedParent fs.FileInfo,
	expect *FileStamp,
	opts WriteFileOptions,
	createOnly bool,
) (err error) {
	current, err := b.fileRoot(inputPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, current.close()) }()
	if current.target != target {
		return ErrConflict
	}
	parentInfo, err := current.root.Stat(filepath.Dir(current.name))
	if err != nil {
		return err
	}
	if !os.SameFile(parentInfo, expectedParent) {
		return ErrConflict
	}

	if createOnly {
		_, err := dir.Lstat(name)
		if err == nil {
			return fs.ErrExist
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}

	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if opts.Force {
			return nil
		}
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrConflict
	}

	file, opened, err := fsutil.OpenRegular(dir, name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if !os.SameFile(info, opened) {
		return ErrConflict
	}

	if err := checkExistingForWrite(file, opened, expect, opts); err != nil {
		return err
	}
	if opts.CheckReadOnly {
		readOnly, rerr := readOnlyRootFile(dir, name, info.Mode())
		if rerr != nil {
			return rerr
		}
		if readOnly {
			return &fs.PathError{Op: "save", Path: inputPath, Err: errors.Join(ErrReadOnly, fs.ErrPermission)}
		}
	}
	return nil
}

func checkExistingForWrite(file *os.File, info fs.FileInfo, expect *FileStamp, opts WriteFileOptions) error {
	if !opts.Force && expect != nil && info.Size() != expect.Size {
		return ErrConflict
	}
	if opts.MaxEditableSize > 0 && info.Size() > opts.MaxEditableSize {
		return checkOversizeWrite(file, expect, opts.Force)
	}
	if (!opts.Force && expect != nil) || opts.ValidateExisting != nil || opts.MaxEditableSize > 0 {
		limit := int64(math.MaxInt64)
		if opts.MaxEditableSize > 0 {
			limit = opts.MaxEditableSize
			if limit < math.MaxInt64 {
				limit++
			}
		}
		raw, err := io.ReadAll(io.LimitReader(file, limit))
		if err != nil {
			return err
		}
		if !opts.Force && expect != nil && (int64(len(raw)) != expect.Size || sha256.Sum256(raw) != expect.Sum) {
			return ErrConflict
		}
		if opts.MaxEditableSize > 0 && int64(len(raw)) > opts.MaxEditableSize {
			return ErrReadOnly
		}
		if opts.ValidateExisting != nil {
			if err := opts.ValidateExisting(raw); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkOversizeWrite(file *os.File, expect *FileStamp, force bool) error {
	if force || expect == nil || expect.Sum == ([32]byte{}) {
		return ErrReadOnly
	}
	// Reading one byte beyond the expected size detects growth during hashing.
	limit := min(expect.Size, math.MaxInt64-1) + 1
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, limit))
	if err != nil {
		return err
	}
	if size != expect.Size || [32]byte(hash.Sum(nil)) != expect.Sum {
		return ErrConflict
	}
	return ErrReadOnly
}

func matchesLocalWriteTarget(root, input, target string, expect *FileStamp, createOnly bool) bool {
	if expect != nil && expect.Target != "" {
		return expect.Target == target
	}
	absolute := input
	if !filepath.IsAbs(absolute) {
		absolute = filepath.Join(root, absolute)
	}
	direct := filepath.Join(root, target) == absolute
	if expect == nil {
		return direct
	}
	// Older drafts have no recorded target. They may only save to their
	// original direct path, even when the user elects to keep their version.
	return direct && (createOnly || *expect != (FileStamp{}))
}

func readOnlyRootFile(root *os.Root, name string, mode fs.FileMode) (bool, error) {
	if mode.Perm()&0o222 == 0 {
		return true, nil
	}
	file, _, err := fsutil.OpenRegularForWrite(root, name)
	if fsutil.WriteDenied(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, file.Close()
}

func normalizeReadFileOptions(opts ReadFileOptions) (ReadFileOptions, error) {
	if opts.MaxSize < 0 || opts.ReadOnlyOver < 0 {
		return ReadFileOptions{}, fmt.Errorf("workspace: negative size limit (MaxSize %d, ReadOnlyOver %d)", opts.MaxSize, opts.ReadOnlyOver)
	}
	if !opts.HashOnly && opts.MaxSize == 0 {
		opts.MaxSize = DefaultMaxReadSize
	}
	return opts, nil
}
