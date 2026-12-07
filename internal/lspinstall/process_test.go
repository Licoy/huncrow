package lspinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

const (
	testProcessEnv    = "HUNCROW_LSPINSTALL_TEST_PROCESS"
	testNPMEntry      = "node_modules/pyright/langserver.index.js"
	testCodexNPMEntry = "node_modules/@agentclientprotocol/codex-acp/dist/index.js"
	testArgsFile      = "test-invocation.json"
)

type testInvocation struct {
	Runner, Config, GOBIN string
	Args                  []string
	Proxy, NPMProxy       string
}

func TestMain(m *testing.M) {
	if mode := os.Getenv(testProcessEnv); mode != "" {
		if err := runInstallerTestProcess(mode); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(7)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runInstallerTestProcess(mode string) error {
	args := os.Args[1:]
	call := testInvocation{Runner: os.Args[0], Args: args, Config: os.Getenv("npm_config_registry"), GOBIN: os.Getenv("GOBIN")}
	switch {
	case len(args) == 1 && args[0] == "--version":
		if logPath := os.Getenv("HUNCROW_LSPINSTALL_TEST_VERSION_LOG"); logPath != "" {
			f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				return err
			}
			_, writeErr := f.WriteString("1\n")
			closeErr := f.Close()
			if writeErr != nil {
				return writeErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		fmt.Println(os.Getenv("HUNCROW_LSPINSTALL_TEST_NODE_VERSION"))
		return nil
	case mode == "error":
		fmt.Fprint(os.Stdout, "discarded output prefix", strings.Repeat("x", 5000), "\nlast stdout")
		return errors.New("last stderr")
	case strings.HasPrefix(mode, "managed-proxy-"):
		return testManagedProxyProcess(mode, args)
	case len(args) == 2 && args[0] == "install":
		if call.GOBIN == "" {
			return errors.New("GOBIN missing")
		}
		if err := writeInstallerTestFile(filepath.Join(call.GOBIN, testExecutable("gopls")), []byte("gopls")); err != nil {
			return err
		}
		return writeInstallerInvocation(filepath.Dir(call.GOBIN), call)
	case len(args) > 4 && filepath.Base(args[0]) == "npm-cli.js" && args[1] == "install" && args[2] == "--prefix":
		prefix := args[3]
		if mode == "record-proxy" {
			call.Proxy = os.Getenv("https_proxy")
			call.NPMProxy = os.Getenv("npm_config_https_proxy")
		}
		entry := testNPMEntry
		if strings.HasPrefix(args[len(args)-1], "@agentclientprotocol/codex-acp@") {
			entry = testCodexNPMEntry
		}
		if err := writeInstallerTestFile(filepath.Join(prefix, filepath.FromSlash(entry)), []byte("npm entry")); err != nil {
			return err
		}
		return writeInstallerInvocation(prefix, call)
	default:
		return fmt.Errorf("unexpected installer arguments: %q", args)
	}
}

func TestInstallGoCommandAndErrors(t *testing.T) {
	bin := t.TempDir()
	platform := installerTestPlatform()
	spec := packageSpec{version: "v0.24.0", kind: kindGo}
	makeInstaller := func(root, pathValue, mode string) *Installer {
		in := New(Options{Root: root, Platform: platform, Env: []string{
			"PATH=" + pathValue, testProcessEnv + "=" + mode, "GOBIN=should-be-overridden", "GORACE=atexit_sleep_ms=0",
		}})
		in.packages = map[string]packageSpec{"gopls": spec}
		return in
	}
	missing := makeInstaller(t.TempDir(), t.TempDir(), "ok")
	if a := missing.Available("gopls"); a.Supported || a.Reason != ReasonNeedsGo || a.Version != spec.version {
		t.Fatalf("Go availability = %+v", a)
	}
	if _, err := missing.Install(t.Context(), "gopls", nil); !errors.Is(err, ErrNeedsGo) {
		t.Fatalf("install without Go = %v", err)
	}

	runner := filepath.Join(bin, testExecutable("go"))
	copyInstallerTestBinary(t, runner)
	root := t.TempDir()
	in := makeInstaller(root, bin, "ok")
	var stages []Progress
	installed, err := in.Install(t.Context(), "gopls", func(p Progress) { stages = append(stages, p) })
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "gopls", spec.version)
	expected := []string{filepath.Join(dir, "bin", testExecutable("gopls"))}
	if !slices.Equal(installed.Command, expected) || !slices.Equal(stages, []Progress{{Stage: StageInstall}}) {
		t.Fatalf("installed = %+v, progress = %+v", installed, stages)
	}
	call := readInstallerInvocation(t, dir)
	if call.Runner != runner || !slices.Equal(call.Args, []string{"install", "golang.org/x/tools/gopls@" + spec.version}) ||
		!containsPath(filepath.Join(root, ".tmp"), call.GOBIN) || filepath.Base(call.GOBIN) != "bin" {
		t.Fatalf("Go invocation = %+v", call)
	}
	assertInstallContents(t, installed.Command[0], "gopls")

	checkFailure := func(err error) {
		t.Helper()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 7 || strings.Contains(err.Error(), "discarded output prefix") ||
			!strings.Contains(err.Error(), "last stdout") || !strings.Contains(err.Error(), "last stderr") {
			t.Fatalf("Go process error = %v", err)
		}
	}
	failed := makeInstaller(t.TempDir(), bin, "error")
	_, err = failed.Install(t.Context(), "gopls", nil)
	checkFailure(err)
	proxy := testInstallerProxySave(t, testInstallerProxyService(t, nil), settings.ProxyModeDirect, 32110)
	_, err = failed.InstallWithOptions(t.Context(), "gopls", InstallOptions{Proxy: &proxy})
	checkFailure(err)
	assertEmptyInstallTemp(t, failed.root)
}

func TestNPMSystemNodeAndCLI(t *testing.T) {
	in, npmSpec, node := newInstallerNPMTest(t, "v22.22.2")
	cli := filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npm-cli.js")
	if err := writeInstallerTestFile(cli, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if a := in.Available("pyright"); !a.Supported || a.Size != 0 {
		t.Fatalf("system npm availability = %+v", a)
	}
	installed, err := in.Install(t.Context(), "pyright", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(in.root, "pyright", npmSpec.version)
	assertNPMInvocation(t, readInstallerInvocation(t, wantDir), node, cli, npmSpec.packages)
	if want := []string{node, filepath.Join(wantDir, filepath.FromSlash(testNPMEntry)), "--stdio"}; !slices.Equal(installed.Command, want) {
		t.Fatalf("pyright command = %q, want %q", installed.Command, want)
	}
	if _, ok := in.Installed("node"); ok {
		t.Fatal("system Node was recorded as portable")
	}
}

func TestNPMSystemNodeProbeCached(t *testing.T) {
	in, _, node := newInstallerNPMTest(t, "v22.22.2")
	cli := filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npm-cli.js")
	if err := writeInstallerTestFile(cli, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "node-version-calls.log")
	in.env = append(in.env, "HUNCROW_LSPINSTALL_TEST_VERSION_LOG="+logPath)

	for _, name := range []string{"pyright", "other", "pyright", "other"} {
		a := in.Available(name)
		if !a.Supported || a.Size != 0 {
			t.Fatalf("Available(%q) = %+v, want supported with zero download size", name, a)
		}
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 1 {
		t.Fatalf("node --version invocations = %d (%q), want 1 cached probe", len(lines), string(data))
	}
}

func TestNPMPortableNodeFallback(t *testing.T) {
	for _, tt := range []struct {
		name, version string
		portableLSP   bool
	}{
		{"old system Node", "v13.9.0", true},
		{"system Node without npm", "v14.0.0", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testPortableNPM(t, tt.version, tt.portableLSP)
		})
	}
}

func testPortableNPM(t *testing.T, systemVersion string, usePortableForLSP bool) {
	in, npmSpec, node := newInstallerNPMTest(t, systemVersion)
	portable := in.packages["node"]
	portableAsset := portable.assets[in.platform.key()]
	downloads := 0
	in.archive = func(_ context.Context, _ *http.Client, a asset, path string, report func(Progress)) error {
		downloads++
		report(Progress{Stage: StageDownload, Done: a.size, Total: a.size})
		executable := filepath.Join(path, a.executable)
		copyInstallerTestBinary(t, executable)
		return writeInstallerTestFile(filepath.Join(filepath.Dir(executable), "node_modules", "npm", "bin", "npm-cli.js"), []byte("fixture"))
	}
	if a := in.Available("pyright"); !a.Supported || a.Size != portableAsset.size {
		t.Fatalf("portable npm availability = %+v", a)
	}
	uninstallAttempt := false
	installed, err := in.Install(t.Context(), "pyright", func(p Progress) {
		if p.Stage == StageInstall {
			uninstallAttempt = true
			if err := in.Uninstall("node"); err == nil {
				t.Error("uninstalled Node used by current npm operation")
			}
		}
	})
	if err != nil || !uninstallAttempt {
		t.Fatalf("portable install = %+v, %v, reached npm=%v", installed, err, uninstallAttempt)
	}
	runtime, ok := in.Installed("node")
	if !ok || runtime.Version != portable.version {
		t.Fatalf("portable Node = %+v, %v", runtime, ok)
	}
	portableNode := runtime.Command[0]
	cli := filepath.Join(filepath.Dir(portableNode), "node_modules", "npm", "bin", "npm-cli.js")
	dir := filepath.Join(in.root, "pyright", npmSpec.version)
	assertNPMInvocation(t, readInstallerInvocation(t, dir), portableNode, cli, npmSpec.packages)
	wantRuntime := node
	if usePortableForLSP {
		wantRuntime = portableNode
	}
	if want := []string{wantRuntime, filepath.Join(dir, filepath.FromSlash(testNPMEntry)), "--stdio"}; !slices.Equal(installed.Command, want) {
		t.Fatalf("portable pyright command = %q, want %q", installed.Command, want)
	}
	if a := in.Available("pyright"); !a.Supported || a.Size != 0 {
		t.Fatalf("reused portable Node availability = %+v", a)
	}
	if _, err := in.Install(t.Context(), "other", nil); err != nil || downloads != 1 {
		t.Fatalf("second server install = %v, Node installations=%d", err, downloads)
	}
	if usePortableForLSP {
		if err := in.Uninstall("node"); err == nil {
			t.Fatal("uninstalled Node used by an installed language server")
		}
		if err := in.Uninstall("pyright"); err != nil {
			t.Fatal(err)
		}
		if err := in.Uninstall("other"); err != nil {
			t.Fatal(err)
		}
	}
	if err := in.Uninstall("node"); err != nil {
		t.Fatal(err)
	}
	assertAbsentInstallPath(t, portableNode)
}

func newInstallerNPMTest(t *testing.T, version string) (*Installer, packageSpec, string) {
	t.Helper()
	bin := t.TempDir()
	node := filepath.Join(bin, testExecutable("node"))
	copyInstallerTestBinary(t, node)
	platform := installerTestPlatform()
	in := New(Options{Root: t.TempDir(), Platform: platform, Env: []string{
		"PATH=" + bin, testProcessEnv + "=ok", "HUNCROW_LSPINSTALL_TEST_NODE_VERSION=" + version,
		"npm_config_registry=https://registry.invalid", "GORACE=atexit_sleep_ms=0",
	}})
	npmSpec := packageSpec{kind: kindNPM, version: "1.2.3", packages: []string{"pyright@1.2.3", "typescript@6.0.3"}, entry: testNPMEntry, minNode: "14.0.0", args: []string{"--stdio"}}
	in.packages = map[string]packageSpec{"pyright": npmSpec, "other": npmSpec,
		"node": installerArchive(platform, "v26.14.0", asset{executable: testExecutable("node"), size: 64}),
	}
	return in, npmSpec, node
}

func assertNPMInvocation(t *testing.T, call testInvocation, node, cli string, packages []string) {
	t.Helper()
	if len(call.Args) < 4 {
		t.Fatalf("npm invocation = %+v", call)
	}
	want := append([]string{cli, "install", "--prefix", call.Args[3], "--no-audit", "--no-fund", "--ignore-scripts", "--omit=dev"}, packages...)
	if call.Runner != node || call.Config != "https://registry.invalid" || !filepath.IsAbs(call.Args[3]) || !slices.Equal(call.Args, want) {
		t.Fatalf("npm invocation = %+v, want %q", call, want)
	}
}

func copyInstallerTestBinary(t *testing.T, destination string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeInstallerTestFile(destination, data); err != nil {
		t.Fatal(err)
	}
}

func writeInstallerTestFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o755)
}

func writeInstallerInvocation(dir string, invocation testInvocation) error {
	data, err := json.Marshal(invocation)
	if err != nil {
		return err
	}
	return writeInstallerTestFile(filepath.Join(dir, testArgsFile), data)
}

func readInstallerInvocation(t *testing.T, dir string) testInvocation {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, testArgsFile))
	if err != nil {
		t.Fatal(err)
	}
	var invocation testInvocation
	if err := json.Unmarshal(data, &invocation); err != nil {
		t.Fatal(err)
	}
	return invocation
}
