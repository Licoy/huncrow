package workspace_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// A definition URI from a language server may use a lowercase drive letter
// even when Windows resolved the workspace root with an uppercase drive.
func TestWorkspaceReadFileRootCase(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Project")
	workspaceRequire(t, os.MkdirAll(filepath.Join(root, "src", "quant"), 0o700))
	w, err := workspace.Open(root, workspace.Options{})
	workspaceRequire(t, err)
	defer w.Close()
	const target = "src/quant/mod.rs"
	writeWorkspaceFile(t, w.Root(), target, "pub fn dequant_row() {}")

	check := func(alias string) {
		t.Helper()
		path := filepath.ToSlash(alias) + "/" + target
		if !w.Contains(path) {
			t.Fatalf("workspace does not contain %q", path)
		}
		got, err := w.ReadFile(t.Context(), path, workspace.ReadFileOptions{})
		workspaceRequire(t, err)
		if got.Target != filepath.FromSlash(target) || string(got.Data) != "pub fn dequant_row() {}" {
			t.Fatalf("ReadFile(%q) = %q, target %q", path, got.Data, got.Target)
		}
	}
	if drive := filepath.VolumeName(w.Root()); len(drive) == 2 {
		alias := strings.ToLower(drive)
		if alias == drive {
			alias = strings.ToUpper(drive)
		}
		check(alias + w.Root()[len(drive):])
	}

	alias := filepath.Join(filepath.Dir(w.Root()), "project")
	insensitive, err := fsutil.CaseInsensitiveFS(base)
	workspaceRequire(t, err)
	if insensitive {
		check(alias)
	} else {
		workspaceRequire(t, os.Mkdir(alias, 0o700))
		_, err := w.ReadFile(t.Context(), filepath.Join(alias, target), workspace.ReadFileOptions{})
		workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	}
	for _, path := range []string{alias + "-copy/" + target, alias + "/../Project/" + target} {
		_, err := w.ReadFile(t.Context(), path, workspace.ReadFileOptions{})
		workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	}
}
