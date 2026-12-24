package archtest

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const repoRoot = "../.."

func TestLogicLayerImports(t *testing.T) {
	logicPackages := []string{
		"fsutil", "workspace", "document", "search", "gitx", "gitmulti", "shellenv",
		"termsvc", "lsp", "lspinstall", "completion", "keymap", "settings", "session", "langpack", "colortheme", "media", "textcol", "minimap",
		"outline", "markdown", "mermaid", "agents", "acp", "idemcp", "fileassoc", "wsl", "format", "snippets", "netproxy", "appupdate",
		"pythonenv", "remoteuri", "remoteproto", "remotessh", "csvtable", "macservices", "backdrop",
	}
	for _, name := range logicPackages {
		dir := filepath.Join(repoRoot, "internal", name)
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		t.Run(name, func(t *testing.T) {
			checkLogicDependencies(t, "internal/"+name)
		})
	}
}

func checkLogicDependencies(t *testing.T, pkg string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-json", "./"+pkg)
	cmd.Dir = repoRoot
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list dependencies for %s: %v\n%s", pkg, err, stderr.String())
	}

	const mygo = "github.com/egoist/mygo"
	const ui = mygo + "/ui"
	const terminal = mygo + "/plugins/terminal"
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var dep struct{ ImportPath string }
		err := decoder.Decode(&dep)
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("decode go list dependencies for %s: %v", pkg, err)
		}
		if dep.ImportPath == ui || strings.HasPrefix(dep.ImportPath, ui+"/") || dep.ImportPath == terminal ||
			pkg == "internal/appupdate" && dep.ImportPath == mygo {
			t.Errorf("%s depends on forbidden package %s", pkg, dep.ImportPath)
		}
	}
}
