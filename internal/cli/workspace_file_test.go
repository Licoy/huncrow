package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseWorkspaceFileRouting(t *testing.T) {
	dir := t.TempDir()
	wsFile := filepath.Join(dir, "sample.code-workspace")
	if err := os.WriteFile(wsFile, []byte(`{"folders":[{"path":"."}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	req, err := Parse([]string{wsFile}, dir)
	if err != nil {
		t.Fatalf("Parse workspace file: %v", err)
	}
	if len(req.Folders) != 1 || req.Folders[0] != wsFile || len(req.Files) != 0 {
		t.Fatalf("req = %+v, want wsFile in Folders", req)
	}

	// With -g/--goto, .code-workspace opens as an editable file target.
	reqGoto, err := Parse([]string{"-g", wsFile + ":2:3"}, dir)
	if err != nil {
		t.Fatalf("Parse -g workspace file: %v", err)
	}
	if len(reqGoto.Folders) != 0 || len(reqGoto.Files) != 1 || reqGoto.Files[0].Path != wsFile || reqGoto.Files[0].Line != 2 || reqGoto.Files[0].Column != 3 {
		t.Fatalf("reqGoto = %+v, want wsFile in Files at 2:3", reqGoto)
	}
}
