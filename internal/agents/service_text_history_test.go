package agents

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
)

func TestGenerateTextHistory(t *testing.T) {
	t.Run("concurrent registration and restart", testTextConcurrentHistory)
	t.Run("skip relative cwd on public session", func(t *testing.T) {
		f := newTextFixture(t, "relative-public", ServiceOptions{})
		f.generate(f.agent)
		assertVisibleTextHistory(t, f.ctx, f.svc, f.agent, Workspace{Root: t.TempDir()})
	})
	t.Run("cancelled creation is still registered", func(t *testing.T) {
		f := newTextFixture(t, "", ServiceOptions{})
		gate := filepath.Join(t.TempDir(), "return-new-session")
		f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeNewGate+"="+gate)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := f.start(ctx, "do not send")
		event := f.waitEvent("new", "true")
		cancel()
		releaseTextTestGate(t, gate)
		if result := f.wait(done); result.text != "" || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("cancelled session creation = %+v", result)
		}
		if len(f.events("prompt")) != 0 || len(f.events("close")) != 1 {
			t.Fatal("cancelled creation prompted or skipped session close")
		}
		assertPrivateMarker(t, f.svc, f.agent.ID, event.Session)
		assertVisibleTextHistory(t, f.ctx, f.svc, f.agent, Workspace{Root: t.TempDir()})
	})
	t.Run("marker creation fails before options or prompt", func(t *testing.T) {
		f := newTextFixture(t, "modern", ServiceOptions{})
		gate := filepath.Join(t.TempDir(), "return-new-session")
		f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeNewGate+"="+gate)
		done := make(chan generatedResult, 1)
		go func() {
			got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "do not send", Model: "advanced"})
			done <- generatedResult{got, err}
		}()
		event := f.waitEvent("new", "true")
		p := f.process()
		if err := os.Mkdir(f.svc.privateSessionPath(f.agent.ID, event.Session), 0o700); err != nil {
			t.Fatal(err)
		}
		releaseTextTestGate(t, gate)
		if result := f.wait(done); result.text != "" || result.err == nil {
			t.Fatalf("invalid marker generation = %+v", result)
		}
		if len(f.events("set_config_option")) != 0 || len(f.events("prompt")) != 0 {
			t.Fatal("sent options or prompt before successfully recording ownership")
		}
		f.assertReaped(p)
	})
	t.Run("validation before waiting for the slot", func(t *testing.T) {
		f := newTextFixture(t, "", ServiceOptions{})
		svc := NewService(ServiceOptions{Client: f.svc.opts.Client})
		t.Cleanup(svc.Shutdown)
		ctx, cancel := context.WithCancel(f.ctx)
		cancel()
		for _, check := range []struct {
			service *Service
			agent   Agent
			want    string
		}{
			{f.svc, Agent{}, "background agent is not ready"},
			{svc, f.agent, "private session directory is required"},
		} {
			check.service.text.serial <- struct{}{}
			got, err := check.service.GenerateText(ctx, TextRequest{Agent: check.agent})
			<-check.service.text.serial
			if got != "" || err == nil || !strings.Contains(err.Error(), check.want) {
				t.Fatalf("validation while the slot is busy = %q, %v, want %q", got, err, check.want)
			}
		}
		if len(f.events("initialize")) != 0 {
			t.Fatal("started a background agent without a marker directory")
		}
	})
}

