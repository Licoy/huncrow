package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// UserDataOverride returns HUNCROW_USER_DATA when set, otherwise the
// portable data directory beside the Windows executable. An empty result
// leaves the application's default data path in effect.
func UserDataOverride(goos, override string, executable func() (string, error)) (string, error) {
	if override != "" || goos != "windows" {
		return override, nil
	}
	exe, err := executable()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(exe) {
		return "", &fs.PathError{Op: "executable", Path: exe, Err: fs.ErrInvalid}
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(filepath.Dir(exe), "HuncrowData")
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode().Type() != fs.ModeDir {
		return "", &fs.PathError{Op: "open", Path: dir, Err: syscall.ENOTDIR}
	}
	// Check actual write access, including Windows ACLs, before using the data.
	probe, err := os.CreateTemp(dir, ".huncrow-write-*")
	if err != nil {
		return "", err
	}
	if err := errors.Join(probe.Close(), os.Remove(probe.Name())); err != nil {
		return "", err
	}
	return dir, nil
}
