package app

import (
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/session"
)

func TestAppStartAfterRelaunchRestoresWindows(t *testing.T) {
	folder := appTestFolder(t)
	tests := []struct {
		name        string
		saved       []string // nil: no relaunch record
		wantRestore bool
	}{
		{"relaunch with the same args", []string{folder}, true},
		{"no relaunch", nil, false},
		{"relaunch with other args", []string{appTestFolder(t)}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.saved != nil {
				if err := session.SaveRelaunch(dir, tc.saved, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			a := makeWindowTestApp(Options{StateDir: dir})
			a.launchArgs = []string{folder}
			a.Start(cli.Request{Folders: []string{folder}})
			if len(a.created) != 1 {
				t.Fatalf("created %d windows; want 1", len(a.created))
			}
			w := a.created[0]
			if tc.wantRestore && (!w.restore || w.opening != "") {
				t.Fatalf("a relaunch must restore the windows left open instead of opening its inherited args: %+v", w)
			}
			if !tc.wantRestore && (w.restore || w.opening != folder) {
				t.Fatalf("a launch that is not the relaunch must open its args: %+v", w)
			}
		})
	}
}

func TestAppRecordsRelaunchAtQuit(t *testing.T) {
	args := []string{"."}
	tests := []struct {
		name       string
		relaunch   bool
		event      mygo.QuitEvent
		wantRecord bool
	}{
		{"relaunch", true, mygo.QuitEvent{}, true},
		{"quit", false, mygo.QuitEvent{}, false},
		{"session ending", true, mygo.QuitEvent{SessionEnding: true}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			a := makeWindowTestApp(Options{StateDir: dir})
			a.launchArgs = args
			a.relaunching = func() bool { return tc.relaunch }
			a.Start(cli.Request{})
			a.created[0].root = appTestFolder(t)
			a.beforeQuit(&tc.event)
			if got := session.TakeRelaunch(dir, args, time.Now()); got != tc.wantRecord {
				t.Fatalf("relaunch recorded = %v; want %v", got, tc.wantRecord)
			}
			if got := session.OpenWindows(dir); len(got) != 1 {
				t.Fatalf("open windows = %v; want the window remembered", got)
			}
		})
	}
}

func TestAppRelaunchSurvivesQuitApprovals(t *testing.T) {
	tests := []struct {
		name string
		// relaunchAt is the beforeQuit call, from 0, that a relaunch asks;
		// -1 for none.
		relaunchAt int
		want       string
	}{
		{"relaunch held up by unsaved changes", 0, "relaunch"},
		{"relaunch during a quit's confirmation", 1, "relaunch"},
		{"quit", -1, "quit"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			a := makeWindowTestApp(Options{StateDir: dir})
			calls := 0
			a.relaunching = func() bool { return calls == tc.relaunchAt }
			a.Start(cli.Request{})
			a.newWindow()
			w1, w2 := a.created[0], a.created[1]
			w1.root, w2.root = appTestFolder(t), appTestFolder(t)
			w1.dirty, w2.dirty = true, true

			a.beforeQuit(&mygo.QuitEvent{})
			calls++
			a.beforeQuit(&mygo.QuitEvent{}) // e.g. Relaunch Now while asked
			calls++
			for a.quitting != nil && a.quitting.waiting != nil {
				a.quitting.waiting.wb.(*windowTestWindow).approve()
			}
			if !slices.Equal(a.events[len(a.events)-1:], []string{tc.want}) ||
				slices.Contains(a.events, "quit") && slices.Contains(a.events, "relaunch") {
				t.Fatalf("events = %v; want the approved quit to end with %q", a.events, tc.want)
			}
			// The requested quit or relaunch runs the quit sequence again.
			a.beforeQuit(&mygo.QuitEvent{})
			if w1.commits != 1 || w2.commits != 1 {
				t.Fatal("the approved quit must commit every window")
			}
			if got := session.TakeRelaunch(dir, nil, time.Now()); got != (tc.want == "relaunch") {
				t.Fatalf("relaunch recorded = %v", got)
			}
		})
	}
}

func stackProbe(fn func()) { fn() }

// laterProbe returns a closure that runs fn once laterProbe has returned, as
// Relaunch's main-thread task runs after Relaunch.
func laterProbe(fn func()) func() { return func() { fn() } }

func TestCalledFrom(t *testing.T) {
	const pkg = "github.com/Licoy/huncrow/internal/app."
	if calledFrom(pkg + "stackProbe") {
		t.Fatal("the probe is not on the stack yet")
	}
	var direct, closure, prefix bool
	stackProbe(func() {
		direct = calledFrom(pkg + "stackProbe")
		prefix = calledFrom(pkg + "stack")
	})
	laterProbe(func() { closure = calledFrom(pkg + "laterProbe") })()
	if !direct || !closure || prefix {
		t.Fatalf("calledFrom: direct %v, closure %v, name prefix %v; want true, true, false", direct, closure, prefix)
	}
}

func TestMygoRelaunchName(t *testing.T) {
	// quitFromRelaunch finds Relaunch by name: fail when MyGo renames it.
	name := runtime.FuncForPC(reflect.ValueOf((*mygo.Application).Relaunch).Pointer()).Name()
	if name != mygoRelaunch {
		t.Fatalf("MyGo's Relaunch is %q; update mygoRelaunch", name)
	}
}
