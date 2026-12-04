package remoteuri

import (
	"testing"
)

func TestParseValid(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want Target
		uri  string
	}{
		{
			name: "alias workspace",
			raw:  "ssh://dev-box/home/alice/repo",
			want: Target{Authority: "dev-box", Path: "/home/alice/repo"},
			uri:  "ssh://dev-box/home/alice/repo",
		},
		{
			name: "alias underscore and uppercase host normalized",
			raw:  "ssh://Dev_Box.Internal/srv/App/Repo/",
			want: Target{Authority: "dev_box.internal", Path: "/srv/App/Repo"},
			uri:  "ssh://dev_box.internal/srv/App/Repo",
		},
		{
			name: "uppercase scheme accepted and lowercased",
			raw:  "SSH://Dev-Box/home/alice",
			want: Target{Authority: "dev-box", Path: "/home/alice"},
			uri:  "ssh://dev-box/home/alice",
		},
		{
			name: "user host port",
			raw:  "ssh://alice@10.0.0.5:2222/srv/app",
			want: Target{Authority: "alice@10.0.0.5:2222", Path: "/srv/app"},
			uri:  "ssh://alice@10.0.0.5:2222/srv/app",
		},
		{
			name: "user case preserved while host lowercased",
			raw:  "ssh://Alice_01@Example.COM:22/Home/Repo",
			want: Target{Authority: "Alice_01@example.com:22", Path: "/Home/Repo"},
			uri:  "ssh://Alice_01@example.com:22/Home/Repo",
		},
		{
			name: "ipv6 loopback with port",
			raw:  "ssh://[::1]:2222/home/alice",
			want: Target{Authority: "[::1]:2222", Path: "/home/alice"},
			uri:  "ssh://[::1]:2222/home/alice",
		},
		{
			name: "ipv6 user uppercase hex canonicalized",
			raw:  "ssh://alice@[2001:0DB8::1]/srv/data",
			want: Target{Authority: "alice@[2001:db8::1]", Path: "/srv/data"},
			uri:  "ssh://alice@[2001:db8::1]/srv/data",
		},
		{
			name: "root path",
			raw:  "ssh://dev-box/",
			want: Target{Authority: "dev-box", Path: "/"},
			uri:  "ssh://dev-box/",
		},
		{
			name: "cleaned dot and double slash segments",
			raw:  "ssh://dev-box//home/alice/./sub/../repo/",
			want: Target{Authority: "dev-box", Path: "/home/alice/repo"},
			uri:  "ssh://dev-box/home/alice/repo",
		},
		{
			name: "percent encoded spaces and special chars",
			raw:  "ssh://dev-box/home/alice/my%20repo/100%25%20%231%3Fx.go",
			want: Target{Authority: "dev-box", Path: "/home/alice/my repo/100% #1?x.go"},
			uri:  "ssh://dev-box/home/alice/my%20repo/100%25%20%231%3Fx.go",
		},
		{
			name: "raw spaces in path accepted and encoded in canonical URI",
			raw:  "ssh://dev-box/home/alice/my project/file.go",
			want: Target{Authority: "dev-box", Path: "/home/alice/my project/file.go"},
			uri:  "ssh://dev-box/home/alice/my%20project/file.go",
		},
		{
			name: "unicode path percent encoded roundtrip",
			raw:  "ssh://dev-box/home/alice/%E9%A1%B9%E7%9B%AE/a+b.go",
			want: Target{Authority: "dev-box", Path: "/home/alice/项目/a+b.go"},
			uri:  "ssh://dev-box/home/alice/%E9%A1%B9%E7%9B%AE/a+b.go",
		},
		{
			name: "encoded dot-dot cleaned",
			raw:  "ssh://dev-box/home/alice/%2e%2e/bob",
			want: Target{Authority: "dev-box", Path: "/home/bob"},
			uri:  "ssh://dev-box/home/bob",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Parse(tc.raw)
			if !ok {
				t.Fatalf("Parse(%q) = false, want true", tc.raw)
			}
			if got != tc.want {
				t.Fatalf("Parse(%q) = %#v, want %#v", tc.raw, got, tc.want)
			}
			if !IsSSH(tc.raw) {
				t.Errorf("IsSSH(%q) = false, want true", tc.raw)
			}
			if uri := got.URI(); uri != tc.uri {
				t.Errorf("Target.URI() = %q, want %q", uri, tc.uri)
			}
			reparsed, ok := Parse(tc.uri)
			if !ok || reparsed != tc.want {
				t.Errorf("Parse(URI=%q) = %#v, %v, want %#v, true", tc.uri, reparsed, ok, tc.want)
			}
		})
	}
}

