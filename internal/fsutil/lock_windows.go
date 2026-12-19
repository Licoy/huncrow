package fsutil

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// LockDirectory acquires a cross-process mutex keyed by the directory's volume
// and file ID to serialize atomic file saves across cooperating processes.
func LockDirectory(dir *os.File) (func() error, error) {
	// A Windows mutex is local to the host. Use the open directory's volume
	// and file ID so different names of that directory share one mutex.
	name, err := directoryLockName(dir, queryDirectoryID, windows.GetFileInformationByHandle)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateMutexEx(nil, windows.StringToUTF16Ptr(name), 0, windows.SYNCHRONIZE|windows.MUTEX_MODIFY_STATE)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, &os.PathError{Op: "create save mutex", Path: dir.Name(), Err: err}
	}
	// Windows grants mutex ownership to a thread, including after abandonment.
	runtime.LockOSThread()
	result, err := windows.WaitForSingleObject(handle, windows.INFINITE)
	if err != nil || (result != windows.WAIT_OBJECT_0 && result != windows.WAIT_ABANDONED) {
		runtime.UnlockOSThread()
		if err == nil {
			err = fmt.Errorf("unexpected mutex wait result %#x", result)
		}
		return nil, errors.Join(err, windows.CloseHandle(handle))
	}
	return func() error {
		defer runtime.UnlockOSThread()
		return errors.Join(windows.ReleaseMutex(handle), windows.CloseHandle(handle))
	}, nil
}

type directoryID struct {
	volume uint64
	file   [16]byte
}

func queryDirectoryID(h windows.Handle, id *directoryID) error {
	return windows.GetFileInformationByHandleEx(h, windows.FileIdInfo,
		(*byte)(unsafe.Pointer(id)), uint32(unsafe.Sizeof(*id)))
}

func directoryLockName(dir *os.File, query func(windows.Handle, *directoryID) error,
	queryLegacy func(windows.Handle, *windows.ByHandleFileInformation) error) (string, error) {
	h := windows.Handle(dir.Fd())
	var id directoryID
	err := query(h, &id)
	if err == nil {
		return fmt.Sprintf(`Global\Huncrow.DocumentSave.%016x.%x`, id.volume, id.file), nil
	}
	if !errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		return "", &os.PathError{Op: "identify save directory", Path: dir.Name(), Err: err}
	}
	// Some network redirectors, including WSL shares, may not support
	// FileIdInfo. Fall back to the legacy volume serial number and
	// 64-bit file index when available.
	var legacy windows.ByHandleFileInformation
	if err := queryLegacy(h, &legacy); err != nil {
		return "", &os.PathError{Op: "identify save directory", Path: dir.Name(), Err: err}
	}
	index := uint64(legacy.FileIndexHigh)<<32 | uint64(legacy.FileIndexLow)
	return fmt.Sprintf(`Global\Huncrow.DocumentSave.%08x.%016x`, legacy.VolumeSerialNumber, index), nil
}
