package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// ChatRequest contains the complete history for one turn. Keep it immutable during Chat.
type ChatRequest struct {
	System   string
	Messages []ChatMessage
	Tools    []ToolDefinition
}

// ChatMessage is an immutable user, assistant or tool message. Append assistant
// replies intact so the next request can replay protocol-specific output items.
type ChatMessage struct {
	Role       string
	Text       string
	ToolCalls  []ToolCall
	ToolCallID string
	IsError    bool

	output    []json.RawMessage // Responses items, including encrypted reasoning.
	blocks    []claudeBlock     // Anthropic block order and thinking signatures.
	reasoning string            // Chat Completions reasoning_content.
}

// ToolDefinition describes a function and its immutable JSON Schema.
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ToolCall is a value containing the complete JSON arguments for one function.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// SizeBytes estimates the retained payload, including protocol-specific history.
func (m ChatMessage) SizeBytes() int {
	size := len(m.Role) + len(m.Text) + len(m.ToolCallID) + len(m.reasoning)
	for _, call := range m.ToolCalls {
		size += len(call.ID) + len(call.Name) + len(call.Arguments)
	}
	for _, item := range m.output {
		size += len(item)
	}
	for _, block := range m.blocks {
		size += len(block.Text) + len(block.Input) + len(block.ID) + len(block.Name)
		size += len(block.Type) + len(block.Signature) + len(block.Data)
		if block.Thinking != nil {
			size += len(*block.Thinking)
		}
	}
	return size
}

// Chat runs one turn. onText, when non-nil, receives only new visible text,
// synchronously. Tool calls are returned only after a complete successful turn.
func (c *Client) Chat(ctx context.Context, req ChatRequest, onText func(string)) (ChatMessage, error) {
	if err := ctx.Err(); err != nil {
		return ChatMessage{}, err
	}
	path, data, err := c.conversationPayload(req)
	if err != nil {
		return ChatMessage{}, err
	}
	reply := chatReply{onText: onText, limit: c.MaxOutputBytes}
	if reply.limit == 0 {
		reply.limit = DefaultMaxOutputBytes
	}
	err = c.request(ctx, http.MethodPost, path, nil, data, func(body *bufio.Reader) error {
		var event protocolEvent
		switch c.format() {
		case FormatChat:
			event = (&completionStream{reply: &reply}).event
		case FormatResponses:
			event = (&responseStream{reply: &reply}).event
		case FormatAnthropic:
			event = (&claudeStream{reply: &reply}).event
		default:
			return ErrProtocol
		}
		return readProtocol(body, event)
	})
	if err != nil {
		return ChatMessage{}, err
	}
	if strings.TrimSpace(reply.text.String()) == "" && len(reply.message.ToolCalls) == 0 {
		return ChatMessage{}, ErrEmptyText
	}
	reply.message.Role, reply.message.Text = "assistant", reply.text.String()
	return reply.message, nil
}

type chatReply struct {
	message ChatMessage
	limit   int
	onText  func(string)
	text    strings.Builder
	ids     map[string]bool
}

func (r *chatReply) addText(delta string) error {
	if len(delta) > r.limit {
		return ErrTextTooLarge
	}
	r.limit -= len(delta)
	r.text.WriteString(delta)
	if delta != "" && r.onText != nil {
		r.onText(delta)
	}
	return nil
}

func (r *chatReply) addCall(call ToolCall) error {
	if len(call.Arguments) > r.limit {
		return ErrTextTooLarge
	}
	if !call.valid() || r.ids[call.ID] {
		return ErrProtocol
	}
	if r.ids == nil {
		r.ids = make(map[string]bool)
	}
	r.ids[call.ID] = true
	r.limit -= len(call.Arguments)
	r.message.ToolCalls = append(r.message.ToolCalls, call)
	return nil
}

func (call ToolCall) valid() bool {
	return strings.TrimSpace(call.ID) != "" && strings.TrimSpace(call.Name) != "" && jsonObject(call.Arguments)
}

func jsonObject(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), "{") && json.Valid([]byte(raw))
}
