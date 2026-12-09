package appupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
)

const (
	defaultCheckInterval = 24 * time.Hour
	maxRetryDelay        = time.Hour
)

// ServiceOptions configures the background update check service.
type ServiceOptions struct {
	// Enabled reports whether this build supports self-updates.
	Enabled bool
	// AutomaticChecks controls whether startup and periodic silent checks run.
	AutomaticChecks bool
	// Interval is the delay between periodic background checks after the
	// startup check runs. Non-positive values default to 24 hours.
	Interval time.Duration
	// StartupDelay optionally defers the initial silent startup check after
	// Start so launch work finishes before checking for updates. Non-positive
	// values run the startup check immediately.
	StartupDelay time.Duration
	// StatePath optionally persists the last successful background check time
	// separately from the native updater plugin's state file.
	StatePath string
	// InitialLastCheck seeds LastCheck with the timestamp already recorded by
	// the native updater plugin.
	InitialLastCheck time.Time
	// Check performs one silent background check and returns the newer version
	// string, or "" when the app is already up to date.
	Check func(ctx context.Context) (version string, err error)
	// ManualCheck starts the interactive user-triggered update flow.
	ManualCheck func()
	// Prompt optionally tells the user about a newer version a silent
	// background check found, such as by opening the update window. It runs
	// once per version per Service, not for the skipped version, and must
	// return promptly.
	Prompt func(version string)
	// SkippedVersion optionally returns the version the user chose to skip so
	// background checks do not advertise it again.
	SkippedVersion func() string
	// Dispatch runs OnChange callbacks on the UI thread. It must be
	// asynchronous with respect to Close so shutting down on the main thread
	// cannot deadlock. When nil, callbacks run directly.
	Dispatch func(func())
	// Logf logs non-canceled background check and state persistence errors.
	// Defaults to log.Printf when nil.
	Logf func(format string, args ...any)
	// Now returns the current time. Defaults to time.Now when nil.
	Now func() time.Time
}

type persistedState struct {
	LastCheck time.Time `json:"lastCheck,omitzero"`
}

type changeListener struct {
	fn     func()
	active atomic.Bool
}

// Service coordinates silent startup and periodic background update checks,
// exposes availability and check timestamps to the UI, and stays synchronized
// with interactive checks run by the native update window.
//
// Service is safe for concurrent use.
type Service struct {
	opts     ServiceOptions
	interval time.Duration

	saveMu sync.Mutex

	mu                sync.Mutex
	started           bool
	closed            bool
	autoCheck         bool
	installed         bool
	launchChecked     bool
	startupDue        time.Time
	available         string
	lastCheck         time.Time
	failed            time.Time
	manualAt          time.Time
	skippedVersion    string
	prompted          string
	externalAvailable string
	externalLastCheck time.Time

	checkGen    uint64
	checkCancel context.CancelFunc
	timerGen    uint64
	timer       *time.Timer
	listeners   []*changeListener

	wg sync.WaitGroup
}

// NewService creates a background update service with the given options.
// Call Start once the application is ready and Close when shutting down.
func NewService(opts ServiceOptions) *Service {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	if opts.Logf == nil {
		opts.Logf = log.Printf
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	s := &Service{
		opts:              opts,
		interval:          interval,
		autoCheck:         opts.AutomaticChecks,
		lastCheck:         opts.InitialLastCheck,
		externalLastCheck: opts.InitialLastCheck,
	}
	if saved := s.loadLastCheck(); saved.After(s.lastCheck) {
		s.lastCheck = saved
	}
	return s
}

// Enabled reports whether this build supports self-updates.
func (s *Service) Enabled() bool {
	return s.opts.Enabled
}

// Start activates automatic background checks. When Enabled and AutomaticChecks
// are both true, it triggers one silent startup check (after StartupDelay, if
// configured) regardless of how recently a previous process checked, and then
// schedules periodic checks at Interval. Calling Start more than once or after
// Close is a no-op.
func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed {
		return
	}
	s.started = true
	if s.opts.StartupDelay > 0 {
		s.startupDue = s.opts.Now().Add(s.opts.StartupDelay)
	}
	s.scheduleLocked()
}

// Close stops scheduling, cancels any in-flight silent background check,
// disables all listeners, and waits for active background checks to exit.
// Calling Close more than once is safe.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.wg.Wait()
		return
	}
	s.closed = true
	s.stopTimerLocked()
	s.cancelInFlightLocked()
	for _, l := range s.listeners {
		l.active.Store(false)
	}
	s.listeners = nil
	s.mu.Unlock()
	s.wg.Wait()
}

// Resume re-evaluates the periodic schedule after system sleep/wake so overdue
// background checks run promptly without duplicating an in-flight check.
func (s *Service) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkCancel != nil {
		return
	}
	s.scheduleLocked()
}

