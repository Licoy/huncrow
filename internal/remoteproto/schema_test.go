package remoteproto

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPhase23SchemaRoundTrip(t *testing.T) {
	t.Run("git DTOs", func(t *testing.T) {
		id := GitWorkspaceIdentityDTO{
			Workspace:       GitDirectoryIdentityDTO{Path: "/srv/app", File: [2]uint64{1, 2}},
			Worktree:        GitDirectoryIdentityDTO{Path: "/srv/app", File: [2]uint64{1, 2}},
			GitDir:          GitDirectoryIdentityDTO{Path: "/srv/app/.git", File: [2]uint64{1, 3}},
			CommonDir:       GitDirectoryIdentityDTO{Path: "/srv/app/.git", File: [2]uint64{1, 3}},
			RemoteAuthority: "dev@linux-box",
		}
		req := GitDiscoverRepositoriesParams{
			WorkspaceID: "ws-1",
			Trusted:     id,
			Options:     GitDiscoverOptionsDTO{MaxDepth: 2, Submodules: true, Ignored: []string{"vendor"}, Limit: 16},
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var got GitDiscoverRepositoriesParams
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !reflect.DeepEqual(got, req) {
			t.Fatalf("mismatch:\ngot  %+v\nwant %+v", got, req)
		}

		cmdReq := GitRunCommandParams{
			WorkspaceID: "ws-1",
			Dir:         "/srv/app",
			Args:        []string{"status", "--porcelain=v2"},
			Env:         []string{"LC_ALL=C"},
			Stdin:       []byte("hello\n"),
		}
		raw, err = json.Marshal(cmdReq)
		if err != nil {
			t.Fatalf("marshal cmdReq: %v", err)
		}
		var gotCmd GitRunCommandParams
		if err := json.Unmarshal(raw, &gotCmd); err != nil {
			t.Fatalf("unmarshal cmdReq: %v", err)
		}
		if !reflect.DeepEqual(gotCmd, cmdReq) {
			t.Fatalf("cmdReq mismatch:\ngot  %+v\nwant %+v", gotCmd, cmdReq)
		}
	})

	t.Run("lsp, format, acp, portForward DTOs", func(t *testing.T) {
		lspReq := LSPStartParams{
			WorkspaceID: "ws-1",
			Language:    "go",
			Command:     "gopls",
			Args:        []string{"serve"},
			Dir:         "/srv/app",
			Env:         map[string]string{"GOPROXY": "off"},
			EnvList:     []string{"PATH=/usr/local/go/bin:/usr/bin"},
			StreamID:    3,
		}
		raw, err := json.Marshal(lspReq)
		if err != nil {
			t.Fatal(err)
		}
		var gotLSP LSPStartParams
		if err := json.Unmarshal(raw, &gotLSP); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotLSP, lspReq) {
			t.Fatalf("LSPStartParams mismatch:\ngot  %+v\nwant %+v", gotLSP, lspReq)
		}

		fmtReq := FormatRunParams{
			WorkspaceID: "ws-1",
			Name:        "gofmt",
			Formatter: &FormatterDTO{
				Command: []string{"gofmt", "-s"},
				Input:   "stdin",
				Env:     map[string]string{"FOO": "bar"},
			},
			Path:         "/srv/app/main.go",
			Workspace:    "/srv/app",
			Text:         "package main\n",
			TabSize:      4,
			InsertSpaces: false,
		}
		raw, err = json.Marshal(fmtReq)
		if err != nil {
			t.Fatal(err)
		}
		var gotFmt FormatRunParams
		if err := json.Unmarshal(raw, &gotFmt); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotFmt, fmtReq) {
			t.Fatalf("FormatRunParams mismatch:\ngot  %+v\nwant %+v", gotFmt, fmtReq)
		}

		acpReq := ACPStartParams{
			WorkspaceID: "ws-1",
			Command:     "claude-code-acp",
			Args:        []string{"--stdio"},
			Dir:         "/srv/app",
			Env:         []string{"TERM=dumb"},
			EnvMap:      map[string]string{"A": "1"},
			StreamID:    5,
		}
		raw, err = json.Marshal(acpReq)
		if err != nil {
			t.Fatal(err)
		}
		var gotACP ACPStartParams
		if err := json.Unmarshal(raw, &gotACP); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotACP, acpReq) {
			t.Fatalf("ACPStartParams mismatch:\ngot  %+v\nwant %+v", gotACP, acpReq)
		}

		pfRes := PortForwardListListeningResult{
			Ports: []ListeningPortDTO{
				{Host: "127.0.0.1", Port: 3000, Protocol: "tcp"},
				{Host: "::1", Port: 5173, Protocol: "tcp6"},
			},
		}
		raw, err = json.Marshal(pfRes)
		if err != nil {
			t.Fatal(err)
		}
		var gotPF PortForwardListListeningResult
		if err := json.Unmarshal(raw, &gotPF); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotPF, pfRes) {
			t.Fatalf("PortForwardListListeningResult mismatch:\ngot  %+v\nwant %+v", gotPF, pfRes)
		}
	})
}
