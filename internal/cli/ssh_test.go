package cli

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseRemoteFlag(t *testing.T) {
	wd := t.TempDir()
	args := []string{
		"--remote", "ssh-remote+Alice@Dev-Box:2222",
		"-r",
		"/nonexistent/remote/repo/",
		"/nonexistent/remote/./repo",
		"/nonexistent/remote/Repo",
		"--goto", "/nonexistent/remote/repo/main.go:42:7",
		"-g", "/nonexistent/remote/repo/README.md",
		"-g", "/nonexistent/remote/repo/main.go:10",
		"/nonexistent/remote/my project",
	}
	req, err := Parse(args, wd)
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}
	want := Request{
		RemoteAuthority: "Alice@dev-box:2222",
		ReuseWindow:     true,
		Folders: []string{
			"ssh://Alice@dev-box:2222/nonexistent/remote/repo",
			"ssh://Alice@dev-box:2222/nonexistent/remote/Repo",
			"ssh://Alice@dev-box:2222/nonexistent/remote/my%20project",
		},
		Files: []Target{
			{Path: "ssh://Alice@dev-box:2222/nonexistent/remote/repo/main.go", Line: 42, Column: 7},
			{Path: "ssh://Alice@dev-box:2222/nonexistent/remote/repo/README.md"},
		},
	}
	if !reflect.DeepEqual(req, want) {
		t.Fatalf("Parse() = %#v,\nwant %#v", req, want)
	}
	if req.Empty() {
		t.Fatal("Request.Empty() = true, want false")
	}
}

func TestParseRemoteEqualsAndEmptyPaths(t *testing.T) {
	wd := t.TempDir()
	req, err := Parse([]string{"--remote=ssh-remote+[::1]:2222", "-n"}, wd)
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}
	want := Request{
		RemoteAuthority: "[::1]:2222",
		NewWindow:       true,
	}
	if !reflect.DeepEqual(req, want) {
		t.Fatalf("Parse() = %#v, want %#v", req, want)
	}
	if req.Empty() {
		t.Fatal("Request with RemoteAuthority should not be Empty()")
	}
}

func TestParseRemoteEndOfOptions(t *testing.T) {
	wd := t.TempDir()
	req, err := Parse([]string{"--remote", "ssh-remote+dev-box", "--", "/srv/-weird", "ssh://other-box/srv/app"}, wd)
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}
	want := Request{
		RemoteAuthority: "dev-box",
		Folders: []string{
			"ssh://dev-box/srv/-weird",
			"ssh://other-box/srv/app",
		},
	}
	if !reflect.DeepEqual(req, want) {
		t.Fatalf("Parse() = %#v, want %#v", req, want)
	}
}

func TestParseDirectSSHURIs(t *testing.T) {
	wd := t.TempDir()
	writeCLIFile(t, wd, "local.go")
	args := []string{
		"ssh://Dev-Box/home/alice/repo/",
		"ssh://dev-box/home/alice/./repo",
		"ssh://alice@10.0.0.5:2222/srv/app",
		"ssh://[::1]:2222/home/alice/my%20repo",
		"-g", "ssh://dev-box/home/alice/main.go",
		"--goto", "ssh://alice@10.0.0.5:2222/srv/app/server.go:18",
		"-g", "ssh://[::1]:2222/home/alice/my%20file.go:9:4",
		"local.go",
	}
	req, err := Parse(args, wd)
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}
	want := Request{
		Folders: []string{
			"ssh://dev-box/home/alice/repo",
			"ssh://alice@10.0.0.5:2222/srv/app",
			"ssh://[::1]:2222/home/alice/my%20repo",
		},
		Files: []Target{
			{Path: "ssh://dev-box/home/alice/main.go"},
			{Path: "ssh://alice@10.0.0.5:2222/srv/app/server.go", Line: 18},
			{Path: "ssh://[::1]:2222/home/alice/my%20file.go", Line: 9, Column: 4},
			{Path: filepath.Join(wd, "local.go")},
		},
	}
	if !reflect.DeepEqual(req, want) {
		t.Fatalf("Parse() = %#v,\nwant %#v", req, want)
	}
}

