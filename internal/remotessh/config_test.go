package remotessh

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseSSHConfigInheritanceAndInclude(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	confD := filepath.Join(sshDir, "conf.d")
	if err := os.MkdirAll(confD, 0o700); err != nil {
		t.Fatal(err)
	}

	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(confD, "01-work.conf"), `
# Relative Include inside included file resolves from ~/.ssh/
Include extra.conf

# Work hosts
Host prod-api prod-web !prod-web-ignored
    User deploy
    Port = 2222
    IdentityFile "~/.ssh/work key"
`)
	write(filepath.Join(sshDir, "extra.conf"), `
Host staging
    HostName=10.20.30.40
    ProxyJump bastion.internal
`)
	write(filepath.Join(sshDir, "match_included.conf"), `
Host should-not-appear
    HostName 9.9.9.9
`)
	write(filepath.Join(sshDir, "config"), `
# Top-level default before any Host block
User topuser

Include conf.d/*.conf
Include nonexistent/*.conf

Host prod-api
    HostName 10.0.0.10
    User override-should-lose

Host prod-*
    ProxyJump jump.corp
    Port 2200

Match exec "exit 0"
    User match-ignored
    Include match_included.conf

Host *.wild ?one !negated
    User wilduser

Host dev-box
    HostName %h.lan
    ProxyJump none

Host *
    User fallback
    Port 22
    IdentityFile ~/.ssh/id_default
    ProxyJump default-jump
`)

	hosts, err := ParseSSHConfigWithOptions(ConfigOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ParseSSHConfigWithOptions() error = %v", err)
	}

	byAlias := make(map[string]HostConfig, len(hosts))
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}

	wantOrder := []string{"staging", "prod-api", "prod-web", "dev-box"}
	if len(hosts) != len(wantOrder) {
		t.Fatalf("got %d hosts %+v, want %v", len(hosts), hosts, wantOrder)
	}
	for i, alias := range wantOrder {
		if hosts[i].Alias != alias {
			t.Errorf("hosts[%d].Alias = %q, want %q", i, hosts[i].Alias, alias)
		}
	}

	// prod-api: top-level User=topuser wins first-match-wins over Host prod-api User=deploy!
	// Wait: let's verify OpenSSH semantics: directives before any Host apply first.
	prodAPI := byAlias["prod-api"]
	if prodAPI.HostName != "10.0.0.10" {
		t.Errorf("prod-api HostName = %q, want 10.0.0.10", prodAPI.HostName)
	}
	if prodAPI.User != "topuser" {
		t.Errorf("prod-api User = %q, want topuser (first-match-wins from top-level)", prodAPI.User)
	}
	if prodAPI.Port != 2222 {
		t.Errorf("prod-api Port = %d, want 2222", prodAPI.Port)
	}
	if prodAPI.IdentityFile != "~/.ssh/work key" {
		t.Errorf("prod-api IdentityFile = %q, want ~/.ssh/work key", prodAPI.IdentityFile)
	}
	if prodAPI.ProxyJump != "jump.corp" {
		t.Errorf("prod-api ProxyJump = %q, want jump.corp", prodAPI.ProxyJump)
	}
	if prodAPI.SourceFile != filepath.Join(confD, "01-work.conf") {
		t.Errorf("prod-api SourceFile = %q", prodAPI.SourceFile)
	}

	// staging: came from extra.conf resolved relative to ~/.ssh/ even though included from conf.d/01-work.conf.
	staging := byAlias["staging"]
	if staging.HostName != "10.20.30.40" || staging.Port != 22 || staging.ProxyJump != "bastion.internal" {
		t.Errorf("staging = %+v", staging)
	}
	if staging.IdentityFile != "~/.ssh/id_default" {
		t.Errorf("staging IdentityFile = %q, want ~/.ssh/id_default", staging.IdentityFile)
	}

	// dev-box: %h expanded to alias, ProxyJump none overrides Host * default-jump.
	devBox := byAlias["dev-box"]
	if devBox.HostName != "dev-box.lan" || devBox.Port != 22 || devBox.IdentityFile != "~/.ssh/id_default" || devBox.ProxyJump != "" {
		t.Errorf("dev-box = %+v", devBox)
	}
}

