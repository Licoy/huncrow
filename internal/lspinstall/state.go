package lspinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/shellenv"
)

const stateFile = "state.json"

type stateEntry struct {
	Installed
	NodeVersion string `json:"nodeVersion,omitempty"`
}

type pendingInstall struct {
	name, version, entry string
	node                 nodeRuntime
	args                 []string
}

// Installed reports the current installation, if its command is still usable.
func (in *Installer) Installed(name string) (Installed, bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	state, err := in.readState()
	if err != nil {
		return Installed{}, false
	}
	entry, ok := state[name]
	if !ok || !in.usableEntry(name, entry) {
		return Installed{}, false
	}
	return entry.Installed, true
}

// InstalledAll reads state.json once and returns all currently usable
// installations keyed by package name.
func (in *Installer) InstalledAll() map[string]Installed {
	in.mu.Lock()
	defer in.mu.Unlock()
	state, err := in.readState()
	if err != nil {
		return nil
	}
	result := make(map[string]Installed, len(state))
	for name, entry := range state {
		if in.usableEntry(name, entry) {
			inst := entry.Installed
			inst.Command = slices.Clone(inst.Command)
			result[name] = inst
		}
	}
	return result
}

// HasUpdate reports whether installedVersion differs from the manifest version
// for name without re-reading state.json.
func (in *Installer) HasUpdate(name, installedVersion string) bool {
	spec, known := in.packages[name]
	return known && installedVersion != "" && installedVersion != spec.version
}

// UpdateAvailable reports whether the installed version differs from the manifest.
func (in *Installer) UpdateAvailable(name string) bool {
	installed, ok := in.Installed(name)
	return ok && in.HasUpdate(name, installed.Version)
}

func (in *Installer) readState() (map[string]stateEntry, error) {
	if in.rootErr != nil {
		return nil, in.rootErr
	}
	state := make(map[string]stateEntry)
	path := filepath.Join(in.root, stateFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &state); err != nil || state == nil {
		return make(map[string]stateEntry), nil
	}
	for name, entry := range state {
		if !in.validEntry(name, entry) {
			delete(state, name)
		}
	}
	return state, nil
}

func (in *Installer) validEntry(name string, entry stateEntry) bool {
	spec, ok := in.packages[name]
	if !ok || !validComponent(entry.Version) {
		return false
	}
	dir := in.versionDir(name, entry.Version)
	cmd := entry.Command
	if spec.kind != kindNPM {
		return len(cmd) == 1 && entry.NodeVersion == "" && containsPath(dir, cmd[0])
	}
	if len(cmd) != 2+len(spec.args) || !filepath.IsAbs(cmd[0]) || !containsPath(dir, cmd[1]) || !slices.Equal(cmd[2:], spec.args) {
		return false
	}
	if entry.NodeVersion == "" {
		return !containsPath(filepath.Join(in.root, "node"), cmd[0])
	}
	return validComponent(entry.NodeVersion) && containsPath(in.versionDir("node", entry.NodeVersion), cmd[0])
}

func containsPath(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return filepath.IsAbs(path) && err == nil && rel != "." && filepath.IsLocal(rel)
}

func validComponent(name string) bool {
	return filepath.IsLocal(name) && name != "." && name == filepath.Base(name) &&
		!strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".") &&
		strings.IndexFunc(name, func(r rune) bool {
			return (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') &&
				!strings.ContainsRune("._+-", r)
		}) == -1
}

func usableCommand(command []string) bool {
	if _, err := shellenv.LookPath(nil, command[0]); err != nil {
		return false
	}
	if len(command) > 1 {
		info, err := os.Stat(command[1])
		return err == nil && info.Mode().IsRegular()
	}
	return true
}

func (in *Installer) usableEntry(name string, entry stateEntry) bool {
	command := entry.Command
	if !usableCommand(command) {
		return false
	}
	dir := in.versionDir(name, entry.Version)
	if len(command) == 1 {
		return usableManagedFile(dir, command[0])
	}
	if !usableManagedFile(dir, command[1]) {
		return false
	}
	return entry.NodeVersion == "" || usableManagedFile(in.versionDir("node", entry.NodeVersion), command[0])
}

func usableManagedFile(versionDir, path string) bool {
	for _, dir := range []string{filepath.Dir(versionDir), versionDir} {
		if exists, err := managedDir(dir); err != nil || !exists {
			return false
		}
	}
	return fsutil.CheckWithin(versionDir, path) == nil
}

func (in *Installer) versionDir(name, version string) string {
	return filepath.Join(in.root, name, version)
}

