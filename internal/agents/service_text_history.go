package agents

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
)

// Windows have separate services, but share the agent's session history.
var privateRegistrations = struct {
	sync.Mutex
	pending map[string][]chan struct{}
}{pending: make(map[string][]chan struct{})}

func beginPrivateRegistration(agentID string) func() {
	done := make(chan struct{})
	privateRegistrations.Lock()
	privateRegistrations.pending[agentID] = append(privateRegistrations.pending[agentID], done)
	privateRegistrations.Unlock()
	return func() {
		privateRegistrations.Lock()
		defer privateRegistrations.Unlock()
		remaining := slices.DeleteFunc(privateRegistrations.pending[agentID], func(ch chan struct{}) bool { return ch == done })
		if len(remaining) == 0 {
			delete(privateRegistrations.pending, agentID)
		} else {
			privateRegistrations.pending[agentID] = remaining
		}
		close(done)
	}
}

func waitPrivateRegistrations(ctx context.Context, agentID string) error {
	privateRegistrations.Lock()
	pending := slices.Clone(privateRegistrations.pending[agentID])
	privateRegistrations.Unlock()
	for _, done := range pending {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (s *Service) newPrivateSession(ctx context.Context, p *textProcess) (acp.SessionState, error) {
	if err := context.Cause(ctx); err != nil {
		return acp.SessionState{}, err
	}
	if err := os.MkdirAll(s.opts.PrivateSessionDir, 0o700); err != nil {
		return acp.SessionState{}, fmt.Errorf("agents: prepare private session directory: %w", err)
	}
	finish := beginPrivateRegistration(p.agentID)
	defer finish()
	// A cancelled caller can still have created a session. Keep the request
	// alive briefly so a late session ID can be recorded before listing resumes.
	creation, cancel := context.WithCancel(p.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(textGrace)
		defer timer.Stop()
		select {
		case <-creation.Done():
		case <-timer.C:
			p.cancel()
		}
	})
	defer stop()
	state, err := p.conn.NewSession(creation, acp.NewSessionRequest{CWD: p.dir})
	if err != nil {
		return acp.SessionState{}, err
	}
	marker := s.privateSessionPath(p.agentID, state.SessionID)
	if err := writePrivateSessionMarker(marker); err != nil {
		p.cancel()
		return acp.SessionState{}, fmt.Errorf("agents: mark private session: %w", err)
	}
	return state, nil
}

func (s *Service) privateSessionPath(agentID, sessionID string) string {
	key := binary.AppendUvarint(nil, uint64(len(agentID)))
	key = append(key, agentID...)
	key = append(key, sessionID...)
	sum := sha256.Sum256(key)
	return filepath.Join(s.opts.PrivateSessionDir, hex.EncodeToString(sum[:]))
}

func writePrivateSessionMarker(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		marked, statErr := privateSessionMarked(path)
		if statErr != nil || marked {
			return statErr
		}
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func privateSessionMarked(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != 0 {
		return false, errors.New("agents: invalid private session marker")
	}
	return true, nil
}

func (s *Service) visibleSessions(ctx context.Context, agentID, root string, sessions []acp.SessionSummary) ([]acp.SessionSummary, error) {
	if s.opts.PrivateSessionDir != "" {
		// List RPCs can overlap session creation. Wait only before checking the
		// markers so any new session already visible in the pages is registered.
		if err := waitPrivateRegistrations(ctx, agentID); err != nil {
			return nil, err
		}
	}
	style := s.pathStyle()
	var visible []acp.SessionSummary
	for _, session := range sessions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if s.opts.PrivateSessionDir != "" {
			marked, err := privateSessionMarked(s.privateSessionPath(agentID, session.SessionID))
			if err != nil {
				return nil, fmt.Errorf("agents: read private session marker: %w", err)
			}
			if marked {
				continue
			}
		}
		if session.CWD != "" {
			cwd, ok := normalizeSessionCWD(session.CWD, style, runtime.GOOS)
			if !ok {
				slog.Warn("ignore ACP session with non-absolute cwd", "agent", agentID, "session", session.SessionID, "cwd", session.CWD)
				continue
			}
			session.CWD = cwd
		}
		visible = append(visible, session)
	}
	return sessionsInWithStyle(style, root, visible), nil
}

// normalizeSessionCWD normalizes well-known non-canonical absolute working
// directories reported by ACP agents (such as file:// URIs or Windows drive
// paths carrying a leading slash like "/C:/...") and checks that the result is
// absolute under style and goos.
func normalizeSessionCWD(raw string, style fsutil.PathStyle, goos string) (string, bool) {
	if raw == "" || strings.IndexByte(raw, 0) >= 0 {
		return "", false
	}
	windows := !style.IsPOSIX() && goos == "windows"
	if scheme, _, hasScheme := strings.Cut(raw, "://"); hasScheme && strings.EqualFold(scheme, "file") {
		return parseSessionFileURI(raw, windows)
	}
	if windows {
		if normalized, ok := stripLeadingSlashWindowsDrive(raw); ok {
			return normalized, true
		}
		if !isWindowsAbs(raw) {
			return "", false
		}
		return raw, true
	}
	if !strings.HasPrefix(raw, "/") {
		return "", false
	}
	return raw, true
}

func stripLeadingSlashWindowsDrive(raw string) (string, bool) {
	if len(raw) < 3 || !isWindowsSep(raw[0]) || !isASCIILetter(raw[1]) || raw[2] != ':' {
		return "", false
	}
	rest := raw[3:]
	if rest == "" {
		return raw[1:3] + `\`, true
	}
	if !isWindowsSep(rest[0]) {
		return "", false
	}
	cleaned := path.Clean(strings.ReplaceAll(rest, `\`, "/"))
	return raw[1:3] + strings.ReplaceAll(cleaned, "/", `\`), true
}

func parseSessionFileURI(raw string, windows bool) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "file") || u.Opaque != "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !strings.HasPrefix(u.Path, "/") ||
		strings.ContainsRune(u.Path, 0) {
		return "", false
	}
	host := u.Host
	if strings.EqualFold(host, "localhost") {
		host = ""
	}
	if windows {
		return windowsFileURIPath(host, u.Path)
	}
	if host != "" {
		return "", false
	}
	return path.Clean(u.Path), true
}

func windowsFileURIPath(host, file string) (string, bool) {
	if strings.ContainsRune(file, '\\') {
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
	if len(file) < 3 || !isASCIILetter(file[1]) || file[2] != ':' {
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

func isWindowsAbs(p string) bool {
	if len(p) >= 3 && isASCIILetter(p[0]) && p[1] == ':' && isWindowsSep(p[2]) {
		return true
	}
	if len(p) < 2 || !isWindowsSep(p[0]) || !isWindowsSep(p[1]) {
		return false
	}
	// Extended/device paths such as \\?\C:\... or \\.\...
	if len(p) >= 4 && (p[2] == '?' || p[2] == '.') && isWindowsSep(p[3]) {
		return len(p) > 4
	}
	// UNC path: \\host\share[...], requiring non-empty host and share.
	rest := p[2:]
	sep := strings.IndexAny(rest, `\/`)
	if sep <= 0 {
		return false
	}
	afterHost := rest[sep+1:]
	if afterHost == "" || isWindowsSep(afterHost[0]) {
		return false
	}
	return true
}

func isWindowsSep(c byte) bool {
	return c == '/' || c == '\\'
}

func isASCIILetter(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}
