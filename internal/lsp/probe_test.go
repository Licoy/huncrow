package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fakeProbeSpec(t *testing.T, config fakeConfig) (ServerSpec, string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	value, transcript := fakeServerConfig(t, config)
	return ServerSpec{
		Command: []string{executable}, InitOptions: json.RawMessage(`{"test":true}`),
		Env: []string{fakeServerEnv + "=" + value, "GORACE=atexit_sleep_ms=0", "HUNCROW_TEST_PROBE=overlay"},
	}, transcript
}

func TestProbeHandshake(t *testing.T) {
	spec, transcript := fakeProbeSpec(t, fakeConfig{
		EnvironmentKeys: []string{"HUNCROW_TEST_PROBE"},
		Capabilities: json.RawMessage(`{
			"completionProvider": {}, "hoverProvider": true, "definitionProvider": {},
			"referencesProvider": {}, "renameProvider": true, "documentFormattingProvider": {},
			"codeActionProvider": true, "signatureHelpProvider": {},
			"documentSymbolProvider": true, "semanticTokensProvider": {},
			"inlayHintProvider": {}, "diagnosticProvider": {},
			"declarationProvider": true, "implementationProvider": {}
		}`),
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	env := append(os.Environ(), "HUNCROW_TEST_PROBE=base")
	got, err := Probe(ctx, env, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"codeAction", "completion", "definition", "diagnostics", "documentSymbol", "formatting", "hover", "implementation", "references", "rename"}
	if got.Executable != spec.Command[0] || got.ServerName != "test" || got.Version != "1.2.3" ||
		got.Elapsed <= 0 || !slices.Equal(got.Features, want) {
		t.Fatalf("Probe result = %+v, want features %v", got, want)
	}
	verifyProbeHandshake(t, transcript)
}

func verifyProbeHandshake(t *testing.T, transcript string) {
	t.Helper()
	all := events(t, transcript)
	var methods []string
	for _, event := range all {
		methods = append(methods, event.Method)
	}
	if want := []string{"start", "initialize", "initialized", "shutdown", "exit"}; !slices.Equal(methods, want) {
		t.Fatalf("Probe sent %v, want %v", methods, want)
	}
	if env := decodeParams[map[string]string](t, all[0]); env["HUNCROW_TEST_PROBE"] != "overlay" {
		t.Errorf("process environment = %v", env)
	}
	init := decodeParams[struct {
		RootURI               string
		InitializationOptions json.RawMessage
	}](t, all[1])
	if string(init.InitializationOptions) != `{"test":true}` {
		t.Errorf("initialization options = %s", init.InitializationOptions)
	}
	root, err := uriPath(init.RootURI)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("probe workspace %q was not removed: %v", root, err)
	}
	assertFakeProbeExited(t, transcript)
}

func TestProbeFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		config   fakeConfig
		kind     ProbeErrorKind
		exitCode int
		stderr   string
	}{
		{"exited", fakeConfig{CrashImmediately: true}, ProbeExited, 1, "intentional startup crash"},
		{"banner", fakeConfig{ProbeMode: "banner"}, ProbeNotLSP, -1, "fake server stderr"},
		{"other-first-header", fakeConfig{ProbeMode: "other-header"}, ProbeNotLSP, -1, "fake server stderr"},
		{"closed-stdout", fakeConfig{ProbeMode: "close-stdout"}, ProbeNotLSP, -1, "fake server stderr"},
		{"rejected", fakeConfig{ProbeMode: "reject"}, ProbeRejected, -1, "fake server stderr"},
		{"descendant", fakeConfig{ProbeMode: "exit-with-child"}, ProbeExited, 1, "intentional startup crash with child"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.config.Gate = filepath.Join(root, "unreleased-guard")
			spec, transcript := fakeProbeSpec(t, tc.config)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err := Probe(ctx, nil, spec, root)
			got := assertProbeError(t, err, tc.kind)
			wantExitCode := got.ExitCode == tc.exitCode || tc.kind == ProbeRejected && got.ExitCode == 0
			if !wantExitCode || !strings.Contains(got.Stderr, tc.stderr) {
				t.Errorf("Probe error = %+v, want exit %d and stderr containing %q", *got, tc.exitCode, tc.stderr)
			}
			if ctx.Err() != nil {
				t.Errorf("probe returned after context ended: %v", ctx.Err())
			}
			assertFakeProbeExited(t, transcript)
			if tc.config.ProbeMode == "exit-with-child" {
				children := matchingEvents(t, transcript, "pipe-holder")
				if len(children) != 1 {
					t.Fatalf("pipe holders started = %d", len(children))
				}
				pid := decodeParams[int](t, children[0])
				waitFor(t, time.Second, "descendant exit", func() bool { return probePIDExited(t, pid) })
			}
		})
	}
}

