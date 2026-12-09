package agents

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

type testTextTimer struct {
	fire    func()
	stopped atomic.Bool
}

func TestGenerateTextIdleReap(t *testing.T) {
	const timeout = 17 * time.Minute
	f := newTextFixture(t, "", ServiceOptions{TextIdleTimeout: timeout})
	timers := make(chan *testTextTimer, 3)
	f.svc.text.afterFunc = func(delay time.Duration, fire func()) func() bool {
		if delay != timeout {
			t.Errorf("idle duration = %v, want %v", delay, timeout)
		}
		timer := &testTextTimer{fire: fire}
		timers <- timer
		return func() bool { return !timer.stopped.Swap(true) }
	}
	f.generate(f.agent)
	p := f.process()
	first := <-timers
	f.generate(f.agent)
	second := <-timers
	if !first.stopped.Load() || f.process() != p {
		t.Fatal("request did not renew idle timer on the existing process")
	}
	first.fire() // Model a callback already scheduled when Stop was called.
	if p.ctx.Err() != nil {
		t.Fatal("stale idle callback reaped the renewed process")
	}
	second.fire()
	f.assertReaped(p)
	f.generate(f.agent)
	starts := f.events("initialize")
	if len(starts) != 2 || starts[0].PID == starts[1].PID {
		t.Fatalf("idle retry did not start a fresh process: %+v", starts)
	}
}

func TestGenerateTextRebuild(t *testing.T) {
	proxy, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	f := newTextFixture(t, "", ServiceOptions{Proxy: proxy})
	agent := f.agent
	f.generate(agent)
	for _, mutate := range []func(*Agent){
		func(a *Agent) { a.ID = "different-agent" },
		func(a *Agent) {
			sep := string(filepath.Separator)
			// Resolve the same test binary through a different executable path.
			a.Launch.Command = filepath.Dir(a.Launch.Command) + sep + "." + sep + filepath.Base(a.Launch.Command)
		},
		func(a *Agent) { a.Launch.Args = []string{"arg-change"} },
		func(a *Agent) { a.Launch.Env = append(a.Launch.Env, "HUNCROW_TEXT_TEST_EXTRA=changed") },
	} {
		prior := f.process()
		mutate(&agent)
		f.generate(agent)
		f.assertReaped(prior)
		if f.process() == prior {
			t.Fatal("fingerprint change reused the process")
		}
	}
	prior := f.process()
	changeTextProxy(t, f.ctx, proxy, settings.ProxyModeDirect)
	f.assertReaped(prior) // The subscription reaps even without another request.
	f.generate(agent)
	prior = f.process()
	f.svc.ResetAgent(f.agent.ID)
	if f.process() != prior {
		t.Fatal("ResetAgent stopped an unrelated background process")
	}
	for _, reset := range []func(){func() { f.svc.ResetAgent(agent.ID) }, f.svc.ResetTextAgent} {
		reset()
		assertTextReapedSynchronously(t, prior)
		f.assertReaped(prior)
		f.generate(agent)
		prior = f.process()
	}
	f.svc.Shutdown()
	assertTextReapedSynchronously(t, prior)
	f.assertReaped(prior)
	if _, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: agent}); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("generation after shutdown = %v", err)
	}
	starts := f.events("initialize")
	if len(starts) != 8 {
		t.Fatalf("expected eight launches for distinct fingerprints and resets, got %d", len(starts))
	}
	seen := make(map[int]bool)
	for _, ev := range starts {
		if seen[ev.PID] {
			t.Fatalf("process reused across a reset or rebuild: %+v", ev)
		}
		seen[ev.PID] = true
	}
	restarted := NewService(f.svc.opts)
	t.Cleanup(restarted.Shutdown)
	if got, err := restarted.GenerateText(f.ctx, TextRequest{Agent: agent, Prompt: "ok"}); got != "ok" || err != nil {
		t.Fatalf("generation in a new service after shutdown = %q, %v", got, err)
	}
	if launches := f.events("initialize"); len(launches) != len(starts)+1 || seen[launches[len(starts)].PID] {
		t.Fatal("new service did not launch a fresh process after shutdown")
	}
}

