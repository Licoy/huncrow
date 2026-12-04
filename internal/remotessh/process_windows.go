//go:build windows

package remotessh

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func startProcessGroup(cmd *exec.Cmd) (func() error, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("remotessh: create ssh job object: %w", err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	var pin runtime.Pinner
	pin.Pin(&limits)
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	pin.Unpin()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("remotessh: configure ssh job object: %w", err), windows.CloseHandle(job))
	}
	// Start suspended so no child process can escape before job assignment.
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_SUSPENDED,
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, windows.CloseHandle(job))
	}
	pid := uint32(cmd.Process.Pid)
	if err := assignAndResumeJob(job, pid); err != nil {
		killErr := cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.Join(err, killErr, windows.CloseHandle(job))
	}
	return func() error { return windows.CloseHandle(job) }, nil
}

func assignAndResumeJob(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("remotessh: open ssh process: %w", err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return fmt.Errorf("remotessh: assign ssh process to job: %w", err)
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("remotessh: snapshot ssh threads: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID == pid {
			thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				return fmt.Errorf("remotessh: open ssh main thread: %w", err)
			}
			defer windows.CloseHandle(thread)
			if _, err := windows.ResumeThread(thread); err != nil {
				return fmt.Errorf("remotessh: resume ssh main thread: %w", err)
			}
			return nil
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("remotessh: enumerate ssh threads: %w", err)
	}
	return fmt.Errorf("remotessh: main thread for process %d not found", pid)
}

func platformSSHPaths(env []string) []string {
	sysRoot := `C:\Windows`
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok && (strings.EqualFold(k, "SystemRoot") || strings.EqualFold(k, "WINDIR")) && v != "" {
			sysRoot = v
			break
		}
	}
	return []string{
		filepath.Join(sysRoot, "System32", "OpenSSH", "ssh.exe"),
		filepath.Join(sysRoot, "Sysnative", "OpenSSH", "ssh.exe"),
	}
}
