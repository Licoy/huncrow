package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func copyWithName(ctx context.Context, files *os.Root, source, dst string, info fs.FileInfo) (string, error) {
	name := filepath.Base(source)
	stem, ext := copyNameParts(name, info.IsDir())
	for number := 0; ; number++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		target := filepath.Join(dst, copyName(name, stem, ext, number))
		_, err := files.Lstat(target)
		switch {
		case err == nil:
			continue
		case errors.Is(err, fs.ErrNotExist):
			return target, copyEntry(ctx, files, source, target, info)
		default:
			return "", err
		}
	}
}

func copyNameParts(name string, isDir bool) (string, string) {
	if isDir {
		return name, ""
	}
	lower := strings.ToLower(name)
	for _, ext := range []string{".tar.gz", ".tar.bz2", ".tar.xz", ".d.ts"} {
		if len(name) > len(ext) && strings.HasSuffix(lower, ext) {
			return name[:len(name)-len(ext)], name[len(name)-len(ext):]
		}
	}
	ext := filepath.Ext(name)
	if ext == name {
		return name, ""
	}
	return strings.TrimSuffix(name, ext), ext
}

func copyName(name, stem, ext string, number int) string {
	switch number {
	case 0:
		return name
	case 1:
		return stem + " copy" + ext
	default:
		return stem + " copy " + strconv.Itoa(number) + ext
	}
}

func copyEntry(ctx context.Context, files *os.Root, source, target string, info fs.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case info.IsDir():
		if err := files.Mkdir(target, 0o777); err != nil {
			return existingError(err)
		}
		if err := copyChildren(ctx, files, source, target); err != nil {
			return errors.Join(err, files.RemoveAll(target))
		}
		return nil
	case info.Mode()&fs.ModeSymlink != 0:
		link, err := files.Readlink(source)
		if err != nil {
			return err
		}
		// On Windows, Root.Symlink creates a directory link only if a relative
		// target resolves to a directory inside files at creation time. It has
		// no flag to retain the directory type of absolute or unresolved links.
		return existingError(files.Symlink(link, target))
	case info.Mode().IsRegular():
		return copyRegular(ctx, files, source, target, info.Mode().Perm())
	default:
		return fmt.Errorf("copy %q: unsupported mode %s", source, info.Mode())
	}
}

func copyChildren(ctx context.Context, files *os.Root, source, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := fs.ReadDir(files.FS(), filepath.ToSlash(source))
	if err != nil {
		return err
	}
	// Windows infers a relative link's directory type from its target, so
	// copy real directory entries before recreating sibling symbolic links.
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
		return int(a.Type()&fs.ModeSymlink) - int(b.Type()&fs.ModeSymlink)
	})
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		from, to := filepath.Join(source, entry.Name()), filepath.Join(target, entry.Name())
		info, err := files.Lstat(from)
		if err != nil {
			return err
		}
		if err := copyEntry(ctx, files, from, to, info); err != nil {
			return err
		}
	}
	return nil
}

type copyContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r copyContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func copyRegular(ctx context.Context, files *os.Root, source, target string, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	input, err := files.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()

	output, err := files.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return existingError(err)
	}
	_, err = io.Copy(output, copyContextReader{ctx: ctx, r: input})
	if err := errors.Join(err, output.Close()); err != nil {
		return errors.Join(err, files.Remove(target))
	}
	return nil
}
