package appupdate

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func waitChan[T any](t *testing.T, ch <-chan T, desc string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", desc)
		var zero T
		return zero
	}
}

func expectNoEvent[T any](t *testing.T, ch <-chan T, wait time.Duration, desc string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("unexpected %s: %v", desc, v)
	case <-time.After(wait):
	}
}

func TestServiceStartupCheckWhenAutoCheckEnabled(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	statePath := filepath.Join(t.TempDir(), "state", "update-check.json")
	var checks, manualChecks atomic.Int32
	changed := make(chan struct{}, 4)

	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        6 * time.Hour,
		StatePath:       statePath,
		Check: func(ctx context.Context) (string, error) {
			checks.Add(1)
			return "0.5.0", nil
		},
		ManualCheck: func() { manualChecks.Add(1) },
		Dispatch:    func(fn func()) { go fn() },
		Now:         clock.Now,
	})
	t.Cleanup(svc.Close)

	off := svc.OnChange(func() { changed <- struct{}{} })
	defer off()

	svc.Start()
	svc.Start() // idempotent

	waitChan(t, changed, "startup check change notification")
	if got := svc.Available(); got != "0.5.0" {
		t.Fatalf("Available() = %q, want 0.5.0", got)
	}
	if got := svc.LastCheck(); !got.Equal(clock.Now()) {
		t.Fatalf("LastCheck() = %v, want %v", got, clock.Now())
	}
	if checks.Load() != 1 {
		t.Fatalf("background checks = %d, want 1", checks.Load())
	}
	if manualChecks.Load() != 0 {
		t.Fatalf("manual checks = %d, want 0 (startup check must stay silent)", manualChecks.Load())
	}
	expectNoEvent(t, changed, 30*time.Millisecond, "extra change notification")
}

func TestServiceStartupCheckIgnoresRecentLastCheckOnRestart(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	statePath := filepath.Join(t.TempDir(), "state", "update-check.json")

	// First process completes a check and persists LastCheck.
	firstDone := make(chan struct{}, 1)
	first := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        6 * time.Hour,
		StatePath:       statePath,
		Check: func(context.Context) (string, error) {
			return "", nil
		},
		Now: clock.Now,
	})
	first.OnChange(func() { firstDone <- struct{}{} })
	first.Start()
	waitChan(t, firstDone, "first launch check")
	first.Close()

	// Restart 1 minute later (well inside the 6h interval): must still check at launch.
	clock.Advance(time.Minute)
	secondDone := make(chan struct{}, 1)
	var secondChecks atomic.Int32
	second := NewService(ServiceOptions{
		Enabled:          true,
		AutomaticChecks:  true,
		Interval:         6 * time.Hour,
		StatePath:        statePath,
		InitialLastCheck: clock.Now().Add(-30 * time.Second),
		Check: func(context.Context) (string, error) {
			secondChecks.Add(1)
			return "0.5.1", nil
		},
		Now: clock.Now,
	})
	t.Cleanup(second.Close)

	if prev := second.LastCheck(); !prev.Equal(clock.Now().Add(-30 * time.Second)) {
		t.Fatalf("initial LastCheck() = %v, want recent timestamp", prev)
	}
	second.OnChange(func() { secondDone <- struct{}{} })
	second.Start()
	waitChan(t, secondDone, "second launch check after restart")

	if secondChecks.Load() != 1 {
		t.Fatalf("second launch checks = %d, want 1", secondChecks.Load())
	}
	if got := second.Available(); got != "0.5.1" {
		t.Fatalf("Available() = %q, want 0.5.1", got)
	}
	if got := second.LastCheck(); !got.Equal(clock.Now()) {
		t.Fatalf("LastCheck() = %v, want %v", got, clock.Now())
	}
}

func TestServiceStartupDoesNotCheckWhenAutoCheckDisabled(t *testing.T) {
	checked := make(chan struct{}, 2)
	var manualChecks atomic.Int32
	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: false,
		Interval:        time.Hour,
		Check: func(context.Context) (string, error) {
			checked <- struct{}{}
			return "1.0.0", nil
		},
		ManualCheck: func() { manualChecks.Add(1) },
	})
	t.Cleanup(svc.Close)

	svc.Start()
	expectNoEvent(t, checked, 50*time.Millisecond, "background check while autoCheck is off")
	if got := svc.Available(); got != "" {
		t.Fatalf("Available() = %q, want empty", got)
	}
	if manualChecks.Load() != 0 {
		t.Fatalf("manual checks = %d, want 0", manualChecks.Load())
	}

	// Turning autoCheck on after launch triggers the first silent check.
	svc.SetAutomaticChecks(true)
	waitChan(t, checked, "background check after enabling autoCheck")
}

