package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/lspinstall"
	"github.com/Licoy/huncrow/locales"
)

func TestAIAdapterInstallOutcome(t *testing.T) {
	const name = "claude-agent-acp"
	failure := errors.New("download archive:\nunexpected HTTP status 502")
	for _, tc := range []struct {
		label, output, notice string
		err                   error
		failed                bool
	}{
		{"success", locales.AiAdapterInstalled(name), "", nil, false},
		{"canceled", locales.AiAdapterInstallCanceled(name), locales.AiAdapterInstallCanceled(name),
			fmt.Errorf("download archive: %w", context.Canceled), false},
		{"failure", locales.OutputLSPInstallFailed(name, failure.Error()),
			locales.AiAdapterInstallFailed(name, "download archive: unexpected HTTP status 502"), failure, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			epoch := &lspInstallEpoch{ctx: t.Context(), installer: lspinstall.New(lspinstall.Options{Root: t.TempDir(), Env: []string{}})}
			state := &lspInstallState{epoch: epoch, jobs: map[string]lspInstallJob{name: {gen: 2, action: lspInstallRun}}}
			w := &Workbench{lsp: lspState{install: state}, output: outputState{channel: outputLSP}}
			w.completeLSPInstallAction(name, 1, tc.err)
			if len(w.output.lines(outputApp)) != 0 || len(w.toasts) != 0 {
				t.Fatal("obsolete install completion produced a notification")
			}
			w.completeLSPInstallAction(name, 2, tc.err)
			epoch.workers.Wait()
			lines := w.output.lines(outputApp)
			if len(lines) != 1 || lines[0].text != tc.output || lines[0].err != tc.failed || len(w.output.lines(outputLSP)) != 0 {
				t.Fatalf("unexpected installer output: %+v", lines)
			}
			if (state.failures[name].err != nil) != tc.failed || state.aiRefresh != (tc.err == nil) {
				t.Fatalf("failures=%v refresh=%t", state.failures, state.aiRefresh)
			}
			if tc.notice == "" {
				if len(w.toasts) != 0 {
					t.Fatal("success reported an error")
				}
				return
			}
			if len(w.toasts) != 1 || w.toasts[0].Title != tc.notice || w.toasts[0].Action != locales.AiAdapterOutput() {
				t.Fatalf("unexpected notification: %+v", w.toasts)
			}
			w.toasts[0].OnAction()
			if !w.bottomOpen || w.section != sectionOutput || w.output.channel != outputApp || !w.output.tail {
				t.Fatal("notification did not reveal the adapter output")
			}
		})
	}
}

func TestAIAdapterOutputMenuScope(t *testing.T) {
	agent := agents.Agent{ID: "claude-code", Preset: aiAgentPreset("claude-code"), Status: agents.MissingAdapter}
	w := &Workbench{}
	for _, authority := range []string{"", "dev@example.test"} {
		w.remote.authority = authority
		entries := w.aiAgentMenuEntries(agent, false, false, true, false)
		found := slices.ContainsFunc(entries, func(e menuEntry) bool {
			return e.Label == locales.AiAdapterOutput() && !e.Disabled && e.Do != nil
		})
		if found != (authority == "") {
			t.Errorf("installation output available=%v for authority %q", found, authority)
		}
	}
}
