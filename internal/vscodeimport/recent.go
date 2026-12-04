package vscodeimport

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
)

const workspaceStorage = "workspaceStorage"

func readRecent(ctx context.Context, s *Source, userDir, goos string) {
	if ctx.Err() != nil {
		return
	}
	dir := filepath.Join(userDir, workspaceStorage)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.addProblem(workspaceStorage, err)
		}
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if entry.IsDir() {
			readWorkspace(ctx, s, userDir, entry.Name(), goos)
		}
	}
	slices.SortFunc(s.recent, func(a, b session.RecentEntry) int {
		if c := b.Opened.Compare(a.Opened); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
}

func readWorkspace(ctx context.Context, s *Source, userDir, name, goos string) {
	record := filepath.Join(workspaceStorage, name, "workspace.json")
	var data struct {
		Folder string `json:"folder"`
	}
	if err := readJSONC(filepath.Join(userDir, record), '{', &data); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.addProblem(record, err)
			s.recentSkipped++
		}
		return
	}
	root, isRemote, ok := folderURIPath(data.Folder, goos)
	if !ok || ctx.Err() != nil {
		s.recentSkipped++
		return
	}
	if !isRemote {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.addProblem(record, err)
			}
			s.recentSkipped++
			return
		}
	}
	dir := filepath.Join(workspaceStorage, name)
	opened, err := workspaceMtime(ctx, filepath.Join(userDir, dir))
	if err != nil {
		s.addProblem(dir, err)
		s.recentSkipped++
		return
	}
	s.recordRecent(session.RecentEntry{Path: root, Opened: opened})
}

func (s *Source) recordRecent(entry session.RecentEntry) {
	i := slices.IndexFunc(s.recent, func(existing session.RecentEntry) bool {
		if remoteuri.IsSSH(existing.Path) || remoteuri.IsSSH(entry.Path) {
			return remoteuri.Equal(existing.Path, entry.Path)
		}
		return fsutil.EqualPath(existing.Path, entry.Path)
	})
	if i < 0 {
		s.recent = append(s.recent, entry)
	} else if entry.Opened.After(s.recent[i].Opened) {
		s.recent[i] = entry
	}
}

func workspaceMtime(ctx context.Context, dir string) (time.Time, error) {
	var latest, directory time.Time
	err := filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if file != dir && !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if file == dir {
			directory = info.ModTime()
		} else if info.Mode().IsRegular() && (latest.IsZero() || info.ModTime().After(latest)) {
			latest = info.ModTime()
		}
		return nil
	})
	if latest.IsZero() {
		latest = directory
	}
	return latest, err
}

// folderURIPath converts a VS Code workspace.json folder URI into either a
// local filesystem path or a canonical ssh://<authority><posix-path> URI.
func folderURIPath(raw, goos string) (folder string, isRemote bool, ok bool) {
	if sshURI, ok := vscodeRemoteSSHURI(raw); ok {
		return sshURI, true, true
	}
	local, ok := fileURIPath(raw, goos)
	return local, false, ok
}

func vscodeRemoteSSHURI(raw string) (string, bool) {
	if raw == "" || strings.ContainsAny(raw, "?#") {
		return "", false
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok || !strings.EqualFold(scheme, "vscode-remote") {
		return "", false
	}
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return "", false
	}
	rawHost := rest[:slash]
	rawPath := rest[slash:]
	unescapedHost, err := url.PathUnescape(rawHost)
	if err != nil {
		return "", false
	}
	auth, ok := remoteuri.ParseRemoteAuthority(unescapedHost)
	if !ok {
		return "", false
	}
	target, ok := remoteuri.Parse("ssh://" + auth + rawPath)
	if !ok {
		return "", false
	}
	return target.URI(), true
}

func fileURIPath(raw, goos string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.Opaque != "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !strings.HasPrefix(u.Path, "/") ||
		strings.ContainsRune(u.Path, '\x00') {
		return "", false
	}
	host := u.Host
	if strings.EqualFold(host, "localhost") {
		host = ""
	}
	if goos == "windows" {
		return windowsFilePath(host, u.Path)
	}
	if host != "" {
		return "", false
	}
	return path.Clean(u.Path), true
}

func windowsFilePath(host, file string) (string, bool) {
	if strings.ContainsAny(file, `\`) {
		return "", false
	}
	if host != "" {
		share, rest, _ := strings.Cut(file[1:], "/")
		if host == "." || host == ".." || strings.ContainsAny(host, `:\/[]`) ||
			share == "" || share == "." || share == ".." || strings.ContainsRune(file, ':') {
			return "", false
		}
		clean := path.Clean("/" + rest)
		return `\\` + host + `\` + share + strings.ReplaceAll(strings.TrimSuffix(clean, "/"), "/", `\`), true
	}
	if len(file) < 3 || file[2] != ':' || !asciiLetter(file[1]) {
		return "", false
	}
	rest := file[3:]
	if rest == "" {
		rest = "/"
	}
	if rest[0] != '/' || strings.ContainsRune(rest, ':') {
		return "", false
	}
	return file[1:3] + strings.ReplaceAll(path.Clean(rest), "/", `\`), true
}

func asciiLetter(char byte) bool {
	return ('a' <= char && char <= 'z') || ('A' <= char && char <= 'Z')
}
