//go:build linux

package main

import (
	"fmt"
	"os"
	"syscall"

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

	var ptyNum int
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		if err := unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); err != nil {
			ioctlErr = fmt.Errorf("TIOCSPTLCK: %w", err)
			return
		}
		n, err := unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		if err != nil {
			ioctlErr = fmt.Errorf("TIOCGPTN: %w", err)
			return
		}
		ptyNum = n
	}); err != nil {
		_ = master.Close()
		return nil, "", err
	}
	if ioctlErr != nil {
		_ = master.Close()
		return nil, "", ioctlErr
	}

	return master, fmt.Sprintf("/dev/pts/%d", ptyNum), nil
}
