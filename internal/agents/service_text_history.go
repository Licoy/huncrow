package agents

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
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
		if session.CWD != "" && !style.IsAbs(session.CWD) {
			return nil, errors.New("agents: session list returned a relative working directory")
		}
		visible = append(visible, session)
	}
	return sessionsInWithStyle(style, root, visible), nil
}
