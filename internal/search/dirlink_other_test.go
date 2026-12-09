//go:build !windows

package search

import (
	"os"
	"testing"
)

// searchDirLink links path to the directory target with a symlink.
func searchDirLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}