func changeTextProxy(t *testing.T, ctx context.Context, proxy *netproxy.Service, mode string) {
	t.Helper()
	prior := proxy.Current()
	config := prior.Config
	config.Mode = mode
	saved, err := proxy.Save(ctx, netproxy.Draft{Config: config, BaseRevision: prior.Revision})
	if err != nil || saved.Revision <= prior.Revision {
		t.Fatalf("proxy revision did not advance: %d to %d, %v", prior.Revision, saved.Revision, err)
	}
}

func assertTextReapedSynchronously(t *testing.T, p *textProcess) {
	t.Helper()
	select {
	case <-p.done:
	default:
		t.Fatal("reset or shutdown returned before the process and directory were reaped")
	}
}

type generatedResult struct {
	text string
	err  error
}

func (f textFixture) start(ctx context.Context, prompt string) <-chan generatedResult {
	done := make(chan generatedResult, 1)
	go func() {
		text, err := f.svc.GenerateText(ctx, TextRequest{Agent: f.agent, Prompt: prompt})
		done <- generatedResult{text, err}
	}()
	return done
}

func (f textFixture) wait(done <-chan generatedResult) generatedResult {
	f.t.Helper()
	select {
	case result := <-done:
		return result
	case <-f.ctx.Done():
		f.t.Fatal("background generation did not finish")
		return generatedResult{}
	}
}

func TestGenerateTextLifecycle(t *testing.T) {
	t.Run("clean cancel and cancelled queue", testTextCleanCancel)
	t.Run("early reply to a partial prompt taints and reaps", testTextEarlyReplyReaps)
	t.Run("timeout", func(t *testing.T) {
		f := newTextFixture(t, "", ServiceOptions{})
		f.generate(f.agent)
		p := f.process()
		// Long enough for a slow Windows runner to send the prompt before the
		// deadline, short of the fixture's own 12s.
		ctx, cancel := context.WithTimeout(f.ctx, 4*time.Second)
		defer cancel()
		done := f.start(ctx, "cancel")
		f.waitEvent("prompt", "cancel")
		if result := f.wait(done); result.text != "" || !errors.Is(result.err, context.DeadlineExceeded) {
			t.Fatalf("timed out generation = %+v", result)
		}
		f.generate(f.agent)
		if f.process() != p || len(f.events("cancel")) != 1 {
			t.Fatal("clean timeout cancellation did not reuse the process")
		}
	})
	t.Run("unresponsive cancellation taints", func(t *testing.T) {
		f := newTextFixture(t, "", ServiceOptions{})
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := f.start(ctx, "block")
		f.waitEvent("prompt", "block")
		p := f.process()
		cancel()
		if result := f.wait(done); result.text != "" || !errors.Is(result.err, context.Canceled) || p.ctx.Err() == nil {
			t.Fatalf("blocked process was not tainted: %+v", result)
		}
		f.generate(f.agent)
		f.assertReaped(p)
		if starts := f.events("initialize"); len(starts) != 2 || starts[0].PID == starts[1].PID {
			t.Fatalf("blocked process was reused: %+v", starts)
		}
	})
	t.Run("agent exit", func(t *testing.T) {
		f := newTextFixture(t, "", ServiceOptions{})
		f.generate(f.agent)
		p := f.process()
		got, err := f.svc.GenerateText(f.ctx, TextRequest{Agent: f.agent, Prompt: "exit"})
		var exit *exec.ExitError
		if got != "" || !errors.As(err, &exit) || exit.ExitCode() != 23 || strings.Contains(err.Error(), textFakeSensitive) {
			t.Fatalf("early exit = %q, %v", got, err)
		}
		f.assertReaped(p)
		f.generate(f.agent)
	})
	t.Run("ordinary chat stays independent", testTextConcurrentChat)
	t.Run("reset during prompt", testTextResetActive)
	t.Run("proxy change during prompt", func(t *testing.T) {
		proxy, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json")})
		if err != nil {
			t.Fatal(err)
		}
		f := newTextFixture(t, "", ServiceOptions{Proxy: proxy})
		gate := filepath.Join(t.TempDir(), "release")
		f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeTurnGate+"="+gate)
		done := f.start(f.ctx, "hold")
		f.waitEvent("prompt", "hold")
		p := f.process()
		changeTextProxy(t, f.ctx, proxy, settings.ProxyModeDirect)
		if p.ctx.Err() != nil {
			t.Fatal("proxy revision interrupted an active generation")
		}
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if result := f.wait(done); result.text != "ok" || result.err != nil {
			t.Fatalf("generation with proxied slot invalidation = %+v", result)
		}
		f.assertReaped(p)
		f.generate(f.agent)
	})
}