func TestParseRemoteErrors(t *testing.T) {
	wd := t.TempDir()
	usageCases := []struct {
		name    string
		goos    string
		args    []string
		wantArg string
		wantMsg string
	}{
		{
			name:    "missing value",
			goos:    "linux",
			args:    []string{"--remote"},
			wantArg: "--remote",
			wantMsg: "--remote requires a remote target",
		},
		{
			name:    "empty value",
			goos:    "linux",
			args:    []string{"--remote", ""},
			wantArg: "--remote",
			wantMsg: "--remote requires a remote target",
		},
		{
			name:    "empty equals value",
			goos:    "linux",
			args:    []string{"--remote="},
			wantArg: "--remote",
			wantMsg: "--remote requires a remote target",
		},
		{
			name:    "flag as value",
			goos:    "linux",
			args:    []string{"--remote", "-r"},
			wantArg: "--remote",
			wantMsg: "--remote requires a remote target",
		},
		{
			name:    "missing ssh-remote prefix",
			goos:    "linux",
			args:    []string{"--remote", "dev-box"},
			wantArg: "--remote",
			wantMsg: "invalid --remote value",
		},
		{
			name:    "invalid authority",
			goos:    "linux",
			args:    []string{"--remote", "ssh-remote+dev-box:99999"},
			wantArg: "--remote",
			wantMsg: "invalid --remote value",
		},
		{
			name:    "wsl then remote on windows",
			goos:    "windows",
			args:    []string{"--wsl", "Ubuntu", "--remote", "ssh-remote+dev-box", "/home/alice"},
			wantArg: "--remote",
			wantMsg: "--wsl and --remote cannot be combined",
		},
		{
			name:    "remote then wsl on windows",
			goos:    "windows",
			args:    []string{"--remote", "ssh-remote+dev-box", "--wsl", "Ubuntu", "/home/alice"},
			wantArg: "--wsl",
			wantMsg: "--wsl and --remote cannot be combined",
		},
		{
			name:    "remote then wsl on darwin",
			goos:    "darwin",
			args:    []string{"--remote", "ssh-remote+dev-box", "--wsl", "Ubuntu", "/home/alice"},
			wantArg: "--wsl",
			wantMsg: "--wsl and --remote cannot be combined",
		},
		{
			name:    "relative path with remote",
			goos:    "linux",
			args:    []string{"--remote", "ssh-remote+dev-box", "relative/repo"},
			wantArg: "relative/repo",
			wantMsg: "absolute POSIX path",
		},
		{
			name:    "tilde path with remote",
			goos:    "linux",
			args:    []string{"--remote", "ssh-remote+dev-box", "~/repo"},
			wantArg: "~/repo",
			wantMsg: "absolute POSIX path",
		},
		{
			name:    "relative goto path with remote",
			goos:    "linux",
			args:    []string{"--remote", "ssh-remote+dev-box", "-g", "main.go:10"},
			wantArg: "main.go",
			wantMsg: "absolute POSIX path",
		},
	}

	for _, tc := range usageCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(tc.goos, tc.args, wd)
			var usage *UsageError
			if !errors.As(err, &usage) {
				t.Fatalf("parse(%s, %q) error = %v, want *UsageError", tc.goos, tc.args, err)
			}
			if usage.Arg != tc.wantArg || !strings.Contains(usage.Error(), tc.wantMsg) {
				t.Fatalf("parse(%s, %q) UsageError = (%q, %q), want arg %q containing %q",
					tc.goos, tc.args, usage.Arg, usage.Error(), tc.wantArg, tc.wantMsg)
			}
		})
	}

	invalidURIs := [][]string{
		{"ssh://"},
		{"ssh://dev-box"},
		{"ssh://dev-box:2222"},
		{"ssh://[::1]:2222"},
		{"-g", "ssh://dev-box:2222"},
		{"-g", "ssh://[::1]:2222"},
		{"ssh://dev-box/home?query=1"},
		{"ssh://dev-box/home#frag"},
		{"ssh://dev-box/bad%ZZ"},
		{"--remote", "ssh-remote+dev-box", "/home/bad\x00path"},
	}
	for _, args := range invalidURIs {
		if _, err := Parse(args, wd); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", args)
		}
	}
}

func TestRemoteUsageAndArgumentOpenFiles(t *testing.T) {
	if !strings.Contains(Usage("huncrow-test"), "--remote ssh-remote+HOST") {
		t.Errorf("Usage() omits --remote option:\n%s", Usage("huncrow-test"))
	}

	wd := t.TempDir()
	writeCLIFile(t, wd, "local.go")
	args := []string{"-g", "ssh://dev-box/home/alice/remote.go:5", "local.go"}
	req, err := Parse(args, wd)
	if err != nil {
		t.Fatal(err)
	}
	pending := req.ArgumentOpenFiles(args, wd, []string{"go"})
	if pending == nil {
		t.Fatal("ArgumentOpenFiles() = nil, want local.go tracked")
	}
	if !pending.Consume(filepath.Join(wd, "local.go")) {
		t.Error("Consume(local.go) = false, want true")
	}
	if pending.Consume("ssh://dev-box/home/alice/remote.go") {
		t.Error("Consume(remote URI) = true, want false")
	}

	remoteOnly, err := Parse([]string{"-g", "ssh://dev-box/home/alice/remote.go:5"}, wd)
	if err != nil {
		t.Fatal(err)
	}
	if got := remoteOnly.ArgumentOpenFiles([]string{"ssh://dev-box/home/alice/remote.go"}, wd, []string{"go"}); got != nil {
		t.Errorf("ArgumentOpenFiles(remote only) = %#v, want nil", got)
	}
}
