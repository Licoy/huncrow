package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/remoteuri"
)

type trustRecord struct {
	Version int
	Scope   gitx.WorkspaceIdentity
}

type remoteTrustRecord struct {
	Version   int                    `json:"version"`
	Root      string                 `json:"root"`
	Authority string                 `json:"authority"`
	Scope     gitx.WorkspaceIdentity `json:"scope"`
}

// LoadWorkspaceTrust recognizes only explicit approvals covering the current
// scope, which it returns.
func LoadWorkspaceTrust(dir, root string) (gitx.WorkspaceIdentity, bool, error) {
	id, err := gitx.InspectWorkspace(root)
	if err != nil || dir == "" {
		return id, false, err
	}
	path, err := trustPath(dir, id.Workspace.Path)
	if err != nil {
		return id, false, err
	}
	data, found, err := readTrustRecordBytes(path)
	if err != nil || !found {
		return id, false, err
	}
	var record trustRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return id, false, err
	}
	return id, record.Version == 1 && record.Scope.Covers(id), nil
}

// SaveWorkspaceTrust records an explicit decision for the validated scope.
func SaveWorkspaceTrust(dir string, id gitx.WorkspaceIdentity) error {
	path, err := trustPath(dir, id.Workspace.Path)
	if err != nil {
		return err
	}
	if err := id.Validate(); err != nil {
		return err
	}
	return writeJSON(path, trustRecord{Version: 1, Scope: id})
}

// LoadRemoteWorkspaceTrust checks whether remoteRootURI (ssh://<authority><posix-path>)
// and its observed remote WorkspaceIdentity have been explicitly trusted.
// It never calls local gitx.InspectWorkspace.
func LoadRemoteWorkspaceTrust(dir, remoteRootURI string, current gitx.WorkspaceIdentity) (bool, error) {
	target, ok := remoteuri.Parse(remoteRootURI)
	if !ok {
		return false, fmt.Errorf("session: invalid SSH workspace URI %q", remoteRootURI)
	}
	if dir == "" {
		return false, nil
	}
	path, err := trustPath(dir, target.URI())
	if err != nil {
		return false, err
	}
	data, found, err := readTrustRecordBytes(path)
	if err != nil || !found {
		return false, err
	}
	var record remoteTrustRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return false, err
	}
	if current.Workspace.Path == "" {
		return false, nil
	}
	return record.Version == 1 &&
		record.Root == target.URI() &&
		record.Authority == target.Authority &&
		record.Scope.Covers(current), nil
}

// SaveRemoteWorkspaceTrust records an explicit trust decision for a remote
// workspace URI (ssh://<authority><posix-path>) and its observed remote
// WorkspaceIdentity without invoking local gitx.InspectWorkspace.
func SaveRemoteWorkspaceTrust(dir, remoteRootURI string, id gitx.WorkspaceIdentity) error {
	target, ok := remoteuri.Parse(remoteRootURI)
	if !ok {
		return fmt.Errorf("session: invalid SSH workspace URI %q", remoteRootURI)
	}
	if id.Workspace.Path == "" || !fsutil.POSIXStyle().IsAbs(id.Workspace.Path) {
		return fmt.Errorf("session: invalid remote workspace identity path %q", id.Workspace.Path)
	}
	path, err := trustPath(dir, target.URI())
	if err != nil {
		return err
	}
	return writeJSON(path, remoteTrustRecord{
		Version:   1,
		Root:      target.URI(),
		Authority: target.Authority,
		Scope:     id,
	})
}

// RevokeWorkspaceTrust clears approval even if the Git directories changed.
// Both absolute local paths and canonical ssh:// URIs are accepted.
func RevokeWorkspaceTrust(dir, root string) error {
	path, err := trustPath(dir, root)
	if err != nil {
		return err
	}
	return removeFile(path)
}

func readTrustRecordBytes(path string) ([]byte, bool, error) {
	files, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer files.Close()
	info, err := files.Lstat(filepath.Base(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		return nil, false, fmt.Errorf("session: invalid workspace trust record")
	}
	file, opened, err := fsutil.OpenRegular(files, filepath.Base(path))
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	const maxTrustRecord = 128 << 10
	if !os.SameFile(info, opened) || opened.Size() > maxTrustRecord {
		return nil, false, fmt.Errorf("session: invalid workspace trust record")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxTrustRecord+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxTrustRecord {
		return nil, false, fmt.Errorf("session: workspace trust record is too large")
	}
	return data, true, nil
}

func trustPath(dir, root string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("session: private workspace trust storage unavailable")
	}
	if target, ok := remoteuri.Parse(root); ok {
		path, err := stateFilePath(dir, target.URI(), runtime.GOOS)
		return filepath.Join(dir, "trust", filepath.Base(path)), err
	}
	if strings.HasPrefix(strings.ToLower(root), "ssh://") || !filepath.IsAbs(root) {
		return "", fmt.Errorf("session: private workspace trust storage unavailable")
	}
	path, err := stateFilePath(dir, root, runtime.GOOS)
	return filepath.Join(dir, "trust", filepath.Base(path)), err
}
