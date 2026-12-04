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
	var id struct {
		volume uint64
		file   [16]byte
	}
	err := windows.GetFileInformationByHandleEx(windows.Handle(dir.Fd()), windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id)))
	if err != nil {
		return nil, &os.PathError{Op: "identify save directory", Path: dir.Name(), Err: err}
	}
	name := fmt.Sprintf(`Global\Huncrow.DocumentSave.%016x.%x`, id.volume, id.file)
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
