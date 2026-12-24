package lsp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/workspace"
)

// WorkspaceFolder describes one root folder in a multi-root LSP workspace.
type WorkspaceFolder struct {
	Path string
	Name string
}

// Manager owns language servers and their open documents. Its methods are safe
// for concurrent use. Call Shutdown to release its resources.
type Manager struct {
	rawRoot string
	root    string
	rootErr error
	runtime Runtime
	specs   []ServerSpec
	servers []*server
	proxy   atomic.Pointer[netproxy.Service]

	mu               sync.Mutex
	docs             map[string]*document
	closing          bool
	stopped          chan struct{}
	force            context.Context
	forceStop        context.CancelFunc
	workers          sync.WaitGroup
	shutdownErr      error
	startGuard       func() error
	workspaceFiles   *workspace.Workspace
	workspaceFolders []WorkspaceFolder
	configuration    map[string]any

	diagFn      func(string, int, []Diagnostic)
	statusFn    func([]ServerStatus)
	messageFn   func(ServerMessage)
	applyEditFn func(string, WorkspaceEdit) (bool, string)
	semanticFn  func([]string)
	events      []func()
	event       *sync.Cond

	logMu sync.Mutex
	log   io.Writer
}

type server struct {
	spec           ServerSpec
	env            []string
	settings       map[string]any
	settingsErr    error
	status         ServerStatus
	path           string
	run            *serverRun
	session        *serverSession // Ready to receive editor requests.
	activeSession  *serverSession // Accepts server events during initialization too.
	recentMessages map[string]time.Time
	pending        []documentEvent
	changed        chan struct{}
}

// NewManager takes an independent copy of env and specs. Nil env uses the
// process environment, and nil specs uses Builtin.
func NewManager(root string, env []string, specs []ServerSpec) *Manager {
	return NewManagerWithRuntime(root, env, specs, nil)
}

// NewManagerWithRuntime creates a Manager backed by rt. A nil rt selects the
// default local/WSL runtime.
func NewManagerWithRuntime(root string, env []string, specs []ServerSpec, rt Runtime) *Manager {
	if env == nil {
		env = os.Environ()
	}
	if specs == nil {
		specs = builtinSpecs[:]
	}
	env = slices.Clone(env)
	rawRoot := root
	resolvedRoot, rootErr := resolveManagerRoot(rawRoot, rt)
	if rt == nil {
		rt = serverRuntimeFor(runtime.GOOS, resolvedRoot, env)
	}
	force, forceStop := context.WithCancel(context.Background())
	m := &Manager{
		rawRoot: rawRoot, root: resolvedRoot, rootErr: rootErr, specs: make([]ServerSpec, len(specs)),
		runtime: rt,
		docs:    make(map[string]*document), stopped: make(chan struct{}),
		force: force, forceStop: forceStop,
	}
	for i, spec := range specs {
		spec = spec.clone()
		m.specs[i] = spec
		if spec.Disabled || len(spec.Command) == 0 {
			continue
		}
		s := &server{
			spec: spec, env: serverEnv(env, spec.Env), changed: make(chan struct{}),
			status: ServerStatus{Name: spec.Name, Languages: spec.Languages, InstallHint: spec.InstallHint, State: Stopped},
		}
		if len(spec.Settings) != 0 {
			s.settings, s.settingsErr = decodeConfiguration(spec.Settings)
		}
		m.servers = append(m.servers, s)
	}
	m.event = sync.NewCond(&m.mu)
	go m.dispatch()
	return m
}

// SetRuntime replaces the manager's runtime for future server launches.
// Callers should configure it before opening documents.
func (m *Manager) SetRuntime(rt Runtime) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt == nil {
		resolved, err := resolveManagerRoot(m.rawRoot, nil)
		m.root, m.rootErr = resolved, err
		m.runtime = serverRuntimeFor(runtime.GOOS, resolved, nil)
		return
	}
	m.runtime = rt
	m.root, m.rootErr = resolveManagerRoot(m.rawRoot, rt)
}

func (m *Manager) currentRuntime() Runtime {
	m.mu.Lock()
	rt := m.runtime
	m.mu.Unlock()
	return rt
}

func (m *Manager) pathStyle() fsutil.PathStyle {
	return m.currentRuntime().PathStyle()
}

// SetProxy sets the proxy source for future server launches.
func (m *Manager) SetProxy(service *netproxy.Service) { m.proxy.Store(service) }

// SetStartGuard supplies a check before starting or restarting any server.
func (m *Manager) SetStartGuard(check func() error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.startGuard = check
}

func (m *Manager) uriPath(raw string) (string, error) {
	return runtimeURIPath(m.currentRuntime(), raw)
}

// SetWorkspaceFiles confines filesystem reads of navigation targets.
func (m *Manager) SetWorkspaceFiles(ws *workspace.Workspace) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.workspaceFiles = ws
}

// SetWorkspaceFolders configures the workspace folders advertised to language
// servers during initialize and used to select each server's root directory.
func (m *Manager) SetWorkspaceFolders(folders []WorkspaceFolder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(folders) == 0 {
		m.workspaceFolders = nil
		return
	}
	rt := m.runtime
	style := rt.PathStyle()
	cleaned := make([]WorkspaceFolder, 0, len(folders))
	for _, f := range folders {
		if f.Path == "" {
			continue
		}
		resolved, err := resolveManagerRoot(f.Path, rt)
		if err != nil {
			resolved = style.Clean(f.Path)
		}
		if slices.ContainsFunc(cleaned, func(existing WorkspaceFolder) bool {
			return style.Equal(existing.Path, resolved)
		}) {
			continue
		}
		name := f.Name
		if name == "" {
			name = style.Base(resolved)
		}
		cleaned = append(cleaned, WorkspaceFolder{Path: resolved, Name: name})
	}
	m.workspaceFolders = cleaned
}

