package app

import "golang.org/x/sys/windows"

func needsConPTYControls() bool {
	major, minor, build := windows.RtlGetNtVersionNumbers()
	// Only the inbox conhost on Windows 10 build 19044 has been confirmed
	// to drop these CSI u sequences. Leave other builds on MyGo's encoder.
	return major == 10 && minor == 0 && build == 19044
}
