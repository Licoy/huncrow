//go:build !windows

package workspace

import (
	"os"
	"testing"
)

// watchDirLink links path to the directory target with a symlink.
func watchDirLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}