func TestParseSSHConfigNegationAndFirstMatch(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := `
Host bastion
    HostName 1.2.3.4
    User ops

Host app
    HostName 10.0.0.5

Host * !bastion
    User appuser
    ProxyJump bastion
    Port 2222

Host *
    Port 22
`
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	hosts, err := ParseSSHConfigWithOptions(ConfigOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 2 {
		t.Fatalf("len(hosts) = %d, want 2", len(hosts))
	}
	bastion, app := hosts[0], hosts[1]
	if bastion.User != "ops" || bastion.ProxyJump != "" || bastion.Port != 22 {
		t.Errorf("bastion = %+v, want User=ops ProxyJump='' Port=22", bastion)
	}
	if app.User != "appuser" || app.ProxyJump != "bastion" || app.Port != 2222 {
		t.Errorf("app = %+v, want User=appuser ProxyJump=bastion Port=2222", app)
	}
}

func TestParseSSHConfigIncludeCycleAndDepthGuard(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Cycle: config -> a.conf -> b.conf -> a.conf
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte("Include a.conf\nHost root\n    HostName 1.1.1.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "a.conf"), []byte("Include b.conf\nHost from-a\n    HostName 2.2.2.2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "b.conf"), []byte("Include a.conf\nHost from-b\n    HostName 3.3.3.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	hosts, err := ParseSSHConfigWithOptions(ConfigOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("cycle should not error: %v", err)
	}
	if len(hosts) != 3 {
		t.Fatalf("got %d hosts %+v, want 3", len(hosts), hosts)
	}
}

func TestParseSSHConfigMissingDefaultAndCustom(t *testing.T) {
	home := t.TempDir()
	hosts, err := ParseSSHConfigWithOptions(ConfigOptions{HomeDir: home})
	if err != nil || len(hosts) != 0 {
		t.Fatalf("missing default config = (%v, %v), want (nil, nil)", hosts, err)
	}
	_, err = ParseSSHConfigWithOptions(ConfigOptions{
		HomeDir:    home,
		ConfigFile: filepath.Join(home, "nonexistent_config"),
	})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing custom config error = %v, want os.ErrNotExist", err)
	}
}