func testTextConcurrentHistory(t *testing.T) {
	f := newTextFixture(t, "", ServiceOptions{})
	gateDir := t.TempDir()
	newGate, turnGate := filepath.Join(gateDir, "new"), filepath.Join(gateDir, "turn")
	f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeNewGate+"="+newGate, textFakeTurnGate+"="+turnGate)
	ws := Workspace{Root: t.TempDir()}
	otherWindow := NewService(f.svc.opts)
	t.Cleanup(otherWindow.Shutdown)
	generation := f.start(f.ctx, "hold")
	private := f.waitEvent("new", "true")
	marker := f.svc.privateSessionPath(f.agent.ID, private.Session)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker should await session/new response: %v", err)
	}
	type listResult struct {
		entries []acp.SessionSummary
		err     error
	}
	blocked, cancel := context.WithCancel(f.ctx)
	defer cancel()
	list := make(chan listResult, 1)
	go func() {
		entries, err := otherWindow.Sessions(blocked, f.agent, ws)
		list <- listResult{entries, err}
	}()
	f.waitEvent("list", "next")
	cancel()
	select {
	case result := <-list:
		if result.entries != nil || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("history escaped private registration: %+v", result)
		}
	case <-f.ctx.Done():
		t.Fatal("history did not cancel while registration was pending")
	}
	go func() {
		entries, err := otherWindow.Sessions(f.ctx, f.agent, ws)
		list <- listResult{entries, err}
	}()
	releaseTextTestGate(t, newGate)
	f.waitEvent("prompt", "hold")
	assertPrivateMarker(t, f.svc, f.agent.ID, private.Session)
	select {
	case result := <-list:
		checkVisibleTextHistory(t, result.entries, result.err)
	case <-f.ctx.Done():
		t.Fatal("history waited for the entire generation")
	}
	releaseTextTestGate(t, turnGate)
	if got := f.wait(generation); got.text != "ok" || got.err != nil {
		t.Fatalf("text result = %+v", got)
	}
	p := f.process()
	f.svc.Shutdown()
	f.assertReaped(p)
	assertPrivateMarker(t, f.svc, f.agent.ID, private.Session)
	restarted := NewService(f.svc.opts)
	t.Cleanup(restarted.Shutdown)
	assertVisibleTextHistory(t, f.ctx, restarted, f.agent, ws)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	if sessions, err := restarted.Sessions(f.ctx, f.agent, ws); sessions != nil || err == nil {
		t.Fatalf("unreadable ownership returned history: %+v, %v", sessions, err)
	}
}

func assertPrivateMarker(t *testing.T, svc *Service, agent, session string) {
	t.Helper()
	path := svc.privateSessionPath(agent, session)
	data, err := os.ReadFile(path)
	if len(filepath.Base(path)) != 64 || err != nil || len(data) != 0 {
		t.Fatalf("expected an empty hashed ownership marker: size %d, %v", len(data), err)
	}
	if err := writePrivateSessionMarker(path); err != nil {
		t.Fatalf("repeated registration: %v", err)
	}
}

