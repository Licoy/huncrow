package appupdate

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxScoopMetadataSize = 1 << 20

type scoopInstallMetadata struct {
	Architecture string `json:"architecture"`
	Bucket       string `json:"bucket"`
	URL          string `json:"url"`
}

type scoopManifestMetadata struct {
	Version string `json:"version"`
}

// IsScoopManagedExecutable reports whether exePath is located in a
// Scoop-managed application directory, checking both the executable's directory
// and its resolved symlink target when different.
//
// IsScoopManagedExecutable is safe for concurrent use.
func IsScoopManagedExecutable(exePath string) bool {
	if strings.TrimSpace(exePath) == "" {
		return false
	}
	dir := filepath.Dir(exePath)
	if IsScoopManagedDir(dir) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(exePath)
	if err != nil {
		return false
	}
	resolvedDir := filepath.Dir(resolved)
	if resolvedDir == dir {
		return false
	}
	return IsScoopManagedDir(resolvedDir)
}

// IsScoopManagedDir reports whether dir contains Scoop's per-version metadata
// files (scoop-install.json or install.json paired with scoop-manifest.json or
// manifest.json).
//
// IsScoopManagedDir is safe for concurrent use.
func IsScoopManagedDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	return hasScoopInstallMetadata(dir) && hasScoopManifestMetadata(dir)
}

func hasScoopInstallMetadata(dir string) bool {
	for _, name := range []string{"scoop-install.json", "install.json"} {
		var meta scoopInstallMetadata
		if !readBoundedJSON(filepath.Join(dir, name), &meta) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(meta.Architecture)) {
		case "64bit", "32bit", "arm64":
		default:
			continue
		}
		if strings.TrimSpace(meta.Bucket) != "" || strings.TrimSpace(meta.URL) != "" {
			return true
		}
	}
	return false
}

func hasScoopManifestMetadata(dir string) bool {
	for _, name := range []string{"scoop-manifest.json", "manifest.json"} {
		var meta scoopManifestMetadata
		if !readBoundedJSON(filepath.Join(dir, name), &meta) {
			continue
		}
		if strings.TrimSpace(meta.Version) != "" {
			return true
		}
	}
	return false
}

func readBoundedJSON(path string, dst any) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxScoopMetadataSize+1))
	if err != nil || len(data) == 0 || len(data) > maxScoopMetadataSize {
		return false
	}
	return json.Unmarshal(data, dst) == nil
}
