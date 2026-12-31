package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/Licoy/huncrow/internal/pythonenv"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestPythonRunWorkingDirectory(t *testing.T) {
	root := appTestFolder(t)
	interpreter := createTestPythonVenv(t, root, ".venv", "3.12.0")
	w, drain := newSyncWorkbench(t, Options{
		StateDir: t.TempDir(),
		HomeDir:  t.TempDir(),
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH="}, nil },
	})
	openSyncLocalFolder(t, w, drain, root)
	w.setWorkspacePythonEnv(".venv", false)
	const key = "python.runWorkingDirectory"
	mode := stringSetting(&w.set, key)
	if categoryOf(key) != catLSP || mode != &w.set.PythonRunWorkingDir {
		t.Fatal("Python run directory is not bound to the language services setting")
	}

	var started *termSession
	w.term.startFn = func(s *termSession, _ func() error) { started = s }
	sub := filepath.Join(root, "C")
	external := appTestFolder(t)
	for _, tc := range []struct{ mode, dir, want string }{
		{settings.PythonRunWorkspaceRoot, sub, root},
		{settings.PythonRunFileDir, sub, sub},
		{settings.PythonRunFileDir, filepath.Join(root, "D"), filepath.Join(root, "D")},
		{settings.PythonRunFileDir, external, external},
		{settings.PythonRunWorkspaceRoot, external, external},
	} {
		*mode, started = tc.mode, nil
		if err := os.MkdirAll(tc.dir, 0o755); err != nil {
			t.Fatal(err)
		}
		script := filepath.Join(tc.dir, "app.py")
		if err := os.WriteFile(script, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		w.launchPythonFile(script, false, w.ws)
		waitRemoteUntil(t, drain, 5*time.Second, func() bool { return started != nil }, script)
		if started.dir != tc.want || started.remote || started.pythonEnv != interpreter {
			t.Fatalf("%s %s: terminal = %+v, want cwd %q and interpreter %q", tc.mode, script, started, tc.want, interpreter)
		}
	}
}

// The remote PTY runs this shell instead of the host's login shell. Writing a
// relative file records the actual working directory and the command received.
const pythonRunTestShell = `package main
import (
	"bufio"
	"os"
)
func main() {
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if err := os.WriteFile("last-command", in.Bytes(), 0600); err != nil { panic(err) }
	}
	if err := in.Err(); err != nil { panic(err) }
}
`

func TestPythonRunRemoteWorkingDirectory(t *testing.T) {
	t.Setenv("SHELL", buildPhase2HelperBin(t, "test-shell", pythonRunTestShell))
	root := appTestFolder(t)
	interpreter := createTestPythonVenv(t, root, ".venv", "3.12.0")
	sub := root + "/nested project"
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	w, drain, _ := openTestRemoteWorkbench(t, root)
	w.term.newRemoteTermFn = func(terminal.Options) (*terminal.Terminal, error) { return nil, nil }
	w.setWorkspacePythonEnv(".venv", false)

	for _, tc := range []struct{ mode, script, want string }{
		{settings.PythonRunWorkspaceRoot, "one.py", root},
		{settings.PythonRunFileDir, "two.py", sub},
		{settings.PythonRunWorkspaceRoot, "three.py", root},
	} {
		w.set.PythonRunWorkingDir = tc.mode
		script := sub + "/" + tc.script
		if err := os.WriteFile(script, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd, err := pythonenv.FormatRunCommand(pythonenv.ShellPOSIX, interpreter, script)
		if err != nil {
			t.Fatal(err)
		}
		w.launchPythonFile(script, true, w.ws)
		waitRemoteUntil(t, drain, 10*time.Second, func() bool {
			data, err := os.ReadFile(tc.want + "/last-command")
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			return string(data) == cmd
		}, tc.script+" in "+tc.want)
	}
	if len(w.term.sessions) != 2 || w.term.current() != w.term.sessions[0] {
		t.Fatal("switching back to workspace root should reuse the first Python terminal")
	}
}
