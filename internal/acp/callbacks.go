package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// PermissionRequest asks the client for a decision about an agent tool call.
type PermissionRequest struct {
	SessionID string               `json:"sessionId"`
	ToolCall  UpdateToolCallUpdate `json:"toolCall"`
	Options   []PermissionOption   `json:"options"`
}

// PermissionOption is a decision the agent offers for a tool call.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// PermissionOutcome represents a cancelled request or a selected option ID.
type PermissionOutcome struct {
	Cancelled bool
	OptionID  string
}

// ReadTextFileRequest requests text from a file, optionally limited to a range of lines.
type ReadTextFileRequest struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Line      *int   `json:"line,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

// WriteTextFileRequest asks the client to replace or create a file's text.
type WriteTextFileRequest struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}

type inbound struct {
	client Client
	roots  fileRoots

	mu          sync.Mutex
	prompts     map[string]*permissionCall
	permissions map[string]map[*permissionCall]struct{}
}

type permissionCall struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func newInbound(client Client, paths []string) (*inbound, error) {
	return newInboundWithStyle(client, paths, false, fsutil.LocalStyle())
}

func newInboundWithStyle(client Client, paths []string, remote bool, style fsutil.PathStyle) (*inbound, error) {
	roots, err := newFileRootsWithStyle(paths, remote, style)
	if err != nil {
		return nil, err
	}
	return &inbound{
		client:      client,
		roots:       roots,
		prompts:     make(map[string]*permissionCall),
		permissions: make(map[string]map[*permissionCall]struct{}),
	}, nil
}

func (c *Conn) beginPrompt(ctx context.Context, sessionID string) (func(), error) {
	inbound := c.inbound
	inbound.mu.Lock()
	defer inbound.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if inbound.prompts[sessionID] != nil {
		return nil, fmt.Errorf("acp: a prompt is already pending for session %q", sessionID)
	}
	promptCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.ctx, cancel)
	inbound.prompts[sessionID] = &permissionCall{ctx: promptCtx, cancel: cancel}
	return func() {
		inbound.mu.Lock()
		defer inbound.mu.Unlock()
		if ctx.Err() != nil {
			inbound.cancelPermissions(sessionID)
		}
		delete(inbound.prompts, sessionID)
		stop()
		cancel()
	}, nil
}

// Cancel notifies the agent to stop a session's prompt and cancels its pending permissions.
// Use Cancel to stop the remote prompt when a caller no longer waits for Prompt.
func (c *Conn) Cancel(sessionID string) error {
	return c.CancelWithContext(context.Background(), sessionID)
}

// CancelWithContext cancels local permission callbacks and sends session/cancel
// without waiting past ctx for the notification write.
func (c *Conn) CancelWithContext(ctx context.Context, sessionID string) error {
	return c.cancelSession(ctx, sessionID, nil)
}

func (c *Conn) cancelSession(ctx context.Context, sessionID string, until <-chan struct{}) error {
	inbound := c.inbound
	inbound.mu.Lock()
	if prompt := inbound.prompts[sessionID]; prompt != nil {
		prompt.cancel()
	}
	inbound.cancelPermissions(sessionID)
	inbound.mu.Unlock()
	params := struct {
		SessionID string `json:"sessionId"`
	}{sessionID}
	return c.sendUntil(ctx, rpcRequest{Version: rpcVersion, Method: "session/cancel", Params: params}, until)
}

// cancelPermissions is called with i.mu held.
func (i *inbound) cancelPermissions(sessionID string) {
	for call := range i.permissions[sessionID] {
		call.cancel()
	}
}

func (i *inbound) registerPermission(ctx context.Context, sessionID string) *permissionCall {
	i.mu.Lock()
	defer i.mu.Unlock()
	if prompt := i.prompts[sessionID]; prompt != nil {
		ctx = prompt.ctx
	}
	permissionCtx, cancel := context.WithCancel(ctx)
	call := &permissionCall{ctx: permissionCtx, cancel: cancel}
	if i.permissions[sessionID] == nil {
		i.permissions[sessionID] = make(map[*permissionCall]struct{})
	}
	i.permissions[sessionID][call] = struct{}{}
	return call
}

func (i *inbound) completePermission(sessionID string, call *permissionCall) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	defer call.cancel()
	delete(i.permissions[sessionID], call)
	if len(i.permissions[sessionID]) == 0 {
		delete(i.permissions, sessionID)
	}
	return call.ctx.Err() != nil
}

func (c *Conn) dispatchRequest(method string, id, params json.RawMessage) {
	if c.textOnly && method != "session/request_permission" {
		go c.reply(id, nil, &RPCError{Code: -32601, Message: "Method not found"})
		return
	}
	switch method {
	case "session/request_permission":
		var req PermissionRequest
		if err := json.Unmarshal(params, &req); err != nil || req.SessionID == "" || req.ToolCall.ToolCallID == "" || req.Options == nil {
			go c.reply(id, nil, invalidCallbackParams("invalid permission request"))
			return
		}
		if c.textOnly {
			go c.rejectPermission(id, req.Options)
			return
		}
		call := c.inbound.registerPermission(c.ctx, req.SessionID)
		go c.requestPermission(id, req, call)
	case "fs/read_text_file":
		go c.readTextFile(id, params)
	case "fs/write_text_file":
		go c.writeTextFile(id, params)
	default:
		go c.reply(id, nil, &RPCError{Code: -32601, Message: "Method not found"})
	}
}

func (c *Conn) rejectPermission(id json.RawMessage, options []PermissionOption) {
	for _, option := range options {
		if option.Kind == "reject_once" && option.OptionID != "" &&
			!slices.ContainsFunc(options, func(other PermissionOption) bool {
				return other.OptionID == option.OptionID && other.Kind != "reject_once"
			}) {
			c.reply(id, permissionResult("selected", option.OptionID), nil)
			return
		}
	}
	c.reply(id, permissionResult("cancelled", ""), nil)
}

func (c *Conn) dispatchNotification(method string, params json.RawMessage) error {
	if method != "session/update" {
		return nil
	}
	update, err := decodeSessionNotification(params)
	if err != nil {
		// A malformed update loses that one update, not the connection.
		return nil
	}
	if c.inbound.client != nil {
		c.inbound.client.SessionUpdate(update)
	}
	return nil
}

func (c *Conn) requestPermission(id json.RawMessage, req PermissionRequest, call *permissionCall) {
	var outcome PermissionOutcome
	var callbackErr *RPCError
	if call.ctx.Err() == nil {
		if c.inbound.client == nil {
			callbackErr = callbackFailed("no ACP client is configured")
		} else {
			var err error
			outcome, err = c.inbound.client.RequestPermission(call.ctx, req)
			if err != nil {
				callbackErr = callbackFailed(err.Error())
			}
		}
	}
	cancelled := c.inbound.completePermission(req.SessionID, call)
	if cancelled || callbackErr == nil && outcome.Cancelled {
		c.reply(id, permissionResult("cancelled", ""), nil)
		return
	}
	if callbackErr == nil && !slices.ContainsFunc(req.Options, func(option PermissionOption) bool {
		return option.OptionID != "" && option.OptionID == outcome.OptionID
	}) {
		callbackErr = callbackFailed("selected permission option was not offered")
	}
	if callbackErr != nil {
		c.reply(id, nil, callbackErr)
		return
	}
	c.reply(id, permissionResult("selected", outcome.OptionID), nil)
}

func permissionResult(outcome, optionID string) any {
	type choice struct {
		Outcome  string `json:"outcome"`
		OptionID string `json:"optionId,omitempty"`
	}
	return struct {
		Outcome choice `json:"outcome"`
	}{choice{outcome, optionID}}
}

func (c *Conn) readTextFile(id, params json.RawMessage) {
	var req ReadTextFileRequest
	if err := json.Unmarshal(params, &req); err != nil || req.SessionID == "" || !validFileRange(req.Line) || !validFileRange(req.Limit) {
		c.reply(id, nil, invalidCallbackParams("invalid file read request"))
		return
	}
	path, rpcErr := c.checkFileCallback(req.Path)
	if rpcErr != nil {
		c.reply(id, nil, rpcErr)
		return
	}
	req.Path = path
	content, err := c.inbound.client.ReadTextFile(c.ctx, req)
	if err != nil {
		c.reply(id, nil, callbackFailed(err.Error()))
		return
	}
	c.reply(id, struct {
		Content string `json:"content"`
	}{content}, nil)
}

func (c *Conn) writeTextFile(id, params json.RawMessage) {
	var input struct {
		WriteTextFileRequest
		Content *string `json:"content"`
	}
	if err := json.Unmarshal(params, &input); err != nil || input.SessionID == "" || input.Content == nil {
		c.reply(id, nil, invalidCallbackParams("invalid file write request"))
		return
	}
	path, rpcErr := c.checkFileCallback(input.Path)
	if rpcErr != nil {
		c.reply(id, nil, rpcErr)
		return
	}
	req := input.WriteTextFileRequest
	req.Path = path
	req.Content = *input.Content
	if err := c.inbound.client.WriteTextFile(c.ctx, req); err != nil {
		c.reply(id, nil, callbackFailed(err.Error()))
		return
	}
	c.reply(id, struct{}{}, nil)
}

func (c *Conn) checkFileCallback(path string) (string, *RPCError) {
	resolved, err := c.inbound.roots.resolve(path)
	if err != nil {
		return "", invalidCallbackParams("path does not resolve to a file within an allowed root")
	}
	if c.inbound.client == nil {
		return "", callbackFailed("no ACP client is configured")
	}
	return resolved, nil
}

func validFileRange(value *int) bool {
	return value == nil || *value >= 0 && uint64(*value) <= math.MaxUint32
}

func invalidCallbackParams(message string) *RPCError {
	return &RPCError{Code: -32602, Message: message}
}

func callbackFailed(message string) *RPCError {
	return &RPCError{Code: -32603, Message: message}
}
