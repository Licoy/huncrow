//go:build !windows

package app

func needsConPTYControls() bool { return false }
