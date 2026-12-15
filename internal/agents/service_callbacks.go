package agents

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
)

type servicePermission struct {
	ctx     context.Context
	chat    *serviceChat
	outcome chan acp.PermissionOutcome
}

// RespondPermission resolves a pending request. A stale ID has no effect.
func (s *Service) RespondPermission(id PermissionID, outcome acp.PermissionOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.permissions[id]
	if p != nil && !s.closed && p.ctx.Err() == nil && p.chat.ctx.Err() == nil {
		delete(s.permissions, id)
		p.outcome <- outcome
	}
}

func (c *serviceConn) RequestPermission(ctx context.Context, req acp.PermissionRequest) (acp.PermissionOutcome, error) {
	cancelled := acp.PermissionOutcome{Cancelled: true}
	chat, err := c.beginCallback(req.SessionID)
	if err != nil {
		return cancelled, err
	}
	s := c.service
	defer s.callbacks.Done()
	if ctx.Err() != nil || chat.ctx.Err() != nil {
		return cancelled, nil
	}
	if optID, ok := s.autoAllowIDEMCPPermission(chat, req); ok {
		return acp.PermissionOutcome{OptionID: optID}, nil
	}
	return s.askPermission(ctx, chat, req), nil
}

func (s *Service) askPermission(ctx context.Context, chat *serviceChat, req acp.PermissionRequest) acp.PermissionOutcome {
	cancelled := acp.PermissionOutcome{Cancelled: true}
	if s.opts.Host == nil {
		return cancelled
	}
	id := PermissionID(rand.Text())
	p := &servicePermission{ctx: ctx, chat: chat, outcome: make(chan acp.PermissionOutcome, 1)}
	s.mu.Lock()
	if s.closed || ctx.Err() != nil || chat.ctx.Err() != nil {
		s.mu.Unlock()
		return cancelled
	}
	s.permissions[id] = p
	s.mu.Unlock()
	defer s.finishPermission(id)

	// The caller validates the outcome against the original options.
	req.Options = slices.Clone(req.Options)
	s.emit(EventPermission{Chat: chat.id, ID: id, Request: req})
	select {
	case <-ctx.Done():
	case <-chat.ctx.Done():
	case outcome := <-p.outcome:
		if ctx.Err() == nil && chat.ctx.Err() == nil {
			return outcome
		}
	}
	return cancelled
}

func (s *Service) finishPermission(id PermissionID) {
	s.mu.Lock()
	delete(s.permissions, id)
	s.mu.Unlock()
	s.emit(EventPermissionDone{ID: id})
}

func (c *serviceConn) beginCallback(sessionID string) (*serviceChat, error) {
	s := c.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || c.ctx.Err() != nil {
		return nil, acp.ErrClosed
	}
	chat := c.routes[sessionID]
	if chat == nil {
		return nil, fmt.Errorf("%w: ACP session %q", ErrChatNotFound, sessionID)
	}
	s.callbacks.Add(1)
	return chat, nil
}

func (c *serviceConn) ReadTextFile(ctx context.Context, req acp.ReadTextFileRequest) (string, error) {
	chat, err := c.beginCallback(req.SessionID)
	if err != nil {
		return "", err
	}
	defer c.service.callbacks.Done()
	if err := errors.Join(ctx.Err(), chat.ctx.Err()); err != nil {
		return "", err
	}
	if req.Line != nil && *req.Line == 0 {
		return "", errors.New("agents: file line numbers start at 1")
	}
	if c.service.isRemote() {
		cleaned, err := c.remoteFilePath(req.Path)
		if err != nil {
			return "", err
		}
		if host := c.service.opts.Host; host != nil {
			if text, ok := host.OpenDocument(cleaned); ok {
				return fileLines(text, req.Line, req.Limit), nil
			}
		}
		if c.service.opts.RemoteFS == nil {
			return "", errors.New("agents: remote filesystem is unavailable")
		}
		text, err := c.service.opts.RemoteFS.ReadTextFile(ctx, cleaned)
		if err != nil {
			return "", err
		}
		return fileLines(text, req.Line, req.Limit), nil
	}
	root, name, err := c.fileRoot(req.Path)
	if err != nil {
		return "", err
	}
	if host := c.service.opts.Host; host != nil {
		if text, ok := host.OpenDocument(req.Path); ok {
			return fileLines(text, req.Line, req.Limit), nil
		}
	}
	file, _, err := fsutil.OpenRegular(root, name)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(file)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	return fileLines(string(data), req.Line, req.Limit), nil
}