func TestParseHostInput(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    HostTarget
		wantAut string
		wantErr bool
	}{
		{
			name:    "alias",
			raw:     "dev-box",
			want:    HostTarget{Host: "dev-box"},
			wantAut: "dev-box",
		},
		{
			name:    "user@host",
			raw:     "alice@10.0.0.5",
			want:    HostTarget{User: "alice", Host: "10.0.0.5"},
			wantAut: "alice@10.0.0.5",
		},
		{
			name:    "user@host:port",
			raw:     "alice@10.0.0.5:2222",
			want:    HostTarget{User: "alice", Host: "10.0.0.5", Port: 2222},
			wantAut: "alice@10.0.0.5:2222",
		},
		{
			name:    "host:port",
			raw:     "example.com:2200",
			want:    HostTarget{Host: "example.com", Port: 2200},
			wantAut: "example.com:2200",
		},
		{
			name:    "ipv6 bracketed with port",
			raw:     "[::1]:2222",
			want:    HostTarget{Host: "::1", Port: 2222},
			wantAut: "[::1]:2222",
		},
		{
			name:    "user@ipv6 bracketed with port",
			raw:     "alice@[2001:db8::1]:2222",
			want:    HostTarget{User: "alice", Host: "2001:db8::1", Port: 2222},
			wantAut: "alice@[2001:db8::1]:2222",
		},
		{
			name:    "bare ipv6",
			raw:     "::1",
			want:    HostTarget{Host: "::1"},
			wantAut: "[::1]",
		},
		{
			name:    "ssh command with -p",
			raw:     "ssh user@host -p 2222",
			want:    HostTarget{User: "user", Host: "host", Port: 2222},
			wantAut: "user@host:2222",
		},
		{
			name:    "ssh command with flags before host",
			raw:     `ssh -p2222 -l alice -i "~/.ssh/my key" -J jump -F /tmp/cfg example.com`,
			want:    HostTarget{User: "alice", Host: "example.com", Port: 2222, IdentityFile: "~/.ssh/my key", ProxyJump: "jump", ConfigFile: "/tmp/cfg"},
			wantAut: "alice@example.com:2222",
		},
		{
			name:    "ssh uri",
			raw:     "ssh://alice@10.0.0.5:2222/srv/app",
			want:    HostTarget{User: "alice", Host: "10.0.0.5", Port: 2222},
			wantAut: "alice@10.0.0.5:2222",
		},
		{name: "empty", raw: "   ", wantErr: true},
		{name: "leading dash option injection", raw: "-oProxyCommand=evil", wantErr: true},
		{name: "newline injection", raw: "host\nProxyCommand evil", wantErr: true},
		{name: "invalid port zero", raw: "host:0", wantErr: true},
		{name: "invalid port overflow", raw: "host:70000", wantErr: true},
		{name: "unclosed ipv6", raw: "[::1", wantErr: true},
		{name: "ssh with unsupported flag", raw: "ssh -o StrictHostKeyChecking=no host", wantErr: true},
		{name: "ssh missing host", raw: "ssh -p 2222", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseHostInput(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseHostInput(%q) = %+v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseHostInput(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Errorf("ParseHostInput(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
			if tc.wantAut != "" && got.Authority() != tc.wantAut {
				t.Errorf("Authority() = %q, want %q", got.Authority(), tc.wantAut)
			}
		})
	}
}

func TestAddHostConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".ssh", "config")

	first := HostConfig{
		Alias:        "dev-box",
		HostName:     "10.0.0.5",
		User:         "alice",
		Port:         2222,
		IdentityFile: "~/.ssh/my key",
		ProxyJump:    "bastion",
	}
	if err := AddHostConfig(cfgPath, first); err != nil {
		t.Fatalf("AddHostConfig(first) error = %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("new config perm = %o, want 0600", perm)
		}
	}

	// Duplicate alias must be rejected.
	if err := AddHostConfig(cfgPath, first); !errors.Is(err, ErrHostExists) {
		t.Fatalf("duplicate AddHostConfig error = %v, want ErrHostExists", err)
	}

	// Append a second entry.
	second := HostConfig{
		Alias:    "staging",
		HostName: "10.0.0.6",
		User:     "bob",
	}
	if err := AddHostConfig(cfgPath, second); err != nil {
		t.Fatalf("AddHostConfig(second) error = %v", err)
	}

	hosts, err := ParseSSHConfigWithOptions(ConfigOptions{ConfigFile: cfgPath, HomeDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 2 {
		t.Fatalf("got %d hosts, want 2: %+v", len(hosts), hosts)
	}
	if hosts[0].Alias != "dev-box" || hosts[0].HostName != "10.0.0.5" || hosts[0].User != "alice" ||
		hosts[0].Port != 2222 || hosts[0].IdentityFile != "~/.ssh/my key" || hosts[0].ProxyJump != "bastion" {
		t.Errorf("hosts[0] = %+v", hosts[0])
	}
	if hosts[1].Alias != "staging" || hosts[1].HostName != "10.0.0.6" || hosts[1].User != "bob" || hosts[1].Port != 0 {
		t.Errorf("hosts[1] = %+v", hosts[1])
	}

	// Reject directive injection / wildcards.
	for _, bad := range []HostConfig{
		{Alias: "*"},
		{Alias: "bad\nProxyCommand evil"},
		{Alias: "-evil"},
		{Alias: "ok", HostName: "1.2.3.4\nUser root"},
		{Alias: "ok", Port: 70000},
	} {
		if err := AddHostConfig(cfgPath, bad); !errors.Is(err, ErrInvalidHostInput) {
			t.Errorf("AddHostConfig(%+v) = %v, want ErrInvalidHostInput", bad, err)
		}
	}
}
