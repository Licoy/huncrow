package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestKotlinProbeIsolatedHandshake(t *testing.T) {
	const helper = "kotlin-probe-helper"
	if os.Args[len(os.Args)-1] == helper {
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Args[len(os.Args)-2], []byte(cwd), 0600); err != nil {
			t.Fatal(err)
		}
		runCodeActionFakeLSPServer()
		os.Exit(0)
	}
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := gitx.InspectWorkspace(ws.Root())
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(t.TempDir(), "cwd")
	args := []string{executable, "-test.run=^TestKotlinProbeIsolatedHandshake$", "--", transcript, helper}
	updates := make(chan func(), 1)
	w := &Workbench{ctx: t.Context(), ws: ws, form: &formDialog{open: true}, updateFn: func(fn func()) { updates <- fn }}
	w.opts.Environ = func() []string { return []string{"GORACE=atexit_sleep_ms=0"} }
	w.trust = workspaceTrust{id: id, ctx: t.Context()}
	f := lspServerForm{dialog: w.form, draft: &lspServerDraft{name: "kotlin-lsp", command: shellenv.JoinCommandLine(args)}}
	f.runProbe(w)
	runNextUpdate(t, updates, "isolated Kotlin handshake")
	if !f.test.isolated || f.test.result == nil || !slices.Equal(f.test.result.Features, []string{"codeAction", "diagnostics"}) {
		t.Fatalf("unexpected probe result: %+v, error %s", f.test.result, f.test.errMessage)
	}
	cwd, err := os.ReadFile(transcript)
	if err != nil || !strings.HasPrefix(filepath.Base(string(cwd)), "huncrow-lsp-probe-") {
		t.Fatalf("probe directory %q, err=%v", cwd, err)
	}
	if _, err := os.Stat(string(cwd)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("probe directory was not removed: %v", err)
	}
}

func TestKotlinProbeTarget(t *testing.T) {
	w := &Workbench{}
	for _, tc := range []struct {
		name, command string
		want          bool
	}{
		{"kotlin-lsp", "/tool/bin/intellij-server", true},
		{"custom", "/tool/bin/kotlin-lsp", true},
		{"custom", `C:\Users\bin\KOTLIN-LSP.CMD`, true},
		{"gopls", "gopls", false},
		{"custom", "unrelated-kotlin-lsp", false},
	} {
		if isolated, msg := w.kotlinProbeTarget(tc.name, tc.command, "/project"); isolated != tc.want || msg != "" {
			t.Errorf("%s %s: isolated=%t message=%q", tc.name, tc.command, isolated, msg)
		}
	}
	if isolated, msg := w.kotlinProbeTarget("kotlin-lsp", "kotlin-lsp", `\\wsl$\Ubuntu\project`); isolated || msg != "" {
		t.Fatalf("inactive WSL probe left its target: isolated=%v message=%q", isolated, msg)
	}
	w.remote.authority = "dev@example.test"
	if isolated, msg := w.kotlinProbeTarget("kotlin-lsp", "kotlin-lsp", "/project"); isolated || msg != "" {
		t.Fatalf("inactive SSH probe left its target: isolated=%v message=%q", isolated, msg)
	}
}

func TestKotlinProbeBusyOnRemoteRuntimes(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mgr := lsp.NewManager(t.TempDir(), []string{"GORACE=atexit_sleep_ms=0"}, []lsp.ServerSpec{{
		Name: "custom", Languages: []string{"kotlin"},
		Command: []string{exe, "-test.run=^TestCodeActionEndToEndWithFakeLSPServer$", "--", "code-action-fake-lsp-helper"},
	}})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := mgr.Restart("custom"); err != nil {
		t.Fatal(err)
	}
	w := &Workbench{lsp: lspState{mgr: mgr}}
	for _, root := range []string{`\\wsl.localhost\Ubuntu\project`, "/project"} {
		if root == "/project" {
			w.remote.authority = "dev@example.test"
		}
		isolated, msg := w.kotlinProbeTarget("kotlin-lsp", "kotlin-lsp", root)
		if isolated || msg != locales.LspProbeKotlinBusy() {
			t.Fatalf("busy Kotlin workspace %q: isolated=%v message=%q", root, isolated, msg)
		}
	}
}
