package pythonenv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
)

func makeExecFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func makeTextFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeVenv(t *testing.T, root, version string) string {
	t.Helper()
	if version != "" {
		makeTextFile(t, filepath.Join(root, "pyvenv.cfg"), "home = /usr/bin\nversion = "+version+"\n")
	} else {
		makeTextFile(t, filepath.Join(root, "pyvenv.cfg"), "home = /usr/bin\n")
	}
	var bin string
	if runtime.GOOS == "windows" {
		bin = filepath.Join(root, "Scripts", "python.exe")
	} else {
		bin = filepath.Join(root, "bin", "python")
	}
	makeExecFile(t, bin)
	return bin
}

func makeCondaEnv(t *testing.T, root, version string) string {
	t.Helper()
	if version != "" {
		makeTextFile(t, filepath.Join(root, "conda-meta", "python-"+version+"-h1234_0.json"), "{}")
	} else {
		if err := os.MkdirAll(filepath.Join(root, "conda-meta"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var bin string
	if runtime.GOOS == "windows" {
		bin = filepath.Join(root, "python.exe")
	} else {
		bin = filepath.Join(root, "bin", "python")
	}
	makeExecFile(t, bin)
	return bin
}

func TestIsPythonFile(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"main.py", true},
		{"/a/b/script.PY", true},
		{`C:\proj\src\app.Py`, true},
		{".py", false},
		{"/a/.py", false},
		{"main.pyc", false},
		{"main.pyi", false},
		{"main.txt", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsPythonFile(tc.path); got != tc.want {
			t.Errorf("IsPythonFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestDisplayNameAndShortLabel(t *testing.T) {
	cases := []struct {
		env     Env
		display string
		short   string
	}{
		{
			env:     Env{Path: "/p/.venv/bin/python", Root: "/p/.venv", Name: ".venv", Version: "3.12.4", Source: SourceWorkspace},
			display: "Python 3.12.4 (.venv)",
			short:   "Python 3.12 (.venv)",
		},
		{
			env:     Env{Path: "/usr/bin/python3", Name: "python3", Version: "3.11.7", Source: SourceSystem},
			display: "Python 3.11.7",
			short:   "Python 3.11",
		},
		{
			env:     Env{Path: "/home/u/.pyenv/versions/3.12.1/bin/python", Name: "3.12.1", Version: "3.12.1", Source: SourcePyenv},
			display: "Python 3.12.1",
			short:   "Python 3.12",
		},
		{
			env:     Env{Path: "/p/myenv/bin/python", Root: "/p/myenv", Name: "myenv", Source: SourceWorkspace},
			display: "myenv",
			short:   "Python (myenv)",
		},
		{
			env:     Env{Path: "/usr/bin/python3", Name: "python3", Source: SourceSystem},
			display: "python3",
			short:   "Python",
		},
	}
	for _, tc := range cases {
		if got := tc.env.DisplayName(); got != tc.display {
			t.Errorf("DisplayName(%+v) = %q, want %q", tc.env, got, tc.display)
		}
		if got := tc.env.ShortLabel(); got != tc.short {
			t.Errorf("ShortLabel(%+v) = %q, want %q", tc.env, got, tc.short)
		}
	}
}

func TestResolveLocalFS(t *testing.T) {
	ws := t.TempDir()
	home := t.TempDir()
	venvDir := filepath.Join(ws, ".venv")
	venvBin := makeVenv(t, venvDir, "3.12.3")
	condaDir := filepath.Join(home, "miniconda3", "envs", "ml")
	condaBin := makeCondaEnv(t, condaDir, "3.11.8")

	pathDir := t.TempDir()
	sysBinName := "python3"
	if runtime.GOOS == "windows" {
		sysBinName = "python.exe"
	}
	sysBin := filepath.Join(pathDir, sysBinName)
	makeExecFile(t, sysBin)

	opts := ResolveOptions{
		WorkspaceRoot: ws,
		HomeDir:       home,
		Env:           []string{"PATH=" + pathDir},
	}

	t.Run("venv directory absolute", func(t *testing.T) {
		got, err := Resolve(venvDir, opts)
		if err != nil {
			t.Fatalf("Resolve(venvDir): %v", err)
		}
		if got.Path != venvBin || got.Root != venvDir || got.Version != "3.12.3" || got.Name != ".venv" {
			t.Fatalf("got %+v, want path=%q root=%q ver=3.12.3", got, venvBin, venvDir)
		}
	})

	t.Run("venv directory bare relative name", func(t *testing.T) {
		got, err := Resolve(".venv", opts)
		if err != nil {
			t.Fatalf("Resolve(.venv): %v", err)
		}
		if got.Path != venvBin || got.Root != venvDir {
			t.Fatalf("got %+v, want path=%q root=%q", got, venvBin, venvDir)
		}
	})

	t.Run("workspaceFolder template", func(t *testing.T) {
		got, err := Resolve("${workspaceFolder}/.venv", opts)
		if err != nil {
			t.Fatalf("Resolve(${workspaceFolder}/.venv): %v", err)
		}
		if got.Path != venvBin {
			t.Fatalf("got %q, want %q", got.Path, venvBin)
		}
	})

	t.Run("bin or Scripts directory directly", func(t *testing.T) {
		got, err := Resolve(filepath.Dir(venvBin), opts)
		if err != nil {
			t.Fatalf("Resolve(binDir): %v", err)
		}
		if got.Path != venvBin || got.Root != venvDir {
			t.Fatalf("got %+v, want path=%q root=%q", got, venvBin, venvDir)
		}
	})

	t.Run("direct interpreter binary", func(t *testing.T) {
		got, err := Resolve(venvBin, opts)
		if err != nil {
			t.Fatalf("Resolve(venvBin): %v", err)
		}
		if got.Path != venvBin || got.Root != venvDir {
			t.Fatalf("got %+v, want path=%q root=%q", got, venvBin, venvDir)
		}
	})

	t.Run("tilde conda directory", func(t *testing.T) {
		got, err := Resolve("~/miniconda3/envs/ml", opts)
		if err != nil {
			t.Fatalf("Resolve(~/miniconda3/envs/ml): %v", err)
		}
		if got.Path != condaBin || got.Root != condaDir || !got.IsConda || got.Version != "3.11.8" {
			t.Fatalf("got %+v, want conda path=%q ver=3.11.8", got, condaBin)
		}
	})

	t.Run("bare command on PATH", func(t *testing.T) {
		got, err := Resolve(sysBinName, opts)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", sysBinName, err)
		}
		if !fsutil.EqualPath(got.Path, sysBin) {
			t.Fatalf("got %q, want %q", got.Path, sysBin)
		}
	})

	t.Run("errors", func(t *testing.T) {
		if _, err := Resolve("   ", opts); !errors.Is(err, ErrEmptyPath) {
			t.Fatalf("empty path err = %v, want ErrEmptyPath", err)
		}
		if _, err := Resolve("/tmp/py\nrm -rf /", opts); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("newline path err = %v, want ErrInvalidPath", err)
		}
		if _, err := Resolve("/tmp/py\x00", opts); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("nul path err = %v, want ErrInvalidPath", err)
		}
		missing := filepath.Join(ws, "no-such-env")
		if _, err := Resolve(missing, opts); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing path err = %v, want ErrNotFound", err)
		}
		emptyDir := t.TempDir()
		if _, err := Resolve(emptyDir, opts); !errors.Is(err, ErrNoInterpreterInDir) {
			t.Fatalf("empty dir err = %v, want ErrNoInterpreterInDir", err)
		}
		if runtime.GOOS != "windows" {
			nonExec := filepath.Join(ws, "not-exec")
			makeTextFile(t, nonExec, "echo hi\n")
			if _, err := Resolve(nonExec, opts); !errors.Is(err, ErrNotExecutable) {
				t.Fatalf("non-exec err = %v, want ErrNotExecutable", err)
			}
		}
	})
}

func TestResolvePreservesVenvSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}
	baseDir := t.TempDir()
	basePython := filepath.Join(baseDir, "python3.12")
	makeExecFile(t, basePython)

	ws := t.TempDir()
	venv1 := filepath.Join(ws, ".venv")
	venv2 := filepath.Join(ws, "venv")
	makeTextFile(t, filepath.Join(venv1, "pyvenv.cfg"), "version = 3.12.2\n")
	makeTextFile(t, filepath.Join(venv2, "pyvenv.cfg"), "version = 3.12.2\n")
	if err := os.MkdirAll(filepath.Join(venv1, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(venv2, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	link1 := filepath.Join(venv1, "bin", "python")
	link2 := filepath.Join(venv2, "bin", "python")
	if err := os.Symlink(basePython, link1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(basePython, link2); err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(venv1, ResolveOptions{WorkspaceRoot: ws})
	if err != nil {
		t.Fatalf("Resolve(venv1): %v", err)
	}
	if got.Path != link1 {
		t.Fatalf("Resolve dereferenced symlink: got %q, want %q", got.Path, link1)
	}

	discovered := Discover(context.Background(), DiscoverOptions{
		WorkspaceRoot: ws,
		HomeDir:       t.TempDir(),
		Env:           []string{"PATH=" + baseDir},
	})
	paths := make([]string, len(discovered))
	for i, env := range discovered {
		paths[i] = env.Path
	}
	if !slices.Contains(paths, link1) || !slices.Contains(paths, link2) {
		t.Fatalf("Discover collapsed distinct venv symlinks: got %v, want both %q and %q", paths, link1, link2)
	}
}

func TestDiscoverAllSourcesUnixAndWindows(t *testing.T) {
	t.Run("unix virtual probe", func(t *testing.T) {
		dirs := map[string][]dirEntry{
			"/proj": {
				{name: ".venv", isDir: true},
				{name: "custom_env", isDir: true},
				{name: "src", isDir: true},
			},
			"/home/u/.cache/pypoetry/virtualenvs": {
				{name: "other-abc-py3.11", isDir: true},
				{name: "proj-xyz-py3.12", isDir: true},
			},
			"/home/u/miniconda3/envs": {
				{name: "ds", isDir: true},
			},
			"/home/u/miniconda3/envs/ds/conda-meta": {
				{name: "python-3.11.9-h000_0.json", isDir: false},
			},
			"/home/u/.pyenv/versions": {
				{name: "3.10.14", isDir: true},
			},
			"/home/u/.pyenv/versions/3.10.14/envs": {
				{name: "webapp", isDir: true},
			},
			"/home/u/.local/share/uv/python": {
				{name: "cpython-3.13.1-linux-x86_64-gnu", isDir: true},
			},
			"/home/u/.virtualenvs": {
				{name: "legacy", isDir: true},
			},
		}
		execFiles := map[string]bool{
			"/proj/.venv/bin/python":                                                     true,
			"/proj/custom_env/bin/python":                                                true,
			"/active/venv/bin/python":                                                    true,
			"/home/u/.cache/pypoetry/virtualenvs/proj-xyz-py3.12/bin/python":             true,
			"/home/u/.cache/pypoetry/virtualenvs/other-abc-py3.11/bin/python":            true,
			"/home/u/miniconda3/envs/ds/bin/python":                                      true,
			"/home/u/.pyenv/versions/3.10.14/bin/python":                                 true,
			"/home/u/.pyenv/versions/3.10.14/envs/webapp/bin/python":                     true,
			"/home/u/.local/share/uv/python/cpython-3.13.1-linux-x86_64-gnu/bin/python3": true,
			"/home/u/.virtualenvs/legacy/bin/python":                                     true,
			"/usr/bin/python3":                                                           true,
			"/usr/bin/python":                                                            true,
		}
		textFiles := map[string]string{
			"/proj/.venv/pyvenv.cfg":                                         "version = 3.12.4\n",
			"/proj/custom_env/pyvenv.cfg":                                    "version_info = 3.11.5.final.0\n",
			"/active/venv/pyvenv.cfg":                                        "version = 3.12.0\n",
			"/home/u/.cache/pypoetry/virtualenvs/proj-xyz-py3.12/pyvenv.cfg": "version = 3.12.1\n",
			"/home/u/.conda/environments.txt":                                "/home/u/miniconda3/envs/ds\n",
		}
		dirExists := map[string]bool{
			"/proj": true, "/proj/.venv": true, "/proj/custom_env": true, "/active/venv": true,
			"/home/u/.cache/pypoetry/virtualenvs/proj-xyz-py3.12":  true,
			"/home/u/.cache/pypoetry/virtualenvs/other-abc-py3.11": true,
			"/home/u/miniconda3": true, "/home/u/miniconda3/envs/ds": true, "/home/u/miniconda3/envs/ds/conda-meta": true,
			"/home/u/.pyenv/versions/3.10.14": true, "/home/u/.pyenv/versions/3.10.14/envs/webapp": true,
			"/home/u/.local/share/uv/python/cpython-3.13.1-linux-x86_64-gnu": true,
			"/home/u/.virtualenvs/legacy":                                    true,
		}
		p := probe{
			goos: "linux",
			stat: func(name string) fileStat {
				if dirExists[name] {
					return fileStat{exists: true, isDir: true}
				}
				if execFiles[name] {
					return fileStat{exists: true, isRegular: true, executable: true}
				}
				if _, ok := textFiles[name]; ok {
					return fileStat{exists: true, isRegular: true}
				}
				return fileStat{}
			},
			readFile: func(name string) ([]byte, error) {
				if s, ok := textFiles[name]; ok {
					return []byte(s), nil
				}
				return nil, os.ErrNotExist
			},
			readDir: func(name string) ([]dirEntry, error) {
				if e, ok := dirs[name]; ok {
					return e, nil
				}
				return nil, os.ErrNotExist
			},
			realPath: func(name string) (string, error) {
				// System python and python3 resolve to the same real binary.
				if name == "/usr/bin/python" || name == "/usr/bin/python3" {
					return "/usr/bin/python3.12", nil
				}
				return name, nil
			},
		}

		envs := p.discover(context.Background(), DiscoverOptions{
			WorkspaceRoot: "/proj",
			HomeDir:       "/home/u",
			GOOS:          "linux",
			Env: []string{
				"VIRTUAL_ENV=/active/venv",
				"PATH=/usr/bin",
			},
		})

		gotPaths := make([]string, len(envs))
		for i, e := range envs {
			gotPaths[i] = e.Path
		}
		wantOrderPrefix := []string{
			"/proj/.venv/bin/python",
			"/proj/custom_env/bin/python",
			"/active/venv/bin/python",
			"/home/u/.cache/pypoetry/virtualenvs/proj-xyz-py3.12/bin/python",
			"/home/u/.cache/pypoetry/virtualenvs/other-abc-py3.11/bin/python",
			"/home/u/miniconda3/envs/ds/bin/python",
			"/home/u/.pyenv/versions/3.10.14/bin/python",
			"/home/u/.pyenv/versions/3.10.14/envs/webapp/bin/python",
			"/home/u/.local/share/uv/python/cpython-3.13.1-linux-x86_64-gnu/bin/python3",
			"/home/u/.virtualenvs/legacy/bin/python",
			"/usr/bin/python3",
		}
		if !slices.Equal(gotPaths, wantOrderPrefix) {
			t.Fatalf("discovered paths =\n%v\nwant =\n%v", gotPaths, wantOrderPrefix)
		}
		if envs[5].Version != "3.11.9" || !envs[5].IsConda || envs[5].Source != SourceConda {
			t.Fatalf("conda env metadata = %+v", envs[5])
		}
		if envs[8].Version != "3.13.1" || envs[8].Source != SourceUV {
			t.Fatalf("uv env metadata = %+v", envs[8])
		}
	})

	t.Run("windows virtual probe skips store stub and resolves venv/conda", func(t *testing.T) {
		dirExists := map[string]bool{
			`C:\proj`:                                    true,
			`C:\proj\.venv`:                              true,
			`C:\Users\ada\miniconda3`:                    true,
			`C:\Users\ada\miniconda3\envs`:               true,
			`C:\Users\ada\miniconda3\envs\ml`:            true,
			`C:\Users\ada\miniconda3\envs\ml\conda-meta`: true,
		}
		execFiles := map[string]bool{
			`C:\proj\.venv\Scripts\python.exe`:                                true,
			`C:\Users\ada\miniconda3\envs\ml\python.exe`:                      true,
			`C:\Users\ada\AppData\Local\Microsoft\WindowsApps\python.exe`:     true,
			`C:\Users\ada\AppData\Local\Programs\Python\Python312\python.exe`: true,
		}
		dirs := map[string][]dirEntry{
			`C:\Users\ada\miniconda3\envs`:               {{name: "ml", isDir: true}},
			`C:\Users\ada\AppData\Local\Programs\Python`: {{name: "Python312", isDir: true}},
		}
		p := probe{
			goos: "windows",
			stat: func(name string) fileStat {
				for d := range dirExists {
					if strings.EqualFold(d, name) {
						return fileStat{exists: true, isDir: true}
					}
				}
				for f := range execFiles {
					if strings.EqualFold(f, name) {
						return fileStat{exists: true, isRegular: true, executable: true}
					}
				}
				return fileStat{}
			},
			readDir: func(name string) ([]dirEntry, error) {
				for d, entries := range dirs {
					if strings.EqualFold(d, name) {
						return entries, nil
					}
				}
				return nil, os.ErrNotExist
			},
		}

		envs := p.discover(context.Background(), DiscoverOptions{
			WorkspaceRoot: `C:\proj`,
			HomeDir:       `C:\Users\ada`,
			GOOS:          "windows",
			Env: []string{
				`USERPROFILE=C:\Users\ada`,
				`LOCALAPPDATA=C:\Users\ada\AppData\Local`,
				`PATH=C:\Users\ada\AppData\Local\Microsoft\WindowsApps;C:\Users\ada\AppData\Local\Programs\Python\Python312`,
			},
		})
		for _, e := range envs {
			if strings.Contains(strings.ToLower(e.Path), "windowsapps") {
				t.Fatalf("discovered WindowsApps store stub: %+v", e)
			}
		}
		want := []string{
			`C:\proj\.venv\Scripts\python.exe`,
			`C:\Users\ada\miniconda3\envs\ml\python.exe`,
			`C:\Users\ada\AppData\Local\Programs\Python\Python312\python.exe`,
		}
		got := make([]string, len(envs))
		for i, e := range envs {
			got[i] = e.Path
		}
		if !slices.Equal(got, want) {
			t.Fatalf("windows discovered = %v, want %v", got, want)
		}
		if envs[2].Version != "3.12" {
			t.Fatalf("windows Python312 version = %q, want 3.12", envs[2].Version)
		}

		// Resolving Windows venv without .exe extension and via directory path.
		resDir, err := p.resolve(`.\.venv`, ResolveOptions{WorkspaceRoot: `C:\proj`, HomeDir: `C:\Users\ada`, GOOS: "windows"}, SourceConfigured)
		if err != nil || resDir.Path != `C:\proj\.venv\Scripts\python.exe` {
			t.Fatalf("windows resolve .\\.venv = (%+v, %v)", resDir, err)
		}
		resNoExe, err := p.resolve(`C:\proj\.venv\Scripts\python`, ResolveOptions{WorkspaceRoot: `C:\proj`, HomeDir: `C:\Users\ada`, GOOS: "windows"}, SourceConfigured)
		if err != nil || resNoExe.Path != `C:\proj\.venv\Scripts\python.exe` {
			t.Fatalf("windows resolve without .exe = (%+v, %v)", resNoExe, err)
		}
		resConda, err := p.resolve(`~\miniconda3\envs\ml`, ResolveOptions{WorkspaceRoot: `C:\proj`, HomeDir: `C:\Users\ada`, GOOS: "windows"}, SourceConfigured)
		if err != nil || resConda.Path != `C:\Users\ada\miniconda3\envs\ml\python.exe` || !resConda.IsConda {
			t.Fatalf("windows resolve conda dir = (%+v, %v)", resConda, err)
		}
	})
}

func TestResolveEffectivePrecedenceAndNoSilentFallback(t *testing.T) {
	ws := t.TempDir()
	wsVenv := makeVenv(t, filepath.Join(ws, ".venv"), "3.12.0")
	otherVenv := makeVenv(t, filepath.Join(t.TempDir(), "custom"), "3.11.0")
	vscodeVenv := makeVenv(t, filepath.Join(t.TempDir(), "vscode-env"), "3.10.0")
	sysDir := t.TempDir()
	sysName := "python3"
	if runtime.GOOS == "windows" {
		sysName = "python.exe"
	}
	sysBin := filepath.Join(sysDir, sysName)
	makeExecFile(t, sysBin)

	baseOpts := DiscoverOptions{
		WorkspaceRoot:      ws,
		HomeDir:            t.TempDir(),
		Env:                []string{"PATH=" + sysDir},
		AllowWorkspaceAuto: true,
	}

	// 1. Explicit configured env overrides vscode and workspace .venv.
	got, err := ResolveEffective(context.Background(), otherVenv, vscodeVenv, baseOpts)
	if err != nil || got.Path != otherVenv || got.Source != SourceConfigured {
		t.Fatalf("configured precedence = (%+v, %v), want %q", got, err, otherVenv)
	}

	// 2. Missing configured env returns error (NEVER falls back to .venv or system python).
	if _, err := ResolveEffective(context.Background(), filepath.Join(ws, "does-not-exist"), vscodeVenv, baseOpts); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing configured env err = %v, want ErrNotFound", err)
	}

	// 3. Trusted vscode setting overrides workspace auto-detect when configured is empty.
	got, err = ResolveEffective(context.Background(), "", vscodeVenv, baseOpts)
	if err != nil || got.Path != vscodeVenv || got.Source != SourceVSCode {
		t.Fatalf("vscode precedence = (%+v, %v), want %q", got, err, vscodeVenv)
	}

	// 4. Missing vscode setting returns error (no silent fallback).
	if _, err := ResolveEffective(context.Background(), "", filepath.Join(ws, "missing-vscode-py"), baseOpts); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing vscode env err = %v, want ErrNotFound", err)
	}

	// 5. Auto-detect with AllowWorkspaceAuto=true picks workspace .venv.
	got, err = ResolveEffective(context.Background(), "", "", baseOpts)
	if err != nil || got.Path != wsVenv || got.Source != SourceWorkspace {
		t.Fatalf("auto workspace = (%+v, %v), want %q", got, err, wsVenv)
	}

	// 6. Auto-detect with AllowWorkspaceAuto=false (untrusted) skips workspace .venv and uses system python.
	untrustedOpts := baseOpts
	untrustedOpts.AllowWorkspaceAuto = false
	got, err = ResolveEffective(context.Background(), "", "", untrustedOpts)
	if err != nil || !fsutil.EqualPath(got.Path, sysBin) || got.Source != SourceSystem {
		t.Fatalf("untrusted auto = (%+v, %v), want system %q", got, err, sysBin)
	}

	// 7. No interpreters anywhere returns ErrNoInterpreter.
	emptyProbe := probe{goos: "linux", stat: func(string) fileStat { return fileStat{} }}
	if _, err := emptyProbe.resolveEffective(context.Background(), "", "", DiscoverOptions{GOOS: "linux"}); !errors.Is(err, ErrNoInterpreter) {
		t.Fatalf("empty system err = %v, want ErrNoInterpreter", err)
	}
}

func TestResolveWithStatAndDiscoverRemoteWorkspace(t *testing.T) {
	statFn := func(p string) (exists, isDir, isRegular bool) {
		switch p {
		case "/srv/app/.venv", "/srv/app/.venv/bin":
			return true, true, false
		case "/srv/app/.venv/bin/python":
			return true, false, true
		default:
			return false, false, false
		}
	}
	got, err := ResolveWithStat(".venv", ResolveOptions{WorkspaceRoot: "/srv/app", GOOS: "linux"}, statFn)
	if err != nil || got.Path != "/srv/app/.venv/bin/python" {
		t.Fatalf("ResolveWithStat(.venv) = (%+v, %v)", got, err)
	}
	discovered := DiscoverRemoteWorkspace(context.Background(), "/srv/app", statFn)
	if len(discovered) != 1 || discovered[0].Path != "/srv/app/.venv/bin/python" || discovered[0].Name != ".venv" {
		t.Fatalf("DiscoverRemoteWorkspace = %+v", discovered)
	}
}

func TestShellKindAndFormatRunCommand(t *testing.T) {
	if got := ShellKindFor("zsh", "/bin/zsh", "darwin"); got != ShellPOSIX {
		t.Fatalf("zsh -> %v", got)
	}
	if got := ShellKindFor("fish", "/usr/bin/fish", "linux"); got != ShellFish {
		t.Fatalf("fish -> %v", got)
	}
	if got := ShellKindFor("pwsh", `C:\Program Files\PowerShell\7\pwsh.exe`, "windows"); got != ShellPowerShell {
		t.Fatalf("pwsh -> %v", got)
	}
	if got := ShellKindFor("cmd", `C:\Windows\System32\cmd.exe`, "windows"); got != ShellCmd {
		t.Fatalf("cmd -> %v", got)
	}
	if got := ShellKindFor("wsl:Ubuntu", `C:\Windows\System32\wsl.exe`, "windows"); got != ShellPOSIX {
		t.Fatalf("wsl -> %v", got)
	}
	if got := ShellKindFor("gitbash", `C:\Program Files\Git\bin\bash.exe`, "windows"); got != ShellPOSIX {
		t.Fatalf("gitbash -> %v", got)
	}
	if got := ShellKindFor("custom", `C:\Windows\System32\cmd.exe`, "windows"); got != ShellCmd {
		t.Fatalf("custom cmd -> %v", got)
	}

	cases := []struct {
		name   string
		shell  ShellKind
		interp string
		script string
		want   string
	}{
		{
			name:   "posix simple",
			shell:  ShellPOSIX,
			interp: "/proj/.venv/bin/python",
			script: "/proj/main.py",
			want:   "/proj/.venv/bin/python /proj/main.py",
		},
		{
			name:   "posix spaces and single quote",
			shell:  ShellPOSIX,
			interp: "/Users/o'neil/my proj/.venv/bin/python",
			script: "/Users/o'neil/my proj/hello world.py",
			want:   `'/Users/o'\''neil/my proj/.venv/bin/python' '/Users/o'\''neil/my proj/hello world.py'`,
		},
		{
			name:   "fish escapes backslash and quote",
			shell:  ShellFish,
			interp: `/tmp/a\b'c/python`,
			script: `/tmp/my script.py`,
			want:   `'/tmp/a\\b\'c/python' '/tmp/my script.py'`,
		},
		{
			name:   "powershell call operator and doubled quotes",
			shell:  ShellPowerShell,
			interp: `C:\Users\O'Neil\.venv\Scripts\python.exe`,
			script: `C:\Users\O'Neil\my app\main.py`,
			want:   `& 'C:\Users\O''Neil\.venv\Scripts\python.exe' 'C:\Users\O''Neil\my app\main.py'`,
		},
		{
			name:   "cmd simple and spaced",
			shell:  ShellCmd,
			interp: `C:\my proj\.venv\Scripts\python.exe`,
			script: `C:\my proj\main.py`,
			want:   `"C:\my proj\.venv\Scripts\python.exe" "C:\my proj\main.py"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FormatRunCommand(tc.shell, tc.interp, tc.script)
			if err != nil {
				t.Fatalf("FormatRunCommand: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
		})
	}

	if _, err := FormatRunCommand(ShellPOSIX, "/bin/python\nid", "/app.py"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("newline in interpreter err = %v, want ErrInvalidPath", err)
	}
	if _, err := FormatRunCommand(ShellPowerShell, `C:\python.exe`, "C:\\bad\r\n.py"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("crlf in script err = %v, want ErrInvalidPath", err)
	}
}

func TestWorkingDir(t *testing.T) {
	posix := fsutil.POSIXStyle()
	if got := WorkingDir("/proj/src/app.py", "/proj", posix); got != "/proj" {
		t.Fatalf("inside workspace = %q, want /proj", got)
	}
	if got := WorkingDir("/other/app.py", "/proj", posix); got != "/other" {
		t.Fatalf("outside workspace = %q, want /other", got)
	}
	if got := WorkingDir("/standalone/app.py", "", posix); got != "/standalone" {
		t.Fatalf("standalone = %q, want /standalone", got)
	}
}

func TestActivationEnv(t *testing.T) {
	t.Run("unix venv", func(t *testing.T) {
		env := Env{Path: "/proj/.venv/bin/python", Root: "/proj/.venv", Name: ".venv", Source: SourceWorkspace}
		got := ActivationEnv(env, []string{"PATH=/usr/bin:/bin"}, "darwin")
		if got["VIRTUAL_ENV"] != "/proj/.venv" {
			t.Fatalf("VIRTUAL_ENV = %q", got["VIRTUAL_ENV"])
		}
		if got["PATH"] != "/proj/.venv/bin:/usr/bin:/bin" {
			t.Fatalf("PATH = %q", got["PATH"])
		}
	})

	t.Run("windows conda", func(t *testing.T) {
		env := Env{
			Path:    `C:\miniconda3\envs\ml\python.exe`,
			Root:    `C:\miniconda3\envs\ml`,
			Name:    "ml",
			Source:  SourceConda,
			IsConda: true,
		}
		got := ActivationEnv(env, []string{`Path=C:\Windows\System32`}, "windows")
		if got["CONDA_PREFIX"] != `C:\miniconda3\envs\ml` || got["CONDA_DEFAULT_ENV"] != "ml" {
			t.Fatalf("conda vars = %v", got)
		}
		if !strings.Contains(got["PATH"], `C:\miniconda3\envs\ml\Library\bin;`) || !strings.HasSuffix(got["PATH"], `;C:\Windows\System32`) {
			t.Fatalf("conda PATH = %q", got["PATH"])
		}
	})

	t.Run("system python returns nil", func(t *testing.T) {
		env := Env{Path: "/usr/bin/python3", Source: SourceSystem}
		if got := ActivationEnv(env, []string{"PATH=/usr/bin"}, "linux"); got != nil {
			t.Fatalf("system ActivationEnv = %v, want nil", got)
		}
	})

	t.Run("apply activation env preserves windows Path casing and omits PATH when absent", func(t *testing.T) {
		env := Env{Path: `C:\proj\.venv\Scripts\python.exe`, Root: `C:\proj\.venv`, Name: ".venv"}
		got := ApplyActivationEnv([]string{`Path=C:\Windows\System32`, `FOO=1`}, env, "windows")
		if !slices.Contains(got, `Path=C:\proj\.venv\Scripts;C:\Windows\System32`) {
			t.Fatalf("windows ApplyActivationEnv Path = %v", got)
		}
		if !slices.Contains(got, `VIRTUAL_ENV=C:\proj\.venv`) {
			t.Fatalf("windows ApplyActivationEnv VIRTUAL_ENV = %v", got)
		}

		noPath := ActivationEnv(Env{Path: "/proj/.venv/bin/python", Root: "/proj/.venv", Name: ".venv"}, nil, "linux")
		if _, hasPath := noPath["PATH"]; hasPath {
			t.Fatalf("expected no PATH override when base has no PATH, got %v", noPath)
		}
	})
}