func TestServiceDisabledBuildSkipsBackgroundChecks(t *testing.T) {
	checked := make(chan struct{}, 1)
	var manualChecks atomic.Int32
	svc := NewService(ServiceOptions{
		Enabled:         false,
		AutomaticChecks: true,
		Interval:        time.Millisecond,
		Check: func(context.Context) (string, error) {
			checked <- struct{}{}
			return "1.0.0", nil
		},
		ManualCheck: func() { manualChecks.Add(1) },
	})
	t.Cleanup(svc.Close)

	svc.Start()
	expectNoEvent(t, checked, 40*time.Millisecond, "background check on disabled build")
	svc.Check()
	if manualChecks.Load() != 1 {
		t.Fatalf("manual checks = %d, want 1", manualChecks.Load())
	}
}

func TestServiceSilentUpToDateAndErrorHandling(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC))
	var (
		mu       sync.Mutex
		logs     []string
		manual   atomic.Int32
		checkErr = errors.New("network unreachable")
		done     = make(chan struct{}, 2)
	)
	svc := NewService(ServiceOptions{
		Enabled:          true,
		AutomaticChecks:  true,
		Interval:         6 * time.Hour,
		InitialLastCheck: clock.Now().Add(-2 * time.Hour),
		Check: func(context.Context) (string, error) {
			defer func() { done <- struct{}{} }()
			mu.Lock()
			err := checkErr
			mu.Unlock()
			return "", err
		},
		ManualCheck: func() { manual.Add(1) },
		Logf: func(format string, args ...any) {
			mu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			mu.Unlock()
		},
		Now: clock.Now,
	})
	t.Cleanup(svc.Close)

	svc.Start()
	waitChan(t, done, "failed startup check")
	expectNoEvent(t, done, 40*time.Millisecond, "tight retry loop after failure")

	if manual.Load() != 0 {
		t.Fatalf("manual checks = %d, want 0", manual.Load())
	}
	if !svc.LastCheck().Equal(clock.Now().Add(-2 * time.Hour)) {
		t.Fatalf("failed check mutated LastCheck to %v", svc.LastCheck())
	}
	mu.Lock()
	logged := strings.Join(logs, "\n")
	checkErr = nil
	mu.Unlock()
	if !strings.Contains(logged, "network unreachable") {
		t.Fatalf("expected failure to be logged, got %q", logged)
	}

	// Advance past the 1h retry backoff and simulate wake-up: up-to-date check succeeds silently.
	clock.Advance(time.Hour)
	changed := make(chan struct{}, 1)
	svc.OnChange(func() { changed <- struct{}{} })
	svc.Resume()
	waitChan(t, done, "retry up-to-date check")
	waitChan(t, changed, "up-to-date LastCheck notification")
	if svc.Available() != "" {
		t.Fatalf("Available() = %q, want empty", svc.Available())
	}
	if !svc.LastCheck().Equal(clock.Now()) {
		t.Fatalf("LastCheck() = %v, want %v", svc.LastCheck(), clock.Now())
	}
	if manual.Load() != 0 {
		t.Fatalf("manual checks = %d, want 0", manual.Load())
	}
}

func TestServicePeriodicCheckAndResume(t *testing.T) {
	checked := make(chan int, 4)
	var count atomic.Int32
	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        25 * time.Millisecond,
		Check: func(context.Context) (string, error) {
			n := int(count.Add(1))
			checked <- n
			if n >= 2 {
				return "0.6.0", nil
			}
			return "", nil
		},
	})
	t.Cleanup(svc.Close)

	svc.Start()
	if n := waitChan(t, checked, "startup check"); n != 1 {
		t.Fatalf("first check = %d, want 1", n)
	}
	if n := waitChan(t, checked, "periodic check"); n != 2 {
		t.Fatalf("second check = %d, want 2", n)
	}
	// Wait briefly for state update after check 2 returns.
	deadline := time.Now().Add(time.Second)
	for svc.Available() != "0.6.0" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := svc.Available(); got != "0.6.0" {
		t.Fatalf("Available() after periodic check = %q, want 0.6.0", got)
	}
}

