//go:build !darwin && !linux && !windows

package fsutil

import (
	"errors"
	"os"
)

// LockDirectory acquires an exclusive cross-process lock on an open directory handle.
func LockDirectory(dir *os.File) (func() error, error) {
	return nil, &os.PathError{Op: "lock save directory", Path: dir.Name(), Err: errors.ErrUnsupported}
}
