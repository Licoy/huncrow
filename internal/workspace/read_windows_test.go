package workspace_test

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Licoy/huncrow/internal/workspace"
)

func TestWorkspaceWindowsReadFileHeldByWriterIsReadOnly(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	writeWorkspaceFile(t, w.Root(), "server.log", "line\n")
	name, err := windows.UTF16PtrFromString(filepath.Join(w.Root(), "server.log"))
	workspaceRequire(t, err)
	// A running logger commonly writes while sharing only reads.
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	workspaceRequire(t, err)
	t.Cleanup(func() { windows.CloseHandle(h) })

	got, err := w.ReadFile(t.Context(), "server.log", workspace.ReadFileOptions{CheckReadOnly: true})
	workspaceRequire(t, err)
	if string(got.Data) != "line\n" || !got.ReadOnly {
		t.Fatalf("ReadFile = data %q, read-only %v", got.Data, got.ReadOnly)
	}
}
