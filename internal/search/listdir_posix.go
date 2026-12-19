//go:build darwin || linux

package search

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// ReadDir on an os.Root file eagerly stats every entry to support DirEntry.Info.
// Listings only use names and types. Open "." on the already confined directory
// descriptor so ReadDir can use d_type (and stat relative to the descriptor
// when d_type is unknown). Never reopen by path or call DirEntry.Info here.
func openListingDir(root *os.Root, name string) (*os.File, error) {
	dir, err := root.OpenFile(name, os.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	closeErr := dir.Close()
	if err != nil {
		return nil, errors.Join(&os.PathError{Op: "openat", Path: name, Err: err}, closeErr)
	}
	if closeErr != nil {
		return nil, errors.Join(closeErr, unix.Close(fd))
	}
	return os.NewFile(uintptr(fd), dir.Name()), nil
}
