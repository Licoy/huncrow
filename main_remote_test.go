package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/remotessh"
)

func TestConfigureRemoteDevProvider(t *testing.T) {
	dataDir := t.TempDir()
	provider := configureRemoteDevProvider(dataDir, "0.3.0")
	gb, ok := provider.(*remotessh.GoBuildProvider)
	if !ok || gb == nil {
		t.Fatalf("configureRemoteDevProvider() = %T, want *remotessh.GoBuildProvider", provider)
	}
	if !hasRemoteServerSource(gb.RepoDir) {
		t.Fatalf("RepoDir %q missing go.mod or cmd/huncrow-remote/main.go", gb.RepoDir)
	}
	if wantCache := filepath.Join(dataDir, "remote-cache"); gb.CacheDir != wantCache {
		t.Fatalf("CacheDir = %q, want %q", gb.CacheDir, wantCache)
	}
	if gb.LDFlags != "-s -w -X main.Version=0.3.0" {
		t.Fatalf("LDFlags = %q", gb.LDFlags)
	}

	// Missing dataDir disables dev provider.
	if got := configureRemoteDevProvider("", "0.3.0"); got != nil {
		t.Fatalf("empty dataDir returned %#v, want nil", got)
	}

	// Invalid explicit HUNCROW_REMOTE_REPO disables dev provider instead of silently falling back.
	emptyDir := t.TempDir()
	t.Setenv("HUNCROW_REMOTE_REPO", emptyDir)
	if got := configureRemoteDevProvider(dataDir, "0.3.0"); got != nil {
		t.Fatalf("invalid HUNCROW_REMOTE_REPO returned %#v, want nil", got)
	}

	// Valid explicit HUNCROW_REMOTE_REPO is honored.
	customRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(customRepo, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(customRepo, "cmd", "huncrow-remote"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customRepo, "cmd", "huncrow-remote", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUNCROW_REMOTE_REPO", customRepo)
	provider = configureRemoteDevProvider(dataDir, "0.3.0")
	gb, ok = provider.(*remotessh.GoBuildProvider)
	if !ok || gb == nil || gb.RepoDir != customRepo {
		t.Fatalf("custom HUNCROW_REMOTE_REPO provider = %#v, want RepoDir=%q", provider, customRepo)
	}
}
