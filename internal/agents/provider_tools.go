package agents

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/llm"
)

const pathSchema = `{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string"}},"required":["path"]}`

var providerTools = []llm.ToolDefinition{
	{Name: "list_directory", Description: "List up to 256 immediate entries. Use . for the workspace root.", Parameters: json.RawMessage(pathSchema)},
	{Name: "read_file", Description: "Read a UTF-8 workspace file up to 256 KiB, including unsaved edits.", Parameters: json.RawMessage(pathSchema)},
	{Name: "write_file", Description: "Create or replace a UTF-8 file up to 256 KiB with user approval.",
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`)},
	{Name: "edit_file", Description: "Replace a unique, nonempty exact substring once with user approval.",
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string"},"old_text":{"type":"string"},"new_text":{"type":"string"}},"required":["path","old_text","new_text"]}`)},
}

var (
	errProviderArgs  = errors.New("unknown tool or invalid arguments")
	errProviderMatch = errors.New("old_text must match exactly once")
)

type providerTool struct {
	providerFile
	id, title, kind string
	old, content    string
}

func (p *providerChat) parseTool(call llm.ToolCall) (providerTool, error) {
	var args map[string]*string
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || args["path"] == nil {
		return providerTool{}, errProviderArgs
	}
	op := providerTool{title: call.Name}
	switch {
	case call.Name == "list_directory" && len(args) == 1:
		op.kind = "search"
	case call.Name == "read_file" && len(args) == 1:
		op.kind = "read"
	case call.Name == "write_file" && len(args) == 2 && args["content"] != nil:
		op.kind, op.content = "edit", *args["content"]
	case call.Name == "edit_file" && len(args) == 3 && args["old_text"] != nil && args["new_text"] != nil:
		op.kind, op.old, op.content = "edit", *args["old_text"], *args["new_text"]
	default:
		return providerTool{}, errProviderArgs
	}
	file, err := p.file(*args["path"])
	op.providerFile = file
	return op, err
}

// Tool results are data for the model. Never send raw OS or host diagnostics,
// absolute paths or credential errors back to the provider.
func providerToolError(err error) string {
	switch {
	case errors.Is(err, ErrProviderFileChanged):
		return ""
	case errors.Is(err, errProviderArgs):
		return errProviderArgs.Error()
	case errors.Is(err, errProviderMatch):
		return errProviderMatch.Error()
	case errors.Is(err, fsutil.ErrOutside):
		return "Use a relative workspace path without symlinks or parent traversal."
	case errors.Is(err, fs.ErrNotExist):
		return "File not found."
	case errors.Is(err, fsutil.ErrNotRegular):
		return "Only regular files are supported."
	case errors.Is(err, ErrProviderInvalidText):
		return "Only UTF-8 text is supported."
	case errors.Is(err, ErrProviderFileTooLarge):
		return "File exceeds 256 KiB."
	case errors.Is(err, errProviderDirectoryLimit):
		return "Directory exceeds 256 entries."
	default:
		return ""
	}
}

func (p *providerChat) tool(ctx context.Context, call llm.ToolCall) (llm.ChatMessage, error) {
	result := llm.ChatMessage{Role: "tool", ToolCallID: call.ID}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	op, err := p.parseTool(call)
	op.id = rand.Text() // Provider call IDs may be reused in later turns.
	start := acp.UpdateToolCall{ToolCallID: op.id, Title: op.title, Name: op.title, Kind: op.kind, Status: "in_progress"}
	if err == nil {
		start.Locations = []acp.ToolCallLocation{{Path: op.path}}
	}
	p.update(start)
	if err == nil {
		result.Text, err = op.execute(ctx)
	}
	status := "completed"
	switch {
	case errors.Is(err, ErrProviderPermissionDenied), errors.Is(err, context.Canceled):
		status = "cancelled"
	case err != nil:
		status = "failed"
	}
	p.update(acp.UpdateToolCallUpdate{ToolCallID: start.ToolCallID, Status: &status})
	if err != nil {
		result.Text = providerToolError(err)
		if result.Text == "" {
			return result, err
		}
		result.Text = "Error: " + result.Text
		result.IsError = true
	}
	return result, ctx.Err()
}

func (op providerTool) execute(ctx context.Context) (string, error) {
	switch op.title {
	case "list_directory":
		return op.list()
	case "read_file":
		return op.read(ctx)
	case "write_file", "edit_file":
		return op.write(ctx)
	default:
		return "", errProviderArgs
	}
}

func (op providerTool) replacement(before providerSnapshot) (string, error) {
	if op.title == "write_file" {
		return op.content, checkProviderText(op.content)
	}
	if !before.exists() {
		return "", fs.ErrNotExist
	}
	start := strings.Index(before.text, op.old)
	if op.old == "" || start < 0 || strings.Contains(before.text[start+1:], op.old) {
		return "", errProviderMatch
	}
	content := before.text[:start] + op.content + before.text[start+len(op.old):]
	return content, checkProviderText(content)
}

func (op providerTool) write(ctx context.Context) (string, error) {
	before, err := op.snapshot(ctx)
	if err != nil {
		return "", err
	}
	content, err := op.replacement(before)
	if err != nil {
		return "", err
	}
	if before.exists() && before.text == content {
		return "Already up to date.", nil
	}
	if err := op.approve(ctx, before, content); err != nil {
		return "", err
	}
	if err := op.apply(ctx, before, content); err != nil {
		return "", err
	}
	op.service.emit(EventFileWritten{Chat: op.chat.id, Path: op.path})
	if before.open {
		return "Changed the open editor buffer. Not saved to disk.", nil
	}
	return "Saved.", nil
}

func (op providerTool) approve(ctx context.Context, before providerSnapshot, content string) error {
	diff := acp.ToolCallContent{Type: "diff", Path: op.path, NewText: content}
	if before.exists() {
		diff.OldText = &before.text
	}
	items := []acp.ToolCallContent{diff}
	request := acp.PermissionRequest{
		ToolCall: acp.UpdateToolCallUpdate{ToolCallID: op.id, Title: &op.title, Kind: &op.kind, Content: &items},
		Options: []acp.PermissionOption{
			{Kind: "allow_once", OptionID: "allow_once"},
			{Kind: "reject_once", OptionID: "reject_once"},
		},
	}
	outcome := op.service.askPermission(ctx, op.chat, request)
	if err := ctx.Err(); err != nil {
		return err
	}
	if outcome.Cancelled || outcome.OptionID != "allow_once" {
		return ErrProviderPermissionDenied
	}
	return nil
}