func (in *Installer) writeState(ctx context.Context, state map[string]stateEntry) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = fsutil.WriteFileAtomicChecked(filepath.Join(in.root, stateFile), data,
		fsutil.AtomicWriteOptions{Perm: 0o600, BeforeCommit: ctx.Err})
	return err
}

func (in *Installer) publish(ctx context.Context, staging string, pending pendingInstall) (Installed, error) {
	stagedEntry := filepath.Join(staging, pending.entry)
	if err := fsutil.CheckWithin(staging, stagedEntry); err != nil {
		return Installed{}, err
	}
	if !usableCommand(pending.command(staging)) {
		return Installed{}, fmt.Errorf("installation did not produce a usable %s", pending.entry)
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Installed{}, err
	}
	state, err := in.readState()
	if err != nil {
		return Installed{}, err
	}
	old := state[pending.name]
	move, err := in.moveVersion(staging, pending, state)
	if err != nil {
		return Installed{}, err
	}
	entry := stateEntry{Installed: Installed{pending.version, pending.command(move.dest)}, NodeVersion: pending.node.version}
	state[pending.name] = entry
	if err := in.writeState(ctx, state); err != nil {
		return Installed{}, errors.Join(err, in.rollbackPublication(move, old, entry))
	}
	in.removeOldVersion(state, pending.name, old.Version)
	return entry.Installed, nil
}

func (pending pendingInstall) command(dir string) []string {
	entry := filepath.Join(dir, pending.entry)
	if pending.node.path != "" {
		return append([]string{pending.node.path, entry}, pending.args...)
	}
	return []string{entry}
}

type versionMove struct {
	name, dest, previous string
}

func (in *Installer) moveVersion(staging string, pending pendingInstall, state map[string]stateEntry) (versionMove, error) {
	move := versionMove{name: pending.name, dest: in.versionDir(pending.name, pending.version)}
	if err := makeManagedDir(filepath.Dir(move.dest)); err != nil {
		return move, err
	}
	if _, err := os.Lstat(move.dest); err == nil {
		if !in.replaceableVersion(state, pending) {
			return move, fmt.Errorf("version directory %s is still referenced", move.dest)
		}
		move.previous = filepath.Join(filepath.Dir(staging), "previous")
		if err := os.Rename(move.dest, move.previous); err != nil {
			return move, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return move, err
	}
	if err := os.Rename(staging, move.dest); err != nil {
		return move, errors.Join(err, move.restore())
	}
	return move, nil
}

func (in *Installer) replaceableVersion(state map[string]stateEntry, pending pendingInstall) bool {
	name, version := pending.name, pending.version
	if !in.referenced(state, name, version) {
		return true
	}
	current := state[name]
	if current.Version != version || in.usableEntry(name, current) {
		return false
	}
	// A damaged Node can be repaired once no ongoing install is using it.
	// Persisted dependents must keep their original runtime path.
	if name == "node" {
		if in.nodeUse[version] != 0 {
			return false
		}
		newPath := pending.command(in.versionDir(name, version))[0]
		for _, entry := range state {
			if entry.NodeVersion == version && !fsutil.EqualPath(entry.Command[0], newPath) {
				return false
			}
		}
	}
	return true
}

func (in *Installer) rollbackPublication(move versionMove, old, entry stateEntry) error {
	state, err := in.readState()
	if err != nil {
		return err
	}
	// fsutil can report a sync error after publishing. Restore the prior
	// record before removing any files the new record references.
	if !sameEntry(old, entry) && sameEntry(state[move.name], entry) {
		if old.Version == "" {
			delete(state, move.name)
		} else {
			state[move.name] = old
		}
		if err := in.writeState(context.Background(), state); err != nil {
			visible, stateErr := in.readState()
			if stateErr != nil || sameEntry(visible[move.name], entry) {
				return errors.Join(err, stateErr)
			}
			return errors.Join(err, move.rollback())
		}
	}
	return move.rollback()
}

func (move versionMove) rollback() error {
	if err := os.RemoveAll(move.dest); err != nil {
		return err
	}
	return move.restore()
}

func sameEntry(a, b stateEntry) bool {
	return a.Version == b.Version && a.NodeVersion == b.NodeVersion && slices.Equal(a.Command, b.Command)
}

func (move versionMove) restore() error {
	if move.previous == "" {
		return nil
	}
	return os.Rename(move.previous, move.dest)
}

func makeManagedDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	_, err := managedDir(path)
	return err
}

func managedDir(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s is not a managed directory", path)
	}
	return true, nil
}