func (c *serviceConn) WriteTextFile(ctx context.Context, req acp.WriteTextFileRequest) error {
	chat, err := c.beginCallback(req.SessionID)
	if err != nil {
		return err
	}
	s := c.service
	defer s.callbacks.Done()
	ctx, end := chat.requestContext(ctx)
	defer end()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.applyWrite(ctx, req); err != nil {
		return err
	}
	s.emit(EventFileWritten{Chat: chat.id, Path: req.Path})
	return nil
}

func (c *serviceConn) applyWrite(ctx context.Context, req acp.WriteTextFileRequest) error {
	if c.service.isRemote() {
		cleaned, err := c.remoteFilePath(req.Path)
		if err != nil {
			return err
		}
		if host := c.service.opts.Host; host != nil {
			handled, err := host.ApplyToOpenDocument(cleaned, req.Content)
			if handled || err != nil {
				return err
			}
		}
		if c.service.opts.RemoteFS == nil {
			return errors.New("agents: remote filesystem is unavailable")
		}
		return c.service.opts.RemoteFS.WriteTextFile(ctx, cleaned, req.Content)
	}
	root, name, err := c.fileRoot(req.Path)
	if err != nil {
		return err
	}
	if host := c.service.opts.Host; host != nil {
		handled, err := host.ApplyToOpenDocument(req.Path, req.Content)
		if handled || err != nil {
			return err
		}
	}
	return writeTextFile(ctx, root, name, req.Content)
}

func (c *serviceConn) remoteFilePath(p string) (string, error) {
	style := c.service.pathStyle()
	if !style.IsAbs(p) || strings.IndexByte(p, 0) >= 0 {
		return "", fmt.Errorf("%w: %q", fsutil.ErrOutside, p)
	}
	cleaned := style.Clean(p)
	for _, root := range c.remoteRoots {
		if style.Within(root, cleaned) {
			return cleaned, nil
		}
	}
	return "", fmt.Errorf("%w: %q", fsutil.ErrOutside, p)
}

func (c *serviceConn) openRoots(paths []string) error {
	for _, path := range paths {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("agents: resolve workspace root %q: %w", path, err)
		}
		root, err := os.OpenRoot(resolved)
		if err != nil {
			return fmt.Errorf("agents: open workspace root %q: %w", path, err)
		}
		c.roots = append(c.roots, root)
	}
	return nil
}

func (c *serviceConn) closeRoots() (err error) {
	for _, root := range c.roots {
		err = errors.Join(err, root.Close())
	}
	return err
}

func (c *serviceConn) fileRoot(path string) (*os.Root, string, error) {
	for _, root := range c.roots {
		if path == root.Name() {
			return root, ".", nil
		}
		// Match ACP's canonical paths exactly, including on case-sensitive
		// Windows directories whose names differ only in case.
		prefix := strings.TrimSuffix(root.Name(), string(filepath.Separator)) + string(filepath.Separator)
		if name, ok := strings.CutPrefix(path, prefix); ok && filepath.IsLocal(name) {
			return root, name, nil
		}
	}
	return nil, "", fmt.Errorf("%w: %q", fsutil.ErrOutside, path)
}

func fileLines(text string, line, limit *int) string {
	if line != nil {
		for skipped := 1; skipped < *line; skipped++ {
			_, rest, found := strings.Cut(text, "\n")
			if !found {
				return ""
			}
			text = rest
		}
	}
	if limit == nil {
		return text
	}
	end := 0
	for read := 0; read < *limit; read++ {
		newline := strings.IndexByte(text[end:], '\n')
		if newline < 0 {
			return text
		}
		end += newline + 1
	}
	return text[:end]
}

func writeTextFile(ctx context.Context, root *os.Root, name, content string) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	parent := filepath.Dir(name)
	if err := root.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	dir, err := root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	_, err = fsutil.WriteRootAtomic(dir, filepath.Base(name), []byte(content), fsutil.AtomicWriteOptions{
		Perm: 0o644, BeforeCommit: ctx.Err,
	})
	return err
}
