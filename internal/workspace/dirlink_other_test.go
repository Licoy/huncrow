//go:build !windows

package workspace_test

import "testing"

// workspaceDirLink links path to the directory target with a symlink.
func workspaceDirLink(t *testing.T, target, path string) {
	t.Helper()
	workspaceSymlink(t, target, path)
}
