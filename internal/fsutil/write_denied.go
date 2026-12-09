package fsutil

import (
	"errors"
	"io/fs"
	"syscall"
)

// WriteDenied reports whether err, returned by opening an existing file for
// writing, means the file cannot be written now rather than that it is
// unreadable: no permission, a read-only file system, or, on Windows, another
// process holding the file without sharing writes, as running loggers do.
func WriteDenied(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) || heldByOtherProcess(err)
}
