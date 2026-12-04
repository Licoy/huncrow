//go:build darwin

package main

import (
	"bytes"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openPTYMasterAndSlavePath() (*os.File, string, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}

	raw, err := master.SyscallConn()
	if err != nil {
		_ = master.Close()
		return nil, "", err
	}

	var nameBuf [128]byte
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, unix.TIOCPTYGRANT, 0); errno != 0 {
			ioctlErr = fmt.Errorf("TIOCPTYGRANT: %w", errno)
			return
		}
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, unix.TIOCPTYUNLK, 0); errno != 0 {
			ioctlErr = fmt.Errorf("TIOCPTYUNLK: %w", errno)
			return
		}
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
			ioctlErr = fmt.Errorf("TIOCPTYGNAME: %w", errno)
			return
		}
	}); err != nil {
		_ = master.Close()
		return nil, "", err
	}
	if ioctlErr != nil {
		_ = master.Close()
		return nil, "", ioctlErr
	}

	n := bytes.IndexByte(nameBuf[:], 0)
	if n <= 0 {
		_ = master.Close()
		return nil, "", fmt.Errorf("TIOCPTYGNAME returned empty slave path")
	}
	return master, string(nameBuf[:n]), nil
}