func TestServiceBackgroundCheckPromptsOncePerVersion(t *testing.T) {
	versions := []string{"0.5.0", "0.5.0", "0.6.0", "0.7.0"}
	var count atomic.Int32
	prompts := make(chan string, 8)
	var manual atomic.Int32
	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        10 * time.Millisecond,
		Check: func(context.Context) (string, error) {
			if n := int(count.Add(1)); n <= len(versions) {
				return versions[n-1], nil
			}
			return "", nil
		},
		ManualCheck:    func() { manual.Add(1) },
		Prompt:         func(v string) { prompts <- v },
		SkippedVersion: func() string { return "0.7.0" },
	})
	t.Cleanup(svc.Close)

	svc.Start()
	if v := waitChan(t, prompts, "first prompt"); v != "0.5.0" {
		t.Fatalf("first prompt = %q, want 0.5.0", v)
	}
	if v := waitChan(t, prompts, "second prompt"); v != "0.6.0" {
		t.Fatalf("second prompt = %q, want 0.6.0", v)
	}
	deadline := time.Now().Add(3 * time.Second)
	for count.Load() <= int32(len(versions))+1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	expectNoEvent(t, prompts, 50*time.Millisecond, "prompt for repeated, skipped or no version")
	if manual.Load() != 0 {
		t.Fatalf("manual checks = %d, want 0", manual.Load())
	}
}

func TestServiceCloseCancelsInFlightCheckAndDropsNotifications(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan error, 1)
	var logCount, changeCount atomic.Int32

	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        time.Hour,
		Check: func(ctx context.Context) (string, error) {
			close(started)
			<-ctx.Done()
			canceled <- ctx.Err()
			return "", ctx.Err()
		},
		Logf: func(string, ...any) { logCount.Add(1) },
	})
	svc.OnChange(func() { changeCount.Add(1) })
	svc.Start()
	waitChan(t, started, "in-flight startup check")

	svc.Close()
	svc.Close() // idempotent

	if err := waitChan(t, canceled, "canceled check context"); !errors.Is(err, context.Canceled) {
		t.Fatalf("check context err = %v, want context.Canceled", err)
	}
	if logCount.Load() != 0 {
		t.Fatalf("canceled check logged %d errors, want 0", logCount.Load())
	}
	if changeCount.Load() != 0 {
		t.Fatalf("closed service delivered %d notifications, want 0", changeCount.Load())
	}
	// Post-close calls must be safe no-ops.
	svc.Start()
	svc.Resume()
	svc.SetAutomaticChecks(false)
	svc.SetAutomaticChecks(true)
	off := svc.OnChange(func() { t.Error("listener invoked after close") })
	off()
}

func TestServiceDisableAutoCheckCancelsInFlightCheck(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan error, 1)
	var logCount atomic.Int32

	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        20 * time.Millisecond,
		Check: func(ctx context.Context) (string, error) {
			close(started)
			<-ctx.Done()
			canceled <- ctx.Err()
			return "", ctx.Err()
		},
		Logf: func(string, ...any) { logCount.Add(1) },
	})
	t.Cleanup(svc.Close)

	svc.Start()
	waitChan(t, started, "in-flight check")
	svc.SetAutomaticChecks(false)

	if err := waitChan(t, canceled, "canceled check on toggle off"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if logCount.Load() != 0 {
		t.Fatalf("canceled check logged %d errors, want 0", logCount.Load())
	}
}

func TestServiceManualCheckDedupSkippedAndInstalledSync(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC))
	started := make(chan struct{})
	canceled := make(chan struct{})
	var (
		mu         sync.Mutex
		nextVer    = "2.0.0"
		skippedVer = ""
		checks     atomic.Int32
		manual     atomic.Int32
	)
	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        time.Hour,
		Check: func(ctx context.Context) (string, error) {
			if checks.Add(1) == 1 {
				close(started)
				<-ctx.Done()
				close(canceled)
				return "", ctx.Err()
			}
			mu.Lock()
			v := nextVer
			mu.Unlock()
			return v, nil
		},
		ManualCheck: func() { manual.Add(1) },
		SkippedVersion: func() string {
			mu.Lock()
			defer mu.Unlock()
			return skippedVer
		},
		Now: clock.Now,
	})
	t.Cleanup(svc.Close)

	changes := make(chan string, 8)
	svc.OnChange(func() { changes <- svc.Available() })

	// 1. Manual Check cancels the in-flight background check so requests never overlap.
	svc.Start()
	waitChan(t, started, "in-flight startup check")
	svc.Check()
	waitChan(t, canceled, "background check canceled by manual Check")
	if manual.Load() != 1 {
		t.Fatalf("manual checks = %d, want 1", manual.Load())
	}

	// 2. Native plugin completes manual check and discovers 2.0.0.
	t1 := clock.Now().Add(2 * time.Second)
	svc.SyncExternal("2.0.0", t1, "")
	if got := waitChan(t, changes, "manual check discovery"); got != "2.0.0" {
		t.Fatalf("Available() = %q, want 2.0.0", got)
	}
	if !svc.LastCheck().Equal(t1) {
		t.Fatalf("LastCheck() = %v, want %v", svc.LastCheck(), t1)
	}

	// 3. User clicks Skip This Version in native window.
	mu.Lock()
	skippedVer = "2.0.0"
	mu.Unlock()
	svc.SyncExternal("", t1, "2.0.0")
	if got := waitChan(t, changes, "skip notification"); got != "" {
		t.Fatalf("Available() after skip = %q, want empty", got)
	}

	// 4. Next background check after interval still sees 2.0.0 -> remains hidden, LastCheck advances.
	clock.Advance(2 * time.Hour)
	svc.Resume()
	if got := waitChan(t, changes, "skipped version check LastCheck update"); got != "" {
		t.Fatalf("Available() for skipped version = %q, want empty", got)
	}
	if checks.Load() != 2 {
		t.Fatalf("checks = %d, want 2", checks.Load())
	}

	// 5. Newer version 2.1.0 is advertised again.
	mu.Lock()
	nextVer = "2.1.0"
	mu.Unlock()
	clock.Advance(2 * time.Hour)
	svc.Resume()
	if got := waitChan(t, changes, "newer version notification"); got != "2.1.0" {
		t.Fatalf("Available() = %q, want 2.1.0", got)
	}

	// 6. Installing halts further background checks and preserves AvailableVersion until relaunch.
	svc.MarkInstalled("2.1.0")
	before := checks.Load()
	clock.Advance(10 * time.Hour)
	svc.Resume()
	time.Sleep(25 * time.Millisecond)
	if checks.Load() != before || svc.Available() != "2.1.0" {
		t.Fatalf("installed state: checks=%d (before %d) available=%q", checks.Load(), before, svc.Available())
	}
}

