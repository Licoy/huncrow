package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestRemoteSSHDefaultsAndClone(t *testing.T) {
	defaults := Defaults()
	if defaults.RemoteSSHPath != "" || defaults.RemoteSSHConfigFile != "" || defaults.RemoteSSHServerDownloadURL != "" {
		t.Fatalf("unexpected non-empty remote SSH string defaults: %+v", defaults)
	}
	if defaults.RemoteSSHConnectTimeout != 15 ||
		defaults.RemoteSSHKeepAliveInterval != 15 ||
		defaults.RemoteSSHServerInstallMode != RemoteSSHServerInstallLocalUpload ||
		defaults.RemoteSSHDaemonIdleTimeout != 30 {
		t.Fatalf("unexpected remote SSH defaults: timeout=%d keepAlive=%d mode=%q idle=%d",
			defaults.RemoteSSHConnectTimeout,
			defaults.RemoteSSHKeepAliveInterval,
			defaults.RemoteSSHServerInstallMode,
			defaults.RemoteSSHDaemonIdleTimeout)
	}

	cloned := defaults.Clone()
	cloned.RemoteSSHPath = "/opt/bin/ssh"
	cloned.RemoteSSHConfigFile = "/tmp/ssh_config"
	cloned.RemoteSSHConnectTimeout = 60
	cloned.RemoteSSHKeepAliveInterval = 0
	cloned.RemoteSSHServerInstallMode = RemoteSSHServerInstallRemoteDownload
	cloned.RemoteSSHServerDownloadURL = "https://mirror.example.com/huncrow"
	cloned.RemoteSSHDaemonIdleTimeout = 0

	if defaults.RemoteSSHPath != "" || defaults.RemoteSSHConnectTimeout != 15 || defaults.RemoteSSHServerInstallMode != RemoteSSHServerInstallLocalUpload {
		t.Fatalf("Clone mutated original snapshot: %+v", defaults)
	}
}

