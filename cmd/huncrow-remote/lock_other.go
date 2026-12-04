//go:build !linux && !darwin

package main

import (
	"os"
	"syscall"
)

func flockExclusive(_ *os.File) (func() error, error) {
	return func() error { return nil }, nil
}

func detachSysProcAttr() *syscall.SysProcAttr {
	return nil
}
