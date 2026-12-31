package app

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/appupdate"
	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/locales"
)

type fakeUpdates struct {
	enabled   bool
	version   string
	starts    int
	closes    int
	checks    int
	autoCheck []bool
	lastCheck time.Time
	change    func()
}

func (u *fakeUpdates) Enabled() bool     { return u.enabled }
func (u *fakeUpdates) Start()            { u.starts++ }
func (u *fakeUpdates) Close()            { u.closes++ }
func (u *fakeUpdates) Check()            { u.checks++ }
func (u *fakeUpdates) Available() string { return u.version }
func (u *fakeUpdates) LastCheck() time.Time {
	return u.lastCheck
}
func (u *fakeUpdates) SetAutomaticChecks(on bool) {
	u.autoCheck = append(u.autoCheck, on)
}
func (u *fakeUpdates) OnChange(fn func()) func() {
	u.change = fn
	return func() { u.change = nil }
}

func TestUpdateMenuStateAndSubscription(t *testing.T) {
	u := &fakeUpdates{}
	w := New(Options{Updates: u})
	t.Cleanup(w.shutdown)
	invalidations := 0
	w.watchUpdates(func() { invalidations++ })

	for _, tc := range []struct {
		enabled bool
		version string
		label   string
		dot     bool
	}{
		{false, "", menuActionCheckUpdates(), false},
		{true, "1.2.3", locales.UpdateVersionAvailable("1.2.3"), true},
		{true, "", menuActionCheckUpdates(), false},
	} {
		u.enabled, u.version = tc.enabled, tc.version
		u.change()
		entry, ok := findMenuEntry(w.settingsMenuEntries(), tc.label)
		button := w.settingsButton()
		if !ok || entry.Disabled || button.Dot != tc.dot || button.Disabled {
			t.Errorf("update for enabled=%t version=%q: found=%t disabled=%t dot=%t settingsDisabled=%t",
				tc.enabled, tc.version, ok, entry.Disabled, button.Dot, button.Disabled)
		}
	}
	if invalidations != 3 {
		t.Errorf("redraw requests = %d; want 3", invalidations)
	}
	w.shutdown()
	if u.change != nil {
		t.Error("shutdown left the updater subscribed")
	}
}

func TestUpdateActionEntrypoints(t *testing.T) {
	u := &fakeUpdates{}
	w := New(Options{Updates: u})
	t.Cleanup(w.shutdown)
	label := menuActionCheckUpdates()
	for _, items := range [][]*mygo.MenuItem{w.nativeAppMenuItems(), w.nativeHelpMenuItems()} {
		it := findNativeItem(items, label)
		if it == nil || it.Disabled {
			t.Fatal("update action missing or disabled in native menu")
		}
		it.Click(it, nil)
	}
	entry, ok := findMenuEntry(w.appHelpMenuEntries(), label)
	if !ok || entry.Disabled {
		t.Fatal("update action missing or disabled in custom menu")
	}
	entry.Do()
	items := w.commandItems(label)
	if len(items) != 1 || items[0].title != label || items[0].disabled {
		t.Fatalf("update command not available: %+v", items)
	}
	items[0].run(false)
	if u.checks != 4 {
		t.Errorf("update checks = %d; want 4", u.checks)
	}
}

func TestNilUpdates(t *testing.T) {
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.watchUpdates(func() { t.Error("redraw requested without an updater") })
	w.run(actionCheckUpdates)
	entry, ok := findMenuEntry(w.settingsMenuEntries(), menuActionCheckUpdates())
	if b := w.settingsButton(); !ok || !entry.Disabled || b.Dot || b.Disabled {
		t.Errorf("without updater: found=%t disabled=%t dot=%t settingsDisabled=%t", ok, entry.Disabled, b.Dot, b.Disabled)
	}
}

func TestSettingsSyncAutomaticUpdates(t *testing.T) {
	u := &fakeUpdates{}
	w := New(Options{Updates: u})
	t.Cleanup(w.shutdown)

	w.set.UpdateCheckInterval = "1h"
	w.commitSettings()
	w.set.EditorLineNumbers = !w.set.EditorLineNumbers
	w.commitSettings()
	if len(u.autoCheck) != 0 {
		t.Fatalf("unrelated settings toggled automatic updates: %v", u.autoCheck)
	}

	w.set.UpdateAutoCheck = false
	w.commitSettings()
	// Reapplying the saved settings has no effect.
	w.applySettings(w.set)
	reloaded := w.set
	reloaded.UpdateAutoCheck = true
	w.applySettings(reloaded)
	if want := []bool{false, true}; !slices.Equal(u.autoCheck, want) {
		t.Fatalf("SetAutomaticChecks calls = %v, want %v", u.autoCheck, want)
	}
}

func TestAppStartTriggersUpdatesLifecycleOnce(t *testing.T) {
	u := &fakeUpdates{enabled: true}
	a := makeWindowTestApp(Options{Updates: u})
	a.Start(cli.Request{})
	a.newWindow()
	if u.starts != 1 {
		t.Fatalf("Updates.Start calls = %d, want 1", u.starts)
	}
	a.stopUpdates()
	if u.closes != 1 {
		t.Fatalf("Updates.Close calls = %d, want 1", u.closes)
	}
}

func TestAppStartupSilentCheckUpdatesWorkbenchIndicator(t *testing.T) {
	var manualChecks atomic.Int32
	redraw := make(chan struct{}, 4)
	svc := appupdate.NewService(appupdate.ServiceOptions{
		Enabled:         true,
		AutomaticChecks: true,
		Interval:        6 * time.Hour,
		Check: func(context.Context) (string, error) {
			return "0.5.0", nil
		},
		ManualCheck: func() { manualChecks.Add(1) },
	})
	t.Cleanup(svc.Close)

	w := New(Options{Updates: svc})
	t.Cleanup(w.shutdown)
	w.watchUpdates(func() { redraw <- struct{}{} })

	a := makeWindowTestApp(Options{Updates: svc})
	a.Start(cli.Request{})

	select {
	case <-redraw:
	case <-time.After(3 * time.Second):
		t.Fatal("startup check did not notify the workbench to redraw")
	}
	button := w.settingsButton()
	if !button.Dot || button.Description != locales.UpdateVersionAvailable("0.5.0") {
		t.Fatalf("settings after startup check: description=%q dot=%t", button.Description, button.Dot)
	}
	if svc.LastCheck().IsZero() {
		t.Fatal("startup check did not record LastCheck")
	}
	if manualChecks.Load() != 0 {
		t.Fatalf("startup check triggered interactive manual check %d times", manualChecks.Load())
	}
	a.stopUpdates()
}

func TestAppStartupSkipsCheckWhenAutoCheckDisabled(t *testing.T) {
	checked := make(chan struct{}, 1)
	svc := appupdate.NewService(appupdate.ServiceOptions{
		Enabled:         true,
		AutomaticChecks: false,
		Interval:        6 * time.Hour,
		Check: func(context.Context) (string, error) {
			checked <- struct{}{}
			return "0.5.0", nil
		},
	})
	t.Cleanup(svc.Close)

	w := New(Options{Updates: svc})
	t.Cleanup(w.shutdown)
	a := makeWindowTestApp(Options{Updates: svc})
	a.Start(cli.Request{})

	select {
	case <-checked:
		t.Fatal("startup triggered an update check with automatic checks disabled")
	case <-time.After(50 * time.Millisecond):
	}
	if button := w.settingsButton(); button.Dot {
		t.Fatalf("unexpected update indicator dot with automatic checks disabled: %+v", button)
	}
	a.stopUpdates()
}
