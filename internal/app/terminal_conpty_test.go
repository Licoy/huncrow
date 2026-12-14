package app

import (
	"bufio"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Use the pinned Ghostty encoder with an in-memory byte stream. No window,
// shell or host clipboard is involved, and no library is fetched by the test.
type controlFixture struct {
	w       *Workbench
	session *termSession
	peer    net.Conn
	updates []func()
	input   *ui.Tester
}

func newControlFixture(t *testing.T, compat bool) *controlFixture {
	t.Helper()
	if strings.TrimSpace(os.Getenv("MYGO_GHOSTTY_VT")) == "" {
		t.Skip("set MYGO_GHOSTTY_VT to a local library for terminal input verification")
	}
	conn, peer := net.Pipe()
	t.Cleanup(func() { peer.Close() })
	w := New(Options{})
	w.goos = "windows"
	w.rebuildKeymap()
	s := &termSession{id: 1, remote: !compat}
	w.term.sessions, w.term.active = []*termSession{s}, s.id
	f := &controlFixture{w: w, session: s, peer: peer}
	w.updateFn = func(fn func()) { f.updates = append(f.updates, fn) }
	opts := terminal.Options{Conn: conn, OnKey: func(m ui.Modifiers, k ui.Key) bool { return w.termKey(s, m, k) }}
	if compat {
		opts = w.withConPTYControls(s, opts)
	}
	term, err := terminal.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	s.term = term
	f.input = ui.NewTester(func(c *ui.Context) {
		el := terminal.View(c, term).Fill().AutoFocus()
		if s.controls != nil {
			el.ObserveInput(s.controls.observe)
		}
	}, 400, 200)
	term.Feed([]byte("\x1b[>5u\x1b[>4;2m"))
	return f
}

func (f *controlFixture) check(t *testing.T, want string) {
	t.Helper()
	for _, update := range f.updates {
		update()
	}
	f.updates = nil
	if err := f.peer.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// A sentinel queued behind all writes lets us also assert no bytes.
	f.session.term.Send([]byte{'|'})
	got, err := bufio.NewReader(f.peer).ReadString('|')
	if err != nil || got != want+"|" {
		t.Fatalf("terminal bytes %q, err=%v, want %q followed by |", got, err, want)
	}
}

func TestConPTYControlInputOrder(t *testing.T) {
	f := newControlFixture(t, true)
	f.input.Key(0, ui.KeyEscape)
	f.input.KeyRepeat(ui.Ctrl, ui.KeyC)
	f.input.KeyRepeat(ui.Ctrl, ui.KeyC)
	f.input.TypeKey(0, ui.KeyX, "x")
	f.input.Key(ui.Ctrl, ui.KeyC)
	f.input.Key(ui.Ctrl, ui.KeyA)
	f.check(t, "\x1b\x03\x03x\x03\x1b[97;5u")
	// Leaving the protocol and resuming legacy input must not double-send.
	f.session.term.Feed([]byte("\x1b[<u\x1b[>4;0m"))
	f.input.Key(ui.Ctrl, ui.KeyC)
	f.input.Key(0, ui.KeyEscape)
	f.check(t, "\x03\x1b")
}

func TestConPTYControlCopyPriority(t *testing.T) {
	f := newControlFixture(t, true)
	f.session.term.Feed([]byte("selected text"))
	f.input.Command("selectAll")
	f.input.Key(ui.Ctrl, ui.KeyC)
	f.check(t, "")
	if strings.TrimSpace(f.input.Clipboard()) != "selected text" {
		t.Fatalf("clipboard=%q", f.input.Clipboard())
	}
	f.input.Key(ui.Ctrl, ui.KeyC)
	f.check(t, "\x03")
	f.input.SetClipboard("")
	f.input.Command("selectAll")
	f.input.Key(ui.Ctrl, ui.KeyC)
	f.check(t, "")
	if strings.TrimSpace(f.input.Clipboard()) != "selected text" {
		t.Fatal("new selection was not copied")
	}
}

func TestConPTYControlSessionOwnership(t *testing.T) {
	local, remote := newControlFixture(t, true), newControlFixture(t, false)
	local.input.KeyRepeat(ui.Ctrl, ui.KeyC)
	local.input.SetFocused(false)
	local.w.term.active = 2
	local.w.term.sessions = append(local.w.term.sessions, &termSession{id: 2, term: remote.session.term, remote: true})
	remote.input.Key(ui.Ctrl, ui.KeyC)
	remote.input.Key(0, ui.KeyEscape)
	local.check(t, "\x03")
	remote.check(t, "\x1b[99;5u\x1b[27u")
	local.input.SetFocused(true)
	local.input.KeyRepeat(ui.Ctrl, ui.KeyC)
	local.session.closed = true
	local.check(t, "")
}