func TestServiceConcurrentSafety(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        5 * time.Millisecond,
		StatePath:       filepath.Join(t.TempDir(), "update-check.json"),
		Check: func(ctx context.Context) (string, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(2 * time.Millisecond):
				return "1.2.3", nil
			}
		},
		ManualCheck: func() {},
		Dispatch:    func(fn func()) { go fn() },
		Logf:        func(string, ...any) {},
	})

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			off := svc.OnChange(func() {
				_ = svc.Available()
				_ = svc.LastCheck()
			})
			defer off()
			for j := range 20 {
				switch (id + j) % 6 {
				case 0:
					svc.Start()
				case 1:
					svc.SetAutomaticChecks(j%2 == 0)
				case 2:
					svc.Resume()
				case 3:
					svc.SyncExternal("1.2.3", time.Now(), "")
				case 4:
					_ = svc.Available()
					_ = svc.LastCheck()
				case 5:
					svc.Check()
				}
			}
		}(i)
	}
	wg.Wait()
	svc.Close()

	if maxInFlight.Load() > 1 {
		t.Fatalf("max concurrent background checks = %d, want <= 1", maxInFlight.Load())
	}
}

func TestServiceStartupDelay(t *testing.T) {
	checked := make(chan struct{}, 2)
	svc := NewService(ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        time.Hour,
		StartupDelay:    70 * time.Millisecond,
		Check: func(context.Context) (string, error) {
			checked <- struct{}{}
			return "1.0.0", nil
		},
	})
	t.Cleanup(svc.Close)

	svc.Start()
	expectNoEvent(t, checked, 35*time.Millisecond, "startup check before StartupDelay elapsed")
	waitChan(t, checked, "delayed startup check")
}

func TestServiceStartupDelayCanceledByManualCheckAndClose(t *testing.T) {
	t.Run("manual check cancels pending startup delay", func(t *testing.T) {
		checked := make(chan struct{}, 2)
		var manual atomic.Int32
		svc := NewService(ServiceOptions{
			Enabled:         true,
			AutomaticChecks: true,
			Interval:        time.Hour,
			StartupDelay:    60 * time.Millisecond,
			Check: func(context.Context) (string, error) {
				checked <- struct{}{}
				return "1.0.0", nil
			},
			ManualCheck: func() { manual.Add(1) },
		})
		t.Cleanup(svc.Close)

		svc.Start()
		svc.Check()
		if manual.Load() != 1 {
			t.Fatalf("manual checks = %d, want 1", manual.Load())
		}
		expectNoEvent(t, checked, 100*time.Millisecond, "background check after manual check canceled startup delay")
	})

	t.Run("close stops pending startup delay", func(t *testing.T) {
		checked := make(chan struct{}, 2)
		svc := NewService(ServiceOptions{
			Enabled:         true,
			AutomaticChecks: true,
			Interval:        time.Hour,
			StartupDelay:    50 * time.Millisecond,
			Check: func(context.Context) (string, error) {
				checked <- struct{}{}
				return "1.0.0", nil
			},
		})
		svc.Start()
		svc.Close()
		expectNoEvent(t, checked, 90*time.Millisecond, "background check after Close")
	})
}
