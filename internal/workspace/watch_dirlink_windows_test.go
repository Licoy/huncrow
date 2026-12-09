package workspace

import (
	"os/exec"
	"testing"
)

// watchDirLink links path to the directory target with a junction, which
// needs no privileges.
func watchDirLink(t *testing.T, target, path string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", path, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %s %s: %v: %s", path, target, err, out)
	}
}
