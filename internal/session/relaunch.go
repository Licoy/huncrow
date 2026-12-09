package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const relaunchVersion = 1

// RelaunchTTL is how long after [SaveRelaunch] the instance it starts may
// still claim the record with [TakeRelaunch]. On macOS the update is swapped
// in after the quit, before the new instance starts.
const RelaunchTTL = 2 * time.Minute

// relaunch is the record of a quit that relaunches the app.
type relaunch struct {
	Version int       `json:"version"`
	Args    []string  `json:"args"`
	At      time.Time `json:"at"`
}

// SaveRelaunch records that the app quits at now to relaunch with args, the
// arguments it started with, which the new instance inherits.
func SaveRelaunch(dir string, args []string, now time.Time) error {
	return writeJSON(relaunchPath(dir), relaunch{Version: relaunchVersion, Args: args, At: now})
}

// TakeRelaunch reports whether the instance that started at now with args is
// the one a [SaveRelaunch] at most [RelaunchTTL] before started, so that it
// restores the windows left open instead of opening the inherited args. The
// record is removed either way.
func TakeRelaunch(dir string, args []string, now time.Time) bool {
	path := relaunchPath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_ = removeFile(path)
	var rec relaunch
	if json.Unmarshal(data, &rec) != nil || rec.Version != relaunchVersion {
		return false
	}
	age := now.Sub(rec.At)
	return age >= 0 && age <= RelaunchTTL && slices.Equal(rec.Args, args)
}

func relaunchPath(dir string) string {
	return filepath.Join(dir, "relaunch.json")
}
