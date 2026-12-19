package fsutil

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"syscall"
)

// windowsDirectoryID matches the layout of FILE_ID_INFO.
type windowsDirectoryID struct {
	volume uint64
	file   [16]byte
}

func legacyWindowsDirectoryID(volume, high, low uint32) windowsDirectoryID {
	id := windowsDirectoryID{volume: uint64(volume)}
	binary.LittleEndian.PutUint32(id.file[:4], low)
	binary.LittleEndian.PutUint32(id.file[4:8], high)
	return id
}

// Some network providers (including WebDAV) can reject FileIdInfo while
// supporting GetFileInformationByHandle. Only retry these raw Win32 errors,
// using the same handle so directory aliases cannot split the lock.
func windowsSaveMutexName(id windowsDirectoryID, queryErr error, legacy func() (windowsDirectoryID, error)) (string, error) {
	const (
		invalidFunction    syscall.Errno = 1
		notSupported       syscall.Errno = 50
		invalidParameter   syscall.Errno = 87
		callNotImplemented syscall.Errno = 120
	)
	switch queryErr {
	case nil:
		return id.mutexName(), nil
	case invalidFunction, notSupported, invalidParameter, callNotImplemented:
		slog.Debug("fsutil: using legacy directory index for save mutex", "FileIdInfo", queryErr)
		compat, err := legacy()
		if err != nil {
			return "", err
		}
		return compat.mutexName(), nil
	default:
		return "", queryErr
	}
}

func (id windowsDirectoryID) mutexName() string {
	volume := id.volume
	if id.file == ([16]byte{}) {
		// A missing index is not an identity. Serialize all such saves under
		// the original all-zero mutex, without using it for SameFile checks.
		slog.Debug("fsutil: using shared save mutex for missing directory index")
		volume = 0
	}
	return fmt.Sprintf(`Global\Huncrow.DocumentSave.%016x.%x`, volume, id.file)
}