func (m *Manager) folderRootFor(path string) string {
	m.mu.Lock()
	folders := slices.Clone(m.workspaceFolders)
	fallback := m.root
	style := m.runtime.PathStyle()
	m.mu.Unlock()
	if len(folders) == 0 || path == "" {
		return fallback
	}
	best := ""
	for _, f := range folders {
		if style.Within(f.Path, path) && len(f.Path) > len(best) {
			best = f.Path
		}
	}
	if best != "" {
		return best
	}
	return fallback
}

func (m *Manager) workspaceFoldersSnapshot() []WorkspaceFolder {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.workspaceFolders)
}

// OnStatus replaces the callback for future status changes. Callbacks execute
// serially on the manager's dispatcher and may call back into the manager.
// Work-done progress reports are coalesced per server over 200 ms. Progress
// begin and end notifications publish a status change immediately.
func (m *Manager) OnStatus(fn func([]ServerStatus)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statusFn = fn
}

// Status returns an independent snapshot in specification order, including
// the latest work-done progress even before the next status callback.
func (m *Manager) Status() []ServerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked(true)
}

func (m *Manager) statusLocked(latest bool) []ServerStatus {
	result := make([]ServerStatus, 0, len(m.servers))
	for _, s := range m.servers {
		status := s.status
		status.Languages = slices.Clone(status.Languages)
		if latest {
			status.Progress = s.progressSnapshot()
		} else {
			status.Progress = slices.Clone(status.Progress)
		}
		result = append(result, status)
	}
	return result
}

func (m *Manager) setStatus(s *server, state State, version string, err error) {
	message, stderr := "", ""
	if err != nil {
		message = err.Error()
	}
	if crash, ok := err.(*serverCrash); ok && state == Crashed {
		stderr = crash.stderr
	}
	if s.status.State == state && s.status.Version == version && s.status.Err == message && s.status.Stderr == stderr {
		return
	}
	if s.status.State != state {
		s.signalChanged()
	}
	s.status.State, s.status.Version, s.status.Err = state, version, message
	s.status.Stderr = stderr
	m.publishStatus()
}

// signalChanged wakes waiters while Manager.mu is held.
func (s *server) signalChanged() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (m *Manager) publishStatus() {
	if fn := m.statusFn; fn != nil {
		status := m.statusLocked(false)
		m.enqueueEvent(func() { fn(status) })
	}
}

func (m *Manager) enqueueEvent(fn func()) {
	m.events = append(m.events, fn)
	m.event.Signal()
}

func (m *Manager) dispatch() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for {
		for len(m.events) == 0 && !m.closing {
			m.event.Wait()
		}
		if len(m.events) == 0 {
			return
		}
		fn := m.events[0]
		m.events[0] = nil
		m.events = m.events[1:]
		m.mu.Unlock()
		fn()
		m.mu.Lock()
	}
}

// SetLog sets the destination for server stderr, server messages, and
// notification errors.
// A nil writer discards logs.
func (m *Manager) SetLog(w io.Writer) {
	m.logMu.Lock()
	defer m.logMu.Unlock()
	m.log = w
}

func (m *Manager) writeLog(data []byte) (int, error) {
	m.logMu.Lock()
	defer m.logMu.Unlock()
	if m.log == nil {
		return len(data), nil
	}
	return m.log.Write(data)
}

func (m *Manager) report(err error) {
	if err != nil {
		_, _ = m.writeLog([]byte(err.Error() + "\n"))
	}
}

// Restart stops the named server if necessary and starts a fresh process even
// after the automatic restart allowance has been exhausted.
func (m *Manager) Restart(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return errors.New("lsp: manager is shut down")
	}
	for _, s := range m.servers {
		if s.spec.Name != name {
			continue
		}
		if s.run == nil {
			m.startLocked(s)
		} else {
			s.run.replaced = true
			s.session, s.pending = nil, nil
			m.detachSession(s)
			m.resetServerDiagnosticsLocked(s)
			m.updateStarting(s, 0, nil)
			s.run.force()
			s.run.stop()
		}
		return nil
	}
	return fmt.Errorf("lsp: unknown server %q", name)
}

// Shutdown shuts down running servers and waits for them to be reaped. A
// deadline forces their termination. Shutdown may be called concurrently.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if !m.closing {
		m.closing = true
		for _, doc := range m.docs {
			doc.resetDiagnosticsLocked()
		}
		clear(m.docs)
		for _, s := range m.servers {
			if s.run != nil {
				s.run.stop()
			}
			s.session, s.pending = nil, nil
			m.detachSession(s)
			m.setStatus(s, Stopped, "", nil)
		}
		m.event.Broadcast()
		go func() {
			m.workers.Wait()
			m.forceStop()
			close(m.stopped)
		}()
	}
	m.mu.Unlock()

	select {
	case <-m.stopped:
		return m.shutdownErr
	case <-ctx.Done():
		m.forceStop()
		<-m.stopped
		return ctx.Err()
	}
}
