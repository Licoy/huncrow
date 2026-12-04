package format

import (
	"context"
	"errors"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

type fakeRemoteRunner struct {
	lookFn func(ctx context.Context, workspace string, f settings.Formatter) (string, error)
	runFn  func(ctx context.Context, job Job) (string, error)
}

func (f fakeRemoteRunner) Look(ctx context.Context, workspace string, fmtCfg settings.Formatter) (string, error) {
	return f.lookFn(ctx, workspace, fmtCfg)
}

func (f fakeRemoteRunner) Run(ctx context.Context, job Job) (string, error) {
	return f.runFn(ctx, job)
}

func TestRemoteRunnerRunAndLook(t *testing.T) {
	var gotWorkspace string
	var gotJob Job
	runner := fakeRemoteRunner{
		lookFn: func(_ context.Context, workspace string, _ settings.Formatter) (string, error) {
			gotWorkspace = workspace
			return "/usr/local/bin/gofmt", nil
		},
		runFn: func(_ context.Context, job Job) (string, error) {
			gotJob = job
			return "package main\r\n\r\nfunc main() {}\r\n", nil
		},
	}

	cfg := settings.Formatter{Command: []string{"gofmt"}}
	resolved, err := LookRemote(t.Context(), runner, "/home/alice/repo", cfg)
	if err != nil {
		t.Fatalf("LookRemote: %v", err)
	}
	if resolved != "/usr/local/bin/gofmt" || gotWorkspace != "/home/alice/repo" {
		t.Fatalf("LookRemote got (%q, ws=%q)", resolved, gotWorkspace)
	}

	orig := "package main\nfunc main(){}\n"
	formatted, err := Run(t.Context(), Job{
		Name:      "gofmt",
		Formatter: cfg,
		Path:      "/home/alice/repo/main.go",
		Workspace: "/home/alice/repo",
		Text:      orig,
		Remote:    runner,
	})
	if err != nil {
		t.Fatalf("Run remote: %v", err)
	}
	if gotJob.Path != "/home/alice/repo/main.go" {
		t.Fatalf("remote job path = %q", gotJob.Path)
	}
	want := "package main\n\nfunc main() {}\n"
	if formatted != want {
		t.Fatalf("formatted = %q, want %q", formatted, want)
	}
	// Edits remain client-side.
	edits := Edits(orig, formatted)
	if len(edits) == 0 {
		t.Fatal("expected non-empty client-side Edits")
	}

	// Empty output on non-empty input still yields ErrEmptyOutput wrapped in *RunError.
	emptyRunner := fakeRemoteRunner{
		runFn: func(context.Context, Job) (string, error) { return "", nil },
	}
	_, err = Run(t.Context(), Job{Name: "gofmt", Formatter: cfg, Text: orig, Remote: emptyRunner})
	if !errors.Is(err, ErrEmptyOutput) {
		t.Fatalf("expected ErrEmptyOutput, got %v", err)
	}
}