func TestProbeMissingAndStartFailed(t *testing.T) {
	root := t.TempDir()
	command := filepath.Join(root, "invalid.exe")
	_, err := Probe(t.Context(), nil, ServerSpec{Command: []string{command}}, root)
	assertProbeError(t, err, ProbeNotFound)
	if err := os.WriteFile(command, []byte("not a valid executable"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = Probe(t.Context(), nil, ServerSpec{Command: []string{command}}, root)
	assertProbeError(t, err, ProbeStartFailed)
}

func TestProbeTimeout(t *testing.T) {
	root := t.TempDir()
	spec, transcript := fakeProbeSpec(t, fakeConfig{Gate: filepath.Join(root, "unreleased-guard")})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := Probe(ctx, nil, spec, root)
	got := assertProbeError(t, err, ProbeTimeout)
	if !errors.Is(got, context.DeadlineExceeded) || got.ExitCode != -1 {
		t.Errorf("probe timeout = %+v", *got)
	}
	assertFakeProbeExited(t, transcript)
}

func TestProbeForcesUnresponsiveShutdown(t *testing.T) {
	spec, transcript := fakeProbeSpec(t, fakeConfig{IgnoreShutdown: true})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got, err := Probe(ctx, nil, spec, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil || got.Elapsed > 4*time.Second || len(matchingEvents(t, transcript, "shutdown")) != 1 {
		t.Errorf("forced shutdown took %v, transcript %v", got.Elapsed, events(t, transcript))
	}
	assertFakeProbeExited(t, transcript)
}

func TestProbeFeaturesOmitUnadvertised(t *testing.T) {
	features := probeFeatures(map[string]json.RawMessage{
		"completionProvider":     json.RawMessage("null"),
		"definitionProvider":     json.RawMessage("false"),
		"hoverProvider":          json.RawMessage("true"),
		"implementationProvider": json.RawMessage("false"),
		"referencesProvider":     json.RawMessage("true"),
		"renameProvider":         json.RawMessage("{}"),
		"signatureHelpProvider":  json.RawMessage("{}"),
		"semanticTokensProvider": json.RawMessage("{}"),
		"inlayHintProvider":      json.RawMessage("true"),
	})
	if !slices.Equal(features, []string{"hover", "references", "rename"}) {
		t.Errorf("features = %v, want [hover references rename]", features)
	}
}

func TestStderrTailRetainsLastFourKiB(t *testing.T) {
	var tail stderrTail
	first := strings.Repeat("x", stderrTailSize+1)
	last := "last diagnostic\n "
	for _, chunk := range []string{"old line\n", first, last} {
		if n, err := tail.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatalf("stderr write returned %d, %v", n, err)
		}
	}
	got := tail.String()
	want := first[len(first)-stderrTailSize+len(last):] + strings.TrimSpace(last)
	if got != want {
		t.Errorf("stderr tail length = %d, want %d and the latest diagnostic", len(got), len(want))
	}
}

func assertProbeError(t *testing.T, err error, kind ProbeErrorKind) *ProbeError {
	t.Helper()
	var failure *ProbeError
	if !errors.As(err, &failure) || failure.Kind != kind {
		t.Fatalf("Probe error = %+v (%v), want kind %v", failure, err, kind)
	}
	return failure
}

func assertFakeProbeExited(t *testing.T, transcript string) {
	t.Helper()
	boots := matchingEvents(t, transcript, "start")
	if len(boots) != 1 {
		t.Fatalf("server starts = %d, want 1", len(boots))
	}
	if !probePIDExited(t, boots[0].PID) {
		t.Errorf("probe process %d remains", boots[0].PID)
	}
}

func TestServerInfoDisplayVersion(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{" 1.2.3 ", "1.2.3"},
		{`{"GoVersion":"go1.25.0","Version":"v0.21.1"}`, "v0.21.1"},
		{"{not json", "{not json"},
	} {
		if got := (serverInfo{Version: tc.in}).displayVersion(); got != tc.want {
			t.Errorf("displayVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
