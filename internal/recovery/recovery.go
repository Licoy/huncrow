// Package recovery keeps items removed by Huncrow recoverable on Windows.
package recovery

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
)

// Item describes a recoverable file or directory.
type Item struct {
	ID      string
	Path    string // Original absolute path.
	Payload string // Absolute path in the recovery store.
}

// Enabled reports whether the Windows recovery store is supported on this OS
// (for restoring existing backups or explicit Quarantine calls).
const Enabled = runtime.GOOS == "windows"

var errUnavailable = errors.New("recovery: local recovery is unavailable")

// QuarantineFunc moves a checked entry into a persistent recovery store.
type QuarantineFunc func(root *os.Root, name string, expected fs.FileInfo) (Item, error)

// Quarantine moves a checked entry into the recovery store. The move is
// same-volume and has no replace or copy-and-delete behavior.
func Quarantine(root *os.Root, name string, expected fs.FileInfo) (Item, error) {
	return quarantine(root, name, expected)
}

// List returns pending recovery items associated with root. It may return
// other items alongside an error describing an unreadable recovery record.
func List(root string) ([]Item, error) { return list(root) }

// Restore moves an item back to its original parent directory. An occupied
// destination or a replaced parent leaves the payload in the recovery store.
func Restore(root, id string) error { return restore(root, id) }