func TestParseInvalid(t *testing.T) {
	invalid := []string{
		"",
		"/",
		"/home/alice/repo",
		"file:///home/alice/repo",
		"http://dev-box/home/alice",
		"ssh://",
		"ssh:///",
		"ssh:///home/alice",
		"ssh://dev-box",
		"ssh://dev-box:2222",
		"ssh://[::1]:2222",
		"ssh://@dev-box/home",
		"ssh://alice@/home",
		"ssh://alice:secret@dev-box/home",
		"ssh://a@b@dev-box/home",
		"ssh://-alice@dev-box/home",
		"ssh://-dev-box/home",
		"ssh://.dev-box/home",
		"ssh://dev..box/home",
		"ssh://dev box/home",
		"ssh://dev-box:/home",
		"ssh://dev-box:0/home",
		"ssh://dev-box:022/home",
		"ssh://dev-box:65536/home",
		"ssh://dev-box:abc/home",
		"ssh://::1/home",
		"ssh://[127.0.0.1]/home",
		"ssh://[not-ipv6]/home",
		"ssh://[::1]extra/home",
		"ssh://[::1]:/home",
		"ssh://[fe80::1%eth0]/home",
		"ssh://dev-box/home?foo=bar",
		"ssh://dev-box/home#section",
		"ssh://dev-box/home\n",
		"ssh://dev-box/home\x00file",
		"ssh://dev-box/home\tfile",
		"ssh://dev-box/home/bad%ZZ",
		"ssh://dev-box/home/a%2Fb",
		"ssh://dev-box/home/a%2fb",
		"ssh://dev-box/home/a%00b",
		"ssh://dev-box/home/a%0Ab",
		" ssh://dev-box/home",
		"ssh://dev-box\\home",
	}

	for _, raw := range invalid {
		t.Run(raw, func(t *testing.T) {
			if got, ok := Parse(raw); ok {
				t.Errorf("Parse(%q) = %#v, true; want invalid", raw, got)
			}
			if IsSSH(raw) {
				t.Errorf("IsSSH(%q) = true, want false", raw)
			}
		})
	}
}

func TestFormat(t *testing.T) {
	uri, err := Format("Alice@Dev-Box:2222", "/home/alice/my repo/../final/")
	if err != nil {
		t.Fatalf("Format() unexpected error: %v", err)
	}
	want := "ssh://Alice@dev-box:2222/home/alice/final"
	if uri != want {
		t.Fatalf("Format() = %q, want %q", uri, want)
	}

	uri, err = Format("[2001:DB8::1]:2222", "/srv/my #1?app/100%.txt")
	if err != nil {
		t.Fatalf("Format() IPv6 unexpected error: %v", err)
	}
	want = "ssh://[2001:db8::1]:2222/srv/my%20%231%3Fapp/100%25.txt"
	if uri != want {
		t.Fatalf("Format() IPv6 = %q, want %q", uri, want)
	}
	parsed, ok := Parse(uri)
	if !ok || parsed.Path != "/srv/my #1?app/100%.txt" {
		t.Fatalf("Parse(Format()) = %#v, %v", parsed, ok)
	}

	for _, tc := range []struct {
		auth, p string
	}{
		{"", "/home/alice"},
		{"bad host", "/home/alice"},
		{"dev-box:99999", "/home/alice"},
		{"dev-box", ""},
		{"dev-box", "relative/path"},
		{"dev-box", "/home/bad\x00path"},
		{"dev-box", "/home/bad\npath"},
	} {
		if got, err := Format(tc.auth, tc.p); err == nil {
			t.Errorf("Format(%q, %q) = %q, nil; want error", tc.auth, tc.p, got)
		}
	}
}