func testTextEarlyReplyReaps(t *testing.T) {
	f := newTextFixture(t, textFakeEarlyReply, ServiceOptions{})
	gate := filepath.Join(t.TempDir(), "send-early-reply")
	f.agent.Launch.Env = append(f.agent.Launch.Env, textFakeTurnGate+"="+gate)
	done := f.start(f.ctx, strings.Repeat("x", 2<<20))
	f.waitEvent("prompt-header", "")
	p := f.process()
	releaseTextTestGate(t, gate)
	result := f.wait(done)
	// The fixture has no session/close, so the process cancellation comes from
	// the prompt reporting transport taint.
	if result.text != "" || !errors.Is(result.err, ErrUnexpectedTool) || p.ctx.Err() == nil {
		t.Fatalf("partial prompt = %q, %v, process context = %v", result.text, result.err, p.ctx.Err())
	}
	f.assertReaped(p)
	f.svc.mu.Lock()
	defer f.svc.mu.Unlock()
	if f.svc.text.process != nil {
		t.Fatal("tainted background process still occupies the slot")
	}
}

func testTextResetActive(t *testing.T) {
	f := newTextFixture(t, "", ServiceOptions{})
	done := f.start(f.ctx, "block")
	f.waitEvent("prompt", "block")
	p := f.process()
	f.svc.ResetTextAgent()
	assertTextReapedSynchronously(t, p)
	if result := f.wait(done); result.text != "" || !errors.Is(result.err, acp.ErrClosed) {
		t.Fatalf("generation interrupted by reset = %+v", result)
	}
	f.assertReaped(p)
	f.generate(f.agent)
}

func testTextCleanCancel(t *testing.T) {
	f := newTextFixture(t, "", ServiceOptions{})
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	first := f.start(ctx, "cancel")
	f.waitEvent("prompt", "cancel")
	prior := f.process()
	queued, cancelQueued := context.WithTimeout(f.ctx, 40*time.Millisecond)
	defer cancelQueued()
	if result := f.wait(f.start(queued, "do not send")); result.text != "" || !errors.Is(result.err, context.DeadlineExceeded) {
		t.Fatalf("queued generation = %+v", result)
	}
	cancel()
	if result := f.wait(first); result.text != "" || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("cancelled generation = %+v", result)
	}
	f.generate(f.agent)
	if f.process() != prior || len(f.events("cancel")) != 1 || len(f.events("new")) != 2 {
		t.Fatal("clean cancellation did not reuse the slot or sent the queued request")
	}
}

func testTextConcurrentChat(t *testing.T) {
	f := newTextFixture(t, "", ServiceOptions{})
	gate := filepath.Join(t.TempDir(), "release-chat")
	chatAgent := f.agent
	chatAgent.Launch.Env = append(append([]string{}, f.agent.Launch.Env...), textFakeTurnGate+"="+gate)
	chat := openServiceChat(t, f.ctx, f.svc, chatAgent, Workspace{Root: t.TempDir()})
	completed := make(chan servicePromptResult, 1)
	go func() {
		reason, err := f.svc.Prompt(f.ctx, chat.ID, []acp.ContentBlock{acp.TextBlock("hold")})
		completed <- servicePromptResult{reason, err}
	}()
	ordinary := f.waitEvent("prompt", "hold")
	f.generate(f.agent)
	background := f.events("prompt")[1]
	if ordinary.PID == background.PID || ordinary.Dir == background.Dir {
		t.Fatal("ordinary chat shared process or working directory with background generation")
	}
	select {
	case result := <-completed:
		t.Fatalf("text generation completed ordinary chat unexpectedly: %+v", result)
	default:
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-completed:
		if result.stop != acp.StopEndTurn || result.err != nil {
			t.Fatalf("ordinary Prompt = %+v", result)
		}
	case <-f.ctx.Done():
		t.Fatal("ordinary chat failed to resume")
	}
}
