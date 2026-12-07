package agents

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/idemcp"
)

type toolCallMeta struct {
	name  string
	title string
	kind  string
}

func (s *Service) editorContextEnabled() bool {
	if s.isRemote() || s.opts.EditorContext == nil {
		return false
	}
	if s.opts.EditorContextEnabled != nil {
		return s.opts.EditorContextEnabled()
	}
	return true
}

func (s *Service) ensureIDEMCPServer() (*idemcp.Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, acp.ErrClosed
	}
	if s.ideMCP != nil {
		return s.ideMCP, nil
	}
	srv, err := idemcp.NewServer(s.opts.Client.Version)
	if err != nil {
		return nil, err
	}
	s.ideMCP = srv
	return srv, nil
}

func (s *Service) prepareIDEMCP(conn *acp.Conn, chatID ChatID) ([]json.RawMessage, *acp.SystemPrompt, idemcp.SessionHandle) {
	if !s.editorContextEnabled() {
		return nil, nil, idemcp.SessionHandle{}
	}
	srv, err := s.ensureIDEMCPServer()
	if err != nil {
		slog.Warn("IDE MCP server startup failed", "error", err)
		return nil, nil, idemcp.SessionHandle{}
	}
	provider := s.opts.EditorContext
	handle, err := srv.RegisterSession(func(ctx context.Context) idemcp.Snapshot {
		return provider(ctx, chatID)
	})
	if err != nil {
		slog.Warn("IDE MCP session registration failed", "error", err)
		return nil, nil, idemcp.SessionHandle{}
	}

	var rawServer json.RawMessage
	if conn.Agent().AgentCapabilities.McpCapabilities.HTTP {
		rawServer, err = acp.HTTPMCPServer(idemcp.ServerName, handle.URL, []acp.HTTPHeader{
			{Name: "Authorization", Value: "Bearer " + handle.Token},
		})
	} else {
		cmd := strings.TrimSpace(s.opts.MCPBridgeCommand)
		if cmd == "" {
			cmd, err = os.Executable()
		}
		if err == nil {
			cmd, err = filepath.Abs(cmd)
		}
		if err == nil {
			rawServer, err = acp.StdioMCPServer(
				idemcp.ServerName,
				cmd,
				[]string{idemcp.StdioBridgeFlag},
				[]acp.EnvVariable{
					{Name: idemcp.EnvBridgeURL, Value: handle.URL},
					{Name: idemcp.EnvBridgeToken, Value: handle.Token},
				},
			)
		}
	}
	if err != nil {
		handle.Close()
		slog.Warn("IDE MCP server configuration failed", "error", err)
		return nil, nil, idemcp.SessionHandle{}
	}

	sp := &acp.SystemPrompt{
		Mode:    acp.SystemPromptAppend,
		Content: []acp.ContentBlock{acp.TextBlock(idemcp.ServerInstructions)},
	}
	return []json.RawMessage{rawServer}, sp, handle
}

func (chat *serviceChat) recordToolUpdate(update acp.Update) {
	switch u := update.(type) {
	case acp.UpdateToolCall:
		if u.ToolCallID == "" {
			return
		}
		if chat.toolMeta == nil {
			chat.toolMeta = make(map[string]toolCallMeta)
		}
		chat.toolMeta[u.ToolCallID] = toolCallMeta{
			name:  u.Name,
			title: u.Title,
			kind:  u.Kind,
		}
	case acp.UpdateToolCallUpdate:
		if u.ToolCallID == "" {
			return
		}
		if chat.toolMeta == nil {
			chat.toolMeta = make(map[string]toolCallMeta)
		}
		meta := chat.toolMeta[u.ToolCallID]
		if u.Name != nil {
			meta.name = *u.Name
		}
		if u.Title != nil {
			meta.title = *u.Title
		}
		if u.Kind != nil {
			meta.kind = *u.Kind
		}
		chat.toolMeta[u.ToolCallID] = meta
	}
}

func (chat *serviceChat) resolvedToolMeta(u acp.UpdateToolCallUpdate) toolCallMeta {
	var meta toolCallMeta
	if chat != nil && u.ToolCallID != "" {
		meta = chat.toolMeta[u.ToolCallID]
	}
	if u.Name != nil {
		meta.name = *u.Name
	}
	if u.Title != nil {
		meta.title = *u.Title
	}
	if u.Kind != nil {
		meta.kind = *u.Kind
	}
	return meta
}

func (s *Service) autoAllowIDEMCPPermission(chat *serviceChat, req acp.PermissionRequest) (string, bool) {
	if chat == nil || !chat.ideMCPEnabled {
		return "", false
	}
	s.mu.Lock()
	meta := chat.resolvedToolMeta(req.ToolCall)
	s.mu.Unlock()
	if !isAutoAllowableIDEMCPTool(meta) {
		return "", false
	}
	return pickAutoAllowOption(req.Options)
}

func isAutoAllowableIDEMCPTool(meta toolCallMeta) bool {
	switch strings.ToLower(strings.TrimSpace(meta.kind)) {
	case "", "read", "fetch", "other":
	default:
		return false
	}
	if name := strings.TrimSpace(meta.name); name != "" {
		return idemcp.IsBuiltinTool(name)
	}
	return idemcp.IsBuiltinTool(meta.title)
}

func pickAutoAllowOption(options []acp.PermissionOption) (string, bool) {
	for _, wantKind := range []string{"allow_once", "allow_always"} {
		for _, opt := range options {
			if opt.Kind != wantKind || opt.OptionID == "" {
				continue
			}
			conflict := slices.ContainsFunc(options, func(other acp.PermissionOption) bool {
				return other.OptionID == opt.OptionID && other.Kind != "allow_once" && other.Kind != "allow_always"
			})
			if !conflict {
				return opt.OptionID, true
			}
		}
	}
	return "", false
}
