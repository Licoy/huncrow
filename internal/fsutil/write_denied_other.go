//go:build !windows

package fsutil

func heldByOtherProcess(error) bool { return false }
