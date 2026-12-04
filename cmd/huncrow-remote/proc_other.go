//go:build !unix

package main

import (
	"errors"
	"os"
	"os/exec"
)

func setProcessGroup(_ *exec.Cmd) {}

func terminateProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	if proc, err := os.FindProcess(pid); err == nil {
		_ = proc.Kill()
	}
}

func forceKillProcessGroup(pid int) {
	terminateProcessGroup(pid)
}

func extractExitStatus(err error) (exitCode int, sigName string, errMsg string) {
	if err == nil {
		return 0, "", ""
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), "", ""
	}
	return -1, "", err.Error()
}
