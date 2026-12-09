package session

import (
	"os"
	"testing"
	"time"
)

func TestTakeRelaunch(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	args := []string{"."}
	tests := []struct {
		name string
		args []string
		now  time.Time
		want bool
	}{
		{"same args", args, at.Add(time.Second), true},
		{"at the limit", args, at.Add(RelaunchTTL), true},
		{"expired", args, at.Add(RelaunchTTL + time.Second), false},
		{"before the quit", args, at.Add(-time.Second), false},
		{"other args", []string{"/other"}, at.Add(time.Second), false},
		{"no args", nil, at.Add(time.Second), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := SaveRelaunch(dir, args, at); err != nil {
				t.Fatal(err)
			}
			if got := TakeRelaunch(dir, tc.args, tc.now); got != tc.want {
				t.Fatalf("TakeRelaunch = %v; want %v", got, tc.want)
			}
			if _, err := os.Stat(relaunchPath(dir)); !os.IsNotExist(err) {
				t.Fatalf("TakeRelaunch must remove the record, stat error = %v", err)
			}
			if TakeRelaunch(dir, tc.args, tc.now) {
				t.Fatal("a record must be taken once")
			}
		})
	}
}

func TestTakeRelaunchWithoutArgs(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if TakeRelaunch(dir, nil, now) {
		t.Fatal("no record must not claim a relaunch")
	}
	if err := SaveRelaunch(dir, nil, now); err != nil {
		t.Fatal(err)
	}
	if !TakeRelaunch(dir, []string{}, now) {
		t.Fatal("a relaunch without arguments must match a launch without arguments")
	}
}

func TestTakeRelaunchRejectsInvalidRecord(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(relaunchPath(dir), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if TakeRelaunch(dir, nil, time.Now()) {
		t.Fatal("an invalid record must not claim a relaunch")
	}
	if _, err := os.Stat(relaunchPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("an invalid record must be removed, stat error = %v", err)
	}
}
