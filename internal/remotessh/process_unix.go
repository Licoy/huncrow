//go:build unix

package remotessh

import (
	"errors"
	"os/exec"
	"syscall"
)

func hideConsole(*exec.Cmd) {}

func startProcessGroup(cmd *exec.Cmd) (func() error, error) {
	// Setsid creates both a new session (detaching any controlling terminal so
	// OpenSSH never tries to open /dev/tty instead of SSH_ASKPASS) and a new
	// process group with pgid == pid.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	return func() error {
		err := syscall.Kill(-pid, syscall.SIGKILL)
		// ESRCH: process group is already gone.
		// EPERM: macOS reports EPERM when the only remaining member is the reaped leader.
		if errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
			return nil
		}
		return err
	}, nil
}

func platformSSHPaths([]string) []string {
	return nil
}