// Check cancels any in-flight silent background check to avoid duplicate
// concurrent requests, defers the next automatic check, and starts the
// interactive user update flow.
func (s *Service) Check() {
	s.mu.Lock()
	if !s.closed {
		s.manualAt = s.opts.Now()
		s.launchChecked = true
		s.stopTimerLocked()
		s.cancelInFlightLocked()
		s.scheduleLocked()
	}
	manual := s.opts.ManualCheck
	s.mu.Unlock()
	if manual != nil {
		manual()
	}
}

// Available returns the newer version currently known to be available, or "".
func (s *Service) Available() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.available
}

// LastCheck returns the timestamp of the last successful update check, or the
// zero time if no check has succeeded yet.
func (s *Service) LastCheck() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCheck
}

// SetAutomaticChecks turns automatic background checks on or off.
// Turning them off stops the timer and cancels any in-flight silent check.
// Turning them on schedules the startup check if none has run yet, or the next
// periodic check otherwise.
func (s *Service) SetAutomaticChecks(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.autoCheck == on {
		return
	}
	s.autoCheck = on
	if !on {
		s.stopTimerLocked()
		s.cancelInFlightLocked()
		return
	}
	s.scheduleLocked()
}

// OnChange subscribes fn to changes in Available or LastCheck and returns an
// idempotent unsubscribe function.
func (s *Service) OnChange(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	l := &changeListener{fn: fn}
	l.active.Store(true)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return func() {}
	}
	s.listeners = append(s.listeners, l)
	s.mu.Unlock()
	return func() {
		l.active.Store(false)
		s.mu.Lock()
		s.listeners = slices.DeleteFunc(s.listeners, func(item *changeListener) bool { return item == l })
		s.mu.Unlock()
	}
}

// SyncExternal merges state reported by the native updater plugin (for example
// after a manual check completes or the user skips a version in the update
// window).
func (s *Service) SyncExternal(available string, lastCheck time.Time, skippedVersion string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	beforeAvailable := s.available
	beforeLastCheck := s.lastCheck

	s.skippedVersion = skippedVersion
	externalChecked := !lastCheck.IsZero() && !lastCheck.Equal(s.externalLastCheck)
	if externalChecked {
		s.externalLastCheck = lastCheck
		s.lastCheck = lastCheck
		s.failed = time.Time{}
		s.manualAt = time.Time{}
		s.launchChecked = true
		if !s.installed {
			s.available = available
		}
		if s.checkCancel == nil {
			s.scheduleLocked()
		}
	} else if !s.installed {
		switch {
		case available != "" && available != s.externalAvailable:
			s.available = available
		case available == "" && s.externalAvailable != "":
			s.available = ""
		case skippedVersion != "" && s.available == skippedVersion:
			s.available = ""
		}
	}
	s.externalAvailable = available

	var listeners []*changeListener
	if s.available != beforeAvailable || !s.lastCheck.Equal(beforeLastCheck) {
		listeners = slices.Clone(s.listeners)
	}
	s.mu.Unlock()

	s.notify(listeners)
}

// MarkInstalled records that an update has been installed and is awaiting
// relaunch, halting further background checks while retaining the installed
// version indicator.
func (s *Service) MarkInstalled(version string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	beforeAvailable := s.available
	s.installed = true
	s.stopTimerLocked()
	s.cancelInFlightLocked()
	if version != "" {
		s.available = version
	}
	var listeners []*changeListener
	if s.available != beforeAvailable {
		listeners = slices.Clone(s.listeners)
	}
	s.mu.Unlock()

	s.notify(listeners)
}

func (s *Service) canScheduleLocked() bool {
	return s.started && !s.closed && s.opts.Enabled && s.autoCheck && !s.installed
}

