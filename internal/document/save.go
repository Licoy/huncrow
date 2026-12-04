package document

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
	"syscall"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// SaveOptions controls text cleanup and the conditions for publishing a write.
type SaveOptions struct {
	Context           context.Context // Checked immediately before publishing a scoped write.
	TrimTrailingSpace bool
	FinalNewline      bool
	Force             bool
	Recreate          bool     // Publish only if the previous target is still absent.
	SourceEncoding    Encoding // Encoding used to read the existing buffer, if known.
}

// newFileMode is the mode of files created by saving. Like files created by
// other editors, they are readable by other programs; on Windows they inherit
// the directory's ACL. Saving an existing file keeps its own permissions.
const newFileMode = 0o644

func (o SaveOptions) createsFile(expect Stamp) bool {
	return o.Recreate || expect == (Stamp{})
}

// Save writes encoded text atomically. A zero expected stamp requests a new
// file. Existing-file commits serialize by the resolved
// parent directory across cooperating processes. Other writers can still
// change the path or contents between the final check and replacement.
func Save(path, text string, enc Encoding, eol EOL, expect Stamp, o SaveOptions) (Stamp, error) {
	data, err := prepareSaveBytes(text, enc, eol, expect, o)
	if err != nil {
		return Stamp{}, err
	}
	return saveEncoded(path, data, enc, expect, o)
}

func saveEncoded(path string, data []byte, enc Encoding, expect Stamp, o SaveOptions) (_ Stamp, err error) {
	create := o.createsFile(expect)
	destination, err := resolveSavePath(path, create)
	if err != nil {
		return Stamp{}, err
	}
	var parent *os.File
	if !create {
		parent, err = os.Open(filepath.Dir(destination))
		if err != nil {
			return Stamp{}, err
		}
		defer func() { err = errors.Join(err, parent.Close()) }()
		unlock, err := lockSaveDirectory(parent)
		if err != nil {
			return Stamp{}, err
		}
		defer func() { err = errors.Join(err, unlock()) }()
	}
	info, err := fsutil.WriteFileAtomicChecked(destination, data, fsutil.AtomicWriteOptions{
		Perm: newFileMode, NoReplace: create,
		BeforeCommit: func() error {
			current, err := resolveSavePath(path, create)
			if errors.Is(err, fs.ErrNotExist) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			if current != destination {
				return ErrConflict
			}
			if create {
				return nil
			}
			if err := checkSaveDirectory(parent); err != nil {
				return err
			}
			return checkSave(destination, expect, enc, o)
		},
	})
	if err != nil {
		return Stamp{}, saveCommitError(err)
	}
	return Stamp{Size: int64(len(data)), ModTime: info.ModTime(), Sum: sha256.Sum256(data)}, nil
}

func saveCommitError(err error) error {
	if errors.Is(err, fsutil.ErrDestinationChanged) || errors.Is(err, fs.ErrExist) {
		return errors.Join(ErrConflict, err)
	}
	return err
}

func prepareSaveBytes(text string, enc Encoding, eol EOL, expect Stamp, o SaveOptions) ([]byte, error) {
	if expect.lossy {
		return nil, ErrLossy
	}
	if eol != LF && eol != CRLF {
		return nil, fmt.Errorf("document: unsupported end of line %q", eol)
	}
	text = PrepareText(text, o)
	if eol == CRLF {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return encodeText(text, enc)
}

func checkSaveDirectory(parent *os.File) error {
	locked, err := parent.Stat()
	if err != nil {
		return err
	}
	current, err := os.Stat(parent.Name())
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !os.SameFile(locked, current)) {
		return ErrConflict
	}
	return err
}

func resolveSavePath(path string, create bool) (string, error) {
	if !create {
		return resolveSaveTarget(path)
	}
	destination, err := resolveSaveParent(path)
	if err != nil {
		return "", err
	}
	_, err = os.Lstat(destination)
	if err == nil {
		return "", ErrConflict
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return destination, nil
}

func checkSave(destination string, expect Stamp, enc Encoding, o SaveOptions) (err error) {
	file, info, err := openDocument(destination, math.MaxInt64)
	if errors.Is(err, fs.ErrNotExist) {
		if o.Force {
			return nil
		}
		return ErrConflict
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if err := checkSaveContents(file, info, expect, enc, o); err != nil {
		return err
	}
	info, err = regularFileInfo(destination)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	readOnly, err := readOnlyFile(destination, info.Mode())
	return checkWriteAccess(destination, readOnly, err)
}

func checkSaveContents(file *os.File, info fs.FileInfo, expect Stamp, enc Encoding, o SaveOptions) error {
	if !o.Force && info.Size() != expect.Size {
		return ErrConflict
	}
	if info.Size() > defaultReadOnlyOver {
		return checkOversizeSave(file, expect, o.Force)
	}
	raw, _, err := readLimited(file, info, defaultReadOnlyOver)
	if err != nil {
		return err
	}
	if !o.Force && (int64(len(raw)) != expect.Size || sha256.Sum256(raw) != expect.Sum) {
		return ErrConflict
	}
	if int64(len(raw)) > defaultReadOnlyOver {
		return ErrReadOnly
	}
	_, _, lossy, err := decodeText(raw, o.SourceEncoding, enc)
	if err != nil {
		return err
	}
	if lossy {
		return ErrLossy
	}
	return nil
}

func checkOversizeSave(file *os.File, expect Stamp, force bool) error {
	if force || expect.Sum == ([32]byte{}) {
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

func checkWriteAccess(destination string, readOnly bool, err error) error {
	if err != nil {
		return err
	}
	if readOnly {
		return &fs.PathError{Op: "save", Path: destination, Err: errors.Join(ErrReadOnly, fs.ErrPermission)}
	}
	return nil
}

func lockSaveDirectory(dir *os.File) (func() error, error) {
	return fsutil.LockDirectory(dir)
}

func resolveSaveParent(path string) (string, error) {
	parent, name := filepath.Split(path)
	if name == "" {
		return "", &fs.PathError{Op: "stat", Path: path, Err: syscall.EINVAL}
	}
	if parent == "" {
		parent = "."
	}
	if filepath.VolumeName(parent) == "" && !os.IsPathSeparator(parent[0]) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		// Resolve any symlink in the working directory before walking "..".
		parent = cwd + string(filepath.Separator) + parent
	}
	parent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(parent, name))
}

// Resolve parent components before checking each terminal link so a missing
// final target can be created without replacing the link.
func resolveSaveTarget(path string) (string, error) {
	const maxLinks = 40
	for links := 0; links <= maxLinks; links++ {
		destination, err := resolveSaveParent(path)
		if err != nil {
			return "", err
		}
		info, err := os.Lstat(destination)
		if errors.Is(err, fs.ErrNotExist) {
			return destination, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			if !info.Mode().IsRegular() {
				return "", &fs.PathError{Op: "stat", Path: destination, Err: ErrNotText}
			}
			return destination, nil
		}
		target, err := os.Readlink(destination)
		if err != nil {
			return "", err
		}
		path = target
		if filepath.VolumeName(target) != "" {
			continue
		}
		if len(target) > 0 && os.IsPathSeparator(target[0]) {
			path = filepath.VolumeName(destination) + target
		} else {
			// Keep the components as written until EvalSymlinks handles .../link/../.
			parent, _ := filepath.Split(destination)
			path = parent + target
		}
	}
	return "", &fs.PathError{Op: "readlink", Path: path, Err: syscall.ELOOP}
}