func TestLoadRemoteSSHValidBounds(t *testing.T) {
	for _, seconds := range []int{MinRemoteSSHConnectTimeout, DefaultRemoteSSHConnectTimeout, MaxRemoteSSHConnectTimeout} {
		t.Run("connectTimeout/"+strconv.Itoa(seconds), func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"remote.ssh.connectTimeout": %d}`, seconds))
			want := Defaults()
			want.RemoteSSHConnectTimeout = seconds
			assertLoadedSettings(t, path, want, nil)
		})
	}
	for _, seconds := range []int{MinRemoteSSHKeepAliveInterval, DefaultRemoteSSHKeepAliveInterval, MaxRemoteSSHKeepAliveInterval} {
		t.Run("keepAliveInterval/"+strconv.Itoa(seconds), func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"remote.ssh.keepAliveInterval": %d}`, seconds))
			want := Defaults()
			want.RemoteSSHKeepAliveInterval = seconds
			assertLoadedSettings(t, path, want, nil)
		})
	}
	for _, minutes := range []int{MinRemoteSSHDaemonIdleTimeout, DefaultRemoteSSHDaemonIdleTimeout, MaxRemoteSSHDaemonIdleTimeout} {
		t.Run("daemonIdleTimeout/"+strconv.Itoa(minutes), func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"remote.ssh.daemonIdleTimeout": %d}`, minutes))
			want := Defaults()
			want.RemoteSSHDaemonIdleTimeout = minutes
			assertLoadedSettings(t, path, want, nil)
		})
	}
	for _, mode := range []string{RemoteSSHServerInstallLocalUpload, RemoteSSHServerInstallRemoteDownload} {
		t.Run("serverInstallMode/"+mode, func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"remote.ssh.serverInstallMode": %q}`, mode))
			want := Defaults()
			want.RemoteSSHServerInstallMode = mode
			assertLoadedSettings(t, path, want, nil)
		})
	}
	for _, rawURL := range []string{
		"",
		"https://releases.example.com/huncrow",
		"http://127.0.0.1:8080/mirror/huncrow/",
		"https://[::1]:8443/downloads",
	} {
		t.Run("serverDownloadURL/"+rawURL, func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"remote.ssh.serverDownloadURL": %q}`, rawURL))
			want := Defaults()
			want.RemoteSSHServerDownloadURL = rawURL
			assertLoadedSettings(t, path, want, nil)
		})
	}
}

func TestLoadInvalidRemoteSSHSettings(t *testing.T) {
	cases := []struct {
		key, valid string
		invalid    []string
	}{
		{
			key:     "remote.ssh.path",
			valid:   `"/usr/bin/ssh"`,
			invalid: []string{`123`, `null`, `"/usr/bin/ssh\u0000"`, `"/usr/bin/ssh\n"`},
		},
		{
			key:     "remote.ssh.configFile",
			valid:   `"~/.ssh/custom_config"`,
			invalid: []string{`false`, `null`, `"bad\u0000cfg"`, `"bad\rcfg"`},
		},
		{
			key:     "remote.ssh.connectTimeout",
			valid:   `30`,
			invalid: []string{`0`, `2`, `-5`, `301`, `15.5`, `"15"`, `null`},
		},
		{
			key:     "remote.ssh.keepAliveInterval",
			valid:   `30`,
			invalid: []string{`-1`, `301`, `10.5`, `"15"`, `null`},
		},
		{
			key:     "remote.ssh.serverInstallMode",
			valid:   `"remoteDownload"`,
			invalid: []string{`""`, `"upload"`, `"auto"`, `true`, `null`},
		},
		{
			key:   "remote.ssh.serverDownloadURL",
			valid: `"https://mirror.example.com/bin"`,
			invalid: []string{
				`"ftp://mirror.example.com/bin"`,
				`"file:///tmp/huncrow"`,
				`"ssh://dev-box/bin"`,
				`"mirror.example.com/bin"`,
				`"https://"`,
				`"https://user:pass@mirror.example.com/bin"`,
				`"https://mirror.example.com:/bin"`,
				`"https://mirror.example.com:65536/bin"`,
				`"https://mirror.example.com:0/bin"`,
				`" https://mirror.example.com/bin"`,
				`"https://mirror.example.com/my bin"`,
				`"https://mirror.example.com/bin#frag"`,
				`"https://mirror.example.com/bin\n"`,
				`123`,
				`null`,
			},
		},
		{
			key:     "remote.ssh.daemonIdleTimeout",
			valid:   `60`,
			invalid: []string{`-1`, `1441`, `30.5`, `"30"`, `null`},
		},
	}

	for _, tc := range cases {
		for _, invalid := range tc.invalid {
			t.Run(tc.key+"/"+invalid, func(t *testing.T) {
				source := fmt.Sprintf("{\n  %q: %s,\n  %q: %s\n}\n", tc.key, tc.valid, tc.key, invalid)
				got, warnings, err := Load(writeSettings(t, source))
				if err != nil || !reflect.DeepEqual(got, Defaults()) {
					t.Fatalf("Load = %+v, err = %v; want Defaults()", got, err)
				}
				if len(warnings) != 1 || warnings[0].Key != tc.key || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("warnings = %+v, want 1 warning for %s on line 3", warnings, tc.key)
				}
			})
		}
	}
}

func TestSaveValidatesRemoteSSHSettings(t *testing.T) {
	const source = "{\n  // keep\n  \"remote.ssh.connectTimeout\": 20\n}\n"
	path := writeSettings(t, source)
	tests := map[string]func(*Settings){
		"remote.ssh.path":              func(s *Settings) { s.RemoteSSHPath = "/usr/bin/ssh\x00" },
		"remote.ssh.configFile":        func(s *Settings) { s.RemoteSSHConfigFile = "bad\nconfig" },
		"remote.ssh.connectTimeout":    func(s *Settings) { s.RemoteSSHConnectTimeout = 2 },
		"remote.ssh.keepAliveInterval": func(s *Settings) { s.RemoteSSHKeepAliveInterval = 301 },
		"remote.ssh.serverInstallMode": func(s *Settings) { s.RemoteSSHServerInstallMode = "invalid" },
		"remote.ssh.serverDownloadURL": func(s *Settings) { s.RemoteSSHServerDownloadURL = "ftp://example.com/bin" },
		"remote.ssh.daemonIdleTimeout": func(s *Settings) { s.RemoteSSHDaemonIdleTimeout = 1441 },
	}
	for key, mutate := range tests {
		t.Run(key, func(t *testing.T) {
			s := Defaults()
			mutate(&s)
			if err := Save(path, s); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("Save error = %v, want error mentioning %s", err, key)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != source {
				t.Fatalf("file changed after failed Save: %q, err=%v", data, err)
			}
		})
	}
}

func TestSaveRemoteSSHRoundTripAndCommentPreservation(t *testing.T) {
	t.Run("fresh file omits defaults and writes non-defaults", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.jsonc")
		s := Defaults()
		saveAndCheck(t, path, s, "{}\n")

		s.RemoteSSHPath = "/opt/ssh/bin/ssh"
		s.RemoteSSHConfigFile = "/home/alice/.ssh/work_config"
		s.RemoteSSHConnectTimeout = 45
		s.RemoteSSHKeepAliveInterval = 0
		s.RemoteSSHServerInstallMode = RemoteSSHServerInstallRemoteDownload
		s.RemoteSSHServerDownloadURL = "https://mirror.example.com/huncrow"
		s.RemoteSSHDaemonIdleTimeout = 0
		saveAndCheck(t, path, s, `{
  "remote.ssh.path": "/opt/ssh/bin/ssh",
  "remote.ssh.configFile": "/home/alice/.ssh/work_config",
  "remote.ssh.connectTimeout": 45,
  "remote.ssh.keepAliveInterval": 0,
  "remote.ssh.serverInstallMode": "remoteDownload",
  "remote.ssh.serverDownloadURL": "https://mirror.example.com/huncrow",
  "remote.ssh.daemonIdleTimeout": 0
}
`)
		assertLoadedSettings(t, path, s, nil)

		// Resetting back to defaults removes all remote.ssh.* keys cleanly.
		s = Defaults()
		saveAndCheck(t, path, s, "{\n}\n")
		assertLoadedSettings(t, path, s, nil)
	})

	t.Run("preserves JSONC comments when updating and resetting to defaults", func(t *testing.T) {
		const initial = `// SSH Remote configuration
{
  /* custom ssh */ "remote.ssh.path": "/usr/local/bin/ssh", // binary note
  "remote.ssh.connectTimeout": 45, // timeout note
  "remote.ssh.daemonIdleTimeout": 60, // idle note
  "future.option": true // keep unknown
}
`
		path := writeSettings(t, initial)
		s := Defaults()
		s.RemoteSSHPath = "/opt/bin/ssh"
		s.RemoteSSHConnectTimeout = 15 // reset to default: omit key, preserve comment!
		s.RemoteSSHDaemonIdleTimeout = 120
		s.RemoteSSHServerInstallMode = RemoteSSHServerInstallRemoteDownload
		s.RemoteSSHServerDownloadURL = "http://127.0.0.1:8080/releases"

		if err := Save(path, s); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, wantFragment := range []string{
			"// SSH Remote configuration",
			"/* custom ssh */",
			"// binary note",
			"// timeout note",
			"// idle note",
			"// keep unknown",
			`"remote.ssh.path": "/opt/bin/ssh"`,
			`"remote.ssh.daemonIdleTimeout": 120`,
			`"remote.ssh.serverInstallMode": "remoteDownload"`,
			`"remote.ssh.serverDownloadURL": "http://127.0.0.1:8080/releases"`,
		} {
			if !strings.Contains(text, wantFragment) {
				t.Errorf("saved JSONC missing %q:\n%s", wantFragment, text)
			}
		}
		if strings.Contains(text, `"remote.ssh.connectTimeout"`) {
			t.Errorf("saved JSONC kept default remote.ssh.connectTimeout:\n%s", text)
		}
		assertLoadedSettings(t, path, s, []string{"future.option"})
	})

	t.Run("removes uncommented default cleanly without blank lines or dangling comma", func(t *testing.T) {
		const initial = `// Workbench settings
{
  "workbench.theme": "dark", // keep theme
  "remote.ssh.connectTimeout": 45
}
`
		path := writeSettings(t, initial)
		s := Defaults()
		s.Theme = ThemeDark
		saveAndCheck(t, path, s, `// Workbench settings
{
  "workbench.theme": "dark" // keep theme
}
`)
		assertLoadedSettings(t, path, s, nil)
	})
}

func TestRemoteSSHHostAuthLoadSaveAndValidation(t *testing.T) {
	t.Run("defaults and clone", func(t *testing.T) {
		d := Defaults()
		if d.RemoteSSHHostAuth == nil || len(d.RemoteSSHHostAuth) != 0 {
			t.Fatalf("RemoteSSHHostAuth default = %#v, want empty non-nil map", d.RemoteSSHHostAuth)
		}
		d.RemoteSSHHostAuth["prod"] = RemoteSSHHostAuth{AuthType: RemoteSSHAuthPassword, CredentialRef: "deadbeef"}
		cloned := d.Clone()
		cloned.RemoteSSHHostAuth["prod"] = RemoteSSHHostAuth{AuthType: RemoteSSHAuthKey}
		if d.RemoteSSHHostAuth["prod"].AuthType != RemoteSSHAuthPassword {
			t.Fatalf("Clone mutated original RemoteSSHHostAuth: %+v", d.RemoteSSHHostAuth)
		}
	})

	t.Run("rejects plaintext password and invalid entries", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			raw  string
		}{
			{"plaintext password", `{"remote.ssh.hostAuth": {"prod": {"authType": "password", "password": "secret"}}}`},
			{"invalid authType", `{"remote.ssh.hostAuth": {"prod": {"authType": "token"}}}`},
			{"invalid credentialRef", `{"remote.ssh.hostAuth": {"prod": {"authType": "password", "credentialRef": "not-hex!"}}}`},
			{"null entry", `{"remote.ssh.hostAuth": {"prod": {"authType": null}}}`},
			{"invalid host key", `{"remote.ssh.hostAuth": {"bad host": {"authType": "key"}}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, warnings, err := Load(writeSettings(t, tc.raw))
				if err != nil {
					t.Fatalf("Load err = %v", err)
				}
				if len(warnings) != 1 || warnings[0].Key != "remote.ssh.hostAuth" {
					t.Fatalf("warnings = %+v, want 1 warning for remote.ssh.hostAuth", warnings)
				}
				if len(got.RemoteSSHHostAuth) != 0 {
					t.Fatalf("RemoteSSHHostAuth = %+v, want reset to empty", got.RemoteSSHHostAuth)
				}
			})
		}
	})

	t.Run("save remove preserves comments and ordinary Save keeps hostAuth", func(t *testing.T) {
		const initial = `// Keep top comment
{
  "workbench.theme": "dark" // theme comment
}
`
		path := writeSettings(t, initial)
		if err := SaveRemoteSSHHostAuth(path, "Alice@Prod-Box:2222", RemoteSSHHostAuth{
			AuthType:      RemoteSSHAuthPassword,
			CredentialRef: "0123456789abcdef",
		}); err != nil {
			t.Fatalf("SaveRemoteSSHHostAuth err = %v", err)
		}

		// Ordinary Save must not clobber locally saved remote.ssh.hostAuth.
		s := Defaults()
		s.Theme = ThemeLight
		if err := Save(path, s); err != nil {
			t.Fatalf("Save err = %v", err)
		}

		loaded, warnings, err := Load(path)
		if err != nil || len(warnings) != 0 {
			t.Fatalf("Load err=%v warnings=%+v", err, warnings)
		}
		got, ok := loaded.RemoteSSHHostAuth["Alice@prod-box:2222"]
		if !ok || got.AuthType != RemoteSSHAuthPassword || got.CredentialRef != "0123456789abcdef" {
			t.Fatalf("loaded hostAuth = %+v, want Alice@prod-box:2222 password ref", loaded.RemoteSSHHostAuth)
		}

		// Key mode normalizes credentialRef to empty.
		if err := SaveRemoteSSHHostAuth(path, "Alice@Prod-Box:2222", RemoteSSHHostAuth{
			AuthType:      RemoteSSHAuthKey,
			CredentialRef: "0123456789abcdef",
		}); err != nil {
			t.Fatalf("SaveRemoteSSHHostAuth(key) err = %v", err)
		}
		loaded, warnings, err = Load(path)
		if err != nil || len(warnings) != 0 {
			t.Fatalf("Load after key update err=%v warnings=%+v", err, warnings)
		}
		if got := loaded.RemoteSSHHostAuth["Alice@prod-box:2222"]; got.AuthType != RemoteSSHAuthKey || got.CredentialRef != "" {
			t.Fatalf("key auth = %+v, want key with empty ref", got)
		}

		if err := RemoveRemoteSSHHostAuth(path, "Alice@Prod-Box:2222"); err != nil {
			t.Fatalf("RemoveRemoteSSHHostAuth err = %v", err)
		}
		loaded, warnings, err = Load(path)
		if err != nil || len(warnings) != 0 {
			t.Fatalf("Load after remove err=%v warnings=%+v", err, warnings)
		}
		if len(loaded.RemoteSSHHostAuth) != 0 {
			t.Fatalf("RemoteSSHHostAuth after remove = %+v, want empty", loaded.RemoteSSHHostAuth)
		}
		raw, _ := os.ReadFile(path)
		if !strings.Contains(string(raw), "// Keep top comment") || !strings.Contains(string(raw), "// theme comment") {
			t.Fatalf("comments were lost:\n%s", raw)
		}
	})
}