func (s *Service) stopTimerLocked() {
	s.timerGen++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (s *Service) cancelInFlightLocked() {
	s.checkGen++
	if s.checkCancel != nil {
		s.checkCancel()
		s.checkCancel = nil
	}
}

func (s *Service) scheduleLocked() {
	s.stopTimerLocked()
	if !s.canScheduleLocked() || s.checkCancel != nil || s.opts.Check == nil {
		return
	}
	if !s.launchChecked {
		if !s.startupDue.IsZero() {
			if wait := s.startupDue.Sub(s.opts.Now()); wait > 0 {
				gen := s.timerGen
				s.timer = time.AfterFunc(wait, func() {
					s.onTimer(gen)
				})
				return
			}
		}
		s.startBackgroundCheckLocked()
		return
	}
	now := s.opts.Now()
	due := nextCheckTime(s.lastCheck, s.failed, s.manualAt, s.interval, now)
	wait := due.Sub(now)
	if wait <= 0 {
		s.startBackgroundCheckLocked()
		return
	}
	gen := s.timerGen
	s.timer = time.AfterFunc(wait, func() {
		s.onTimer(gen)
	})
}

func (s *Service) onTimer(gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timerGen != gen {
		return
	}
	s.timer = nil
	s.startBackgroundCheckLocked()
}

func (s *Service) startBackgroundCheckLocked() {
	if !s.canScheduleLocked() || s.checkCancel != nil || s.opts.Check == nil {
		return
	}
	s.stopTimerLocked()
	s.launchChecked = true
	s.checkGen++
	gen := s.checkGen
	ctx, cancel := context.WithCancel(context.Background())
	s.checkCancel = cancel
	s.wg.Add(1)
	go s.runBackgroundCheck(ctx, gen)
}

func (s *Service) runBackgroundCheck(ctx context.Context, gen uint64) {
	defer s.wg.Done()
	version, err := s.opts.Check(ctx)

	canceled := ctx.Err() != nil
	var (
		skipped     string
		readSkipped bool
	)
	if !canceled && err == nil && version != "" && s.opts.SkippedVersion != nil {
		skipped = s.opts.SkippedVersion()
		readSkipped = true
	}

	var (
		listeners  []*changeListener
		saveTime   time.Time
		shouldSave bool
		logErr     error
		prompt     string
	)

	s.mu.Lock()
	if s.checkGen != gen {
		s.mu.Unlock()
		return
	}
	cancel := s.checkCancel
	s.checkCancel = nil
	if cancel != nil {
		cancel()
	}
	if s.closed || canceled || errors.Is(err, context.Canceled) {
		s.scheduleLocked()
		s.mu.Unlock()
		return
	}

	beforeAvailable := s.available
	beforeLastCheck := s.lastCheck
	if err != nil {
		s.failed = s.opts.Now()
		logErr = err
		if !s.installed {
			s.available = ""
		}
	} else {
		s.failed = time.Time{}
		s.manualAt = time.Time{}
		s.lastCheck = s.opts.Now()
		saveTime = s.lastCheck
		shouldSave = true
		if readSkipped {
			s.skippedVersion = skipped
		}
		if !s.installed {
			if version != "" && version == s.skippedVersion {
				s.available = ""
			} else {
				s.available = version
			}
			if s.available != "" && s.available != s.prompted && s.opts.Prompt != nil {
				s.prompted = s.available
				prompt = s.available
			}
		}
	}
	if s.available != beforeAvailable || !s.lastCheck.Equal(beforeLastCheck) {
		listeners = slices.Clone(s.listeners)
	}
	s.scheduleLocked()
	s.mu.Unlock()

	if logErr != nil {
		s.opts.Logf("background update check: %v", logErr)
	}
	if shouldSave {
		s.saveLastCheck(saveTime)
	}
	s.notify(listeners)
	if prompt != "" {
		s.opts.Prompt(prompt)
	}
}

func (s *Service) notify(listeners []*changeListener) {
	if len(listeners) == 0 {
		return
	}
	dispatch := s.opts.Dispatch
	if dispatch == nil {
		dispatch = func(fn func()) { fn() }
	}
	dispatch(func() {
		for _, l := range listeners {
			if l.active.Load() {
				l.fn()
			}
		}
	})
}

func (s *Service) loadLastCheck() time.Time {
	if s.opts.StatePath == "" {
		return time.Time{}
	}
	data, err := os.ReadFile(s.opts.StatePath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.opts.Logf("load update check state: %v", err)
		}
		return time.Time{}
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		s.opts.Logf("parse update check state: %v", err)
		return time.Time{}
	}
	return st.LastCheck
}

func (s *Service) saveLastCheck(t time.Time) {
	if s.opts.StatePath == "" || t.IsZero() {
		return
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.opts.StatePath), 0o755); err != nil {
		s.opts.Logf("create update check state directory: %v", err)
		return
	}
	data, err := json.Marshal(persistedState{LastCheck: t.UTC()})
	if err != nil {
		s.opts.Logf("encode update check state: %v", err)
		return
	}
	if err := fsutil.WriteFileAtomic(s.opts.StatePath, data, 0o600); err != nil {
		s.opts.Logf("save update check state: %v", err)
	}
}

func nextCheckTime(last, failed, manualAt time.Time, interval time.Duration, now time.Time) time.Time {
	if last.After(now) {
		last = now
	}
	due := last.Add(interval)
	retryInterval := min(interval, maxRetryDelay)
	if !failed.IsZero() {
		f := failed
		if f.After(now) {
			f = now
		}
		// failed is only recorded for background automatic checks; retry within
		// min(interval, 1h) even when an earlier launch checked recently.
		due = f.Add(retryInterval)
	}
	if !manualAt.IsZero() {
		m := manualAt
		if m.After(now) {
			m = now
		}
		if cooldown := m.Add(retryInterval); cooldown.After(due) {
			due = cooldown
		}
	}
	return due
}