func TestTargetHelpers(t *testing.T) {
	root := Target{Authority: "dev-box", Path: "/"}
	if got := root.BaseName(); got != "dev-box" {
		t.Errorf("root.BaseName() = %q, want dev-box", got)
	}
	if got := root.Parent(); got != "/" {
		t.Errorf("root.Parent() = %q, want /", got)
	}

	repo := Target{Authority: "alice@10.0.0.5:2222", Path: "/home/alice/repo"}
	if got := repo.BaseName(); got != "repo" {
		t.Errorf("repo.BaseName() = %q, want repo", got)
	}
	if got := repo.Parent(); got != "/home/alice" {
		t.Errorf("repo.Parent() = %q, want /home/alice", got)
	}

	moved := repo.WithPath("/srv/app/../web/")
	if moved != (Target{Authority: "alice@10.0.0.5:2222", Path: "/srv/web"}) {
		t.Errorf("WithPath = %#v, want /srv/web", moved)
	}
	if got := repo.WithPath("").Path; got != "/" {
		t.Errorf("WithPath(\"\").Path = %q, want /", got)
	}
	if got := (Target{}).URI(); got != "" {
		t.Errorf("empty Target.URI() = %q, want empty", got)
	}
}

func TestEqual(t *testing.T) {
	same := [][2]string{
		{"ssh://dev-box/home/alice/repo", "ssh://dev-box/home/alice/repo"},
		{"ssh://Dev-Box/home/alice/repo/", "ssh://dev-box/home/alice/./repo"},
		{"SSH://Alice@Example.COM:2222/srv/App", "ssh://Alice@example.com:2222/srv/App"},
		{"ssh://[2001:DB8::1]:2222/srv", "ssh://[2001:db8::1]:2222/srv/"},
		{"ssh://dev-box/home/my%20repo", "ssh://dev-box/home/my repo"},
	}
	for _, pair := range same {
		if !Equal(pair[0], pair[1]) {
			t.Errorf("Equal(%q, %q) = false, want true", pair[0], pair[1])
		}
	}

	diff := [][2]string{
		{"ssh://dev-box/home/Alice/repo", "ssh://dev-box/home/alice/repo"},
		{"ssh://Alice@dev-box/home/repo", "ssh://alice@dev-box/home/repo"},
		{"ssh://dev-box:22/home/repo", "ssh://dev-box/home/repo"},
		{"ssh://dev-box:2222/home/repo", "ssh://dev-box:2223/home/repo"},
		{"ssh://dev-box/home", "ssh://other-box/home"},
		{"ssh://dev-box", "ssh://dev-box"},
		{"/home/alice", "/home/alice"},
		{"ssh://dev-box/home", "/home"},
	}
	for _, pair := range diff {
		if Equal(pair[0], pair[1]) {
			t.Errorf("Equal(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
}

func TestParseRemoteAuthority(t *testing.T) {
	valid := []struct {
		flag string
		want string
	}{
		{"ssh-remote+dev-box", "dev-box"},
		{"ssh-remote+Dev-Box", "dev-box"},
		{"ssh-remote+alice@10.0.0.5:2222", "alice@10.0.0.5:2222"},
		{"ssh-remote+Alice@Example.COM:2222", "Alice@example.com:2222"},
		{"ssh-remote+[::1]:2222", "[::1]:2222"},
		{"ssh-remote+alice@[2001:DB8::1]:22", "alice@[2001:db8::1]:22"},
	}
	for _, tc := range valid {
		got, ok := ParseRemoteAuthority(tc.flag)
		if !ok || got != tc.want {
			t.Errorf("ParseRemoteAuthority(%q) = %q, %v; want %q, true", tc.flag, got, ok, tc.want)
		}
	}

	invalid := []string{
		"",
		"dev-box",
		"ssh-remote+",
		"SSH-REMOTE+dev-box",
		"wsl+Ubuntu",
		"ssh-remote+dev-box/path",
		"ssh-remote+dev-box:99999",
		"ssh-remote+alice:pass@dev-box",
		"ssh-remote+-bad",
		"ssh-remote+dev box",
		"ssh-remote+::1",
	}
	for _, flag := range invalid {
		if got, ok := ParseRemoteAuthority(flag); ok {
			t.Errorf("ParseRemoteAuthority(%q) = %q, true; want false", flag, got)
		}
	}
}