func releaseTextTestGate(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertVisibleTextHistory(t *testing.T, ctx context.Context, svc *Service, agent Agent, ws Workspace) {
	t.Helper()
	entries, err := svc.Sessions(ctx, agent, ws)
	checkVisibleTextHistory(t, entries, err)
}

func checkVisibleTextHistory(t *testing.T, entries []acp.SessionSummary, err error) {
	t.Helper()
	if err != nil || len(entries) != 2 || entries[0].SessionID != "public-without-cwd" || entries[1].SessionID != "public-here" {
		t.Fatalf("visible history = %+v, %v", entries, err)
	}
}

func TestNormalizeSessionCWD(t *testing.T) {
	local := fsutil.LocalStyle()
	posix := fsutil.POSIXStyle()
	cases := []struct {
		name  string
		raw   string
		style fsutil.PathStyle
		goos  string
		want  string
		ok    bool
	}{
		// Windows local style
		{name: "windows native backslash", raw: `C:\Users\dev\repo`, style: local, goos: "windows", want: `C:\Users\dev\repo`, ok: true},
		{name: "windows native forward slash", raw: `C:/Users/dev/repo`, style: local, goos: "windows", want: `C:/Users/dev/repo`, ok: true},
		{name: "windows leading forward slash drive", raw: `/C:/Users/dev/repo`, style: local, goos: "windows", want: `C:\Users\dev\repo`, ok: true},
		{name: "windows leading forward slash drive trailing slash", raw: `/c:/Users/dev/repo/`, style: local, goos: "windows", want: `c:\Users\dev\repo`, ok: true},
		{name: "windows leading backslash drive", raw: `\C:\Users\dev\repo`, style: local, goos: "windows", want: `C:\Users\dev\repo`, ok: true},
		{name: "windows leading slash drive root only", raw: `/C:`, style: local, goos: "windows", want: `C:\`, ok: true},
		{name: "windows leading slash drive root with slash", raw: `/C:/`, style: local, goos: "windows", want: `C:\`, ok: true},
		{name: "windows leading slash preserves percent literal", raw: `/C:/Users/100%25/repo`, style: local, goos: "windows", want: `C:\Users\100%25\repo`, ok: true},
		{name: "windows unc path", raw: `\\server\share\repo`, style: local, goos: "windows", want: `\\server\share\repo`, ok: true},
		{name: "windows extended device path", raw: `\\?\C:\Users\dev\repo`, style: local, goos: "windows", want: `\\?\C:\Users\dev\repo`, ok: true},
		{name: "windows file uri", raw: "file:///C:/Users/dev/my%20repo", style: local, goos: "windows", want: `C:\Users\dev\my repo`, ok: true},
		{name: "windows file uri encoded colon root", raw: "file:///c%3A", style: local, goos: "windows", want: `c:\`, ok: true},
		{name: "windows file uri localhost", raw: "file://localhost/C:/Users/dev/repo", style: local, goos: "windows", want: `C:\Users\dev\repo`, ok: true},
		{name: "windows file uri unc", raw: "file://server/share/a%20b", style: local, goos: "windows", want: `\\server\share\a b`, ok: true},
		{name: "windows file uri unc root", raw: "file://server/share", style: local, goos: "windows", want: `\\server\share`, ok: true},
		{name: "windows rejects posix path", raw: "/home/dev/repo", style: local, goos: "windows", ok: false},
		{name: "windows rejects leading slash drive relative", raw: "/C:relative", style: local, goos: "windows", ok: false},
		{name: "windows rejects drive relative", raw: "C:relative", style: local, goos: "windows", ok: false},
		{name: "windows rejects relative path", raw: "relative/repo", style: local, goos: "windows", ok: false},
		{name: "windows rejects incomplete unc", raw: `\\server`, style: local, goos: "windows", ok: false},
		{name: "windows rejects file uri with query", raw: "file:///C:/Users/dev?x=1", style: local, goos: "windows", ok: false},
		{name: "windows rejects file uri with fragment", raw: "file:///C:/Users/dev#frag", style: local, goos: "windows", ok: false},
		{name: "windows rejects file uri without drive", raw: "file:///rooted-without-drive", style: local, goos: "windows", ok: false},
		{name: "windows rejects file uri with port", raw: "file://host:12/share", style: local, goos: "windows", ok: false},
		{name: "windows rejects nul byte", raw: "C:\\Users\\a\x00b", style: local, goos: "windows", ok: false},

		// POSIX local style
		{name: "posix native", raw: "/home/dev/repo", style: local, goos: "linux", want: "/home/dev/repo", ok: true},
		{name: "posix preserves literal /C:/ path", raw: "/C:/Users/dev/repo", style: local, goos: "darwin", want: "/C:/Users/dev/repo", ok: true},
		{name: "posix file uri", raw: "file:///home/dev/my%20repo", style: local, goos: "linux", want: "/home/dev/my repo", ok: true},
		{name: "posix file uri localhost", raw: "file://localhost/home/dev/repo/", style: local, goos: "darwin", want: "/home/dev/repo", ok: true},
		{name: "posix rejects windows path", raw: `C:\Users\dev\repo`, style: local, goos: "linux", ok: false},
		{name: "posix rejects relative path", raw: "relative/repo", style: local, goos: "linux", ok: false},
		{name: "posix rejects remote file uri host", raw: "file://remote/home/dev/repo", style: local, goos: "linux", ok: false},
		{name: "posix rejects file uri with nul", raw: "file:///home/dev/a%00b", style: local, goos: "linux", ok: false},

		// Remote POSIX style on Windows host
		{name: "remote posix on windows host", raw: "/srv/repo", style: posix, goos: "windows", want: "/srv/repo", ok: true},
		{name: "remote posix preserves /C:/ on windows host", raw: "/C:/srv/repo", style: posix, goos: "windows", want: "/C:/srv/repo", ok: true},
		{name: "remote posix file uri on windows host", raw: "file:///srv/my%20repo", style: posix, goos: "windows", want: "/srv/my repo", ok: true},
		{name: "remote posix rejects windows drive on windows host", raw: `C:\Users\dev\repo`, style: posix, goos: "windows", ok: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := normalizeSessionCWD(tc.raw, tc.style, tc.goos)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("normalizeSessionCWD(%q, posix=%v, %q) = (%q, %v), want (%q, %v)",
					tc.raw, tc.style.IsPOSIX(), tc.goos, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestVisibleSessionsNormalizesAndSkipsInvalidCWD(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		svc := NewService(ServiceOptions{})
		t.Cleanup(svc.Shutdown)

		root := filepath.Join(t.TempDir(), "my repo")
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(t.TempDir(), "other")
		foreign := `C:\Users\dev\foreign`
		if runtime.GOOS == "windows" {
			foreign = "/home/dev/foreign"
		}

		input := []acp.SessionSummary{
			{SessionID: "exact", CWD: root},
			{SessionID: "file-uri", CWD: testLocalFileURI(root)},
			{SessionID: "no-cwd"},
			{SessionID: "other", CWD: other},
			{SessionID: "relative", CWD: "relative/dir"},
			{SessionID: "bad-uri", CWD: "file:///bad?query=1"},
			{SessionID: "foreign-os", CWD: foreign},
		}
		wantIDs := []string{"exact", "file-uri", "no-cwd"}
		if runtime.GOOS == "windows" {
			input = append(input, acp.SessionSummary{SessionID: "leading-slash", CWD: "/" + filepath.ToSlash(root)})
			wantIDs = append(wantIDs, "leading-slash")
		}

		got, err := svc.visibleSessions(t.Context(), "antigravity", root, input)
		if err != nil {
			t.Fatalf("visibleSessions returned error: %v", err)
		}
		var ids []string
		for _, s := range got {
			ids = append(ids, s.SessionID)
		}
		if strings.Join(ids, ",") != strings.Join(wantIDs, ",") {
			t.Fatalf("visibleSessions IDs = %v, want %v", ids, wantIDs)
		}
	})

	t.Run("remote posix", func(t *testing.T) {
		svc := NewService(ServiceOptions{RemoteStyle: fsutil.POSIXStyle()})
		t.Cleanup(svc.Shutdown)

		const root = "/remote/my repo"
		input := []acp.SessionSummary{
			{SessionID: "posix", CWD: root},
			{SessionID: "file-uri", CWD: "file:///remote/my%20repo"},
			{SessionID: "file-uri-localhost", CWD: "file://localhost/remote/my%20repo/"},
			{SessionID: "no-cwd"},
			{SessionID: "other", CWD: "/remote/other"},
			{SessionID: "windows-foreign", CWD: `C:\Users\dev\repo`},
			{SessionID: "relative", CWD: "."},
			{SessionID: "bad-host-uri", CWD: "file://otherhost/remote/my%20repo"},
		}
		got, err := svc.visibleSessions(t.Context(), "antigravity", root, input)
		if err != nil {
			t.Fatalf("visibleSessions remote returned error: %v", err)
		}
		var ids []string
		for _, s := range got {
			ids = append(ids, s.SessionID)
		}
		if strings.Join(ids, ",") != "posix,file-uri,file-uri-localhost,no-cwd" {
			t.Fatalf("visibleSessions remote IDs = %v", ids)
		}
		if got[1].CWD != root {
			t.Fatalf("normalized file-uri CWD = %q, want %q", got[1].CWD, root)
		}
	})
}

func testLocalFileURI(localPath string) string {
	slashed := filepath.ToSlash(localPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}
