package llm

import (
	"encoding/json"
	"strings"
)

func (c *Client) conversationPayload(req ChatRequest) (string, []byte, error) {
	if strings.TrimSpace(c.Model) == "" {
		return "", nil, ErrModelRequired
	}
	if c.MaxTokens < 0 || c.MaxOutputBytes < 0 || !validHistory(req.Messages) {
		return "", nil, ErrProtocol
	}
	var path string
	var body map[string]any
	options := TextRequest{System: req.System}
	switch c.format() {
	case FormatChat:
		path, body = "chat/completions", c.chatPayload(options, c.MaxTokens)
		body["messages"] = completionMessages(req)
	case FormatResponses:
		path, body = "responses", responsesPayload(options, c.MaxTokens)
		body["include"] = []string{"reasoning.encrypted_content"}
		body["input"] = responseInput(req.Messages)
	case FormatAnthropic:
		path, body = "messages", anthropicPayload(options, c.MaxTokens)
		body["messages"] = claudeMessages(req.Messages)
	default:
		return "", nil, ErrProtocol
	}
	if len(req.Tools) > 0 {
		tools, err := toolDefinitions(c.format(), req.Tools)
		if err != nil {
			return "", nil, err
		}
		body["tools"] = tools
	}
	body["stream"], body["model"] = true, c.Model
	data, err := json.Marshal(body)
	return path, data, err
}

// Each group of assistant calls must be answered exactly once before any
// further messages. In particular, never send orphaned results after trimming.
func validHistory(messages []ChatMessage) bool {
	pending := make(map[string]bool)
	for _, m := range messages {
		if m.Role == "tool" {
			if !pending[m.ToolCallID] || len(m.ToolCalls) > 0 {
				return false
			}
			delete(pending, m.ToolCallID)
			continue
		}
		if len(pending) != 0 || m.ToolCallID != "" || m.IsError {
			return false
		}
		if m.Role != "assistant" && (m.Role != "user" || len(m.ToolCalls) > 0) {
			return false
		}
		for _, call := range m.ToolCalls {
			if !call.valid() || pending[call.ID] {
				return false
			}
			pending[call.ID] = true
		}
	}
	return len(messages) > 0 && len(pending) == 0
}

func toolDefinitions(format string, tools []ToolDefinition) ([]map[string]any, error) {
	defs := make([]map[string]any, 0, len(tools))
	names := make(map[string]bool)
	for _, tool := range tools {
		if strings.TrimSpace(tool.Name) == "" || names[tool.Name] || !jsonObject(string(tool.Parameters)) {
			return nil, ErrProtocol
		}
		names[tool.Name] = true
		def := map[string]any{"name": tool.Name, "description": tool.Description}
		switch format {
		case FormatChat:
			def["parameters"] = tool.Parameters
			def = map[string]any{"type": "function", "function": def}
		case FormatResponses:
			def["type"], def["parameters"], def["strict"] = "function", tool.Parameters, false
		case FormatAnthropic:
			def["input_schema"] = tool.Parameters
		}
		defs = append(defs, def)
	}
	return defs, nil
}

func completionMessages(req ChatRequest) []any {
	var messages []any
	if req.System != "" {
		messages = append(messages, promptMessage{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		message := map[string]any{"role": m.Role, "content": m.Text}
		if m.Role == "tool" {
			message["tool_call_id"] = m.ToolCallID
		}
		if m.reasoning != "" {
			message["reasoning_content"] = m.reasoning
		}
		if len(m.ToolCalls) > 0 {
			calls := make([]any, 0, len(m.ToolCalls))
			for _, call := range m.ToolCalls {
				calls = append(calls, map[string]any{
					"type": "function", "id": call.ID,
					"function": map[string]string{"name": call.Name, "arguments": call.Arguments},
				})
			}
			message["tool_calls"] = calls
		}
		messages = append(messages, message)
	}
	return messages
}

func responseInput(history []ChatMessage) []any {
	var input []any
	for _, m := range history {
		switch {
		case m.Role == "tool":
			input = append(input, map[string]string{"type": "function_call_output", "call_id": m.ToolCallID, "output": m.Text})
		case m.Role == "assistant" && len(m.output) > 0:
			for _, item := range m.output {
				input = append(input, item)
			}
		default:
			if m.Text != "" || len(m.ToolCalls) == 0 {
				input = append(input, promptMessage{Role: m.Role, Content: m.Text})
			}
			for _, call := range m.ToolCalls {
				input = append(input, map[string]string{
					"type": "function_call", "call_id": call.ID, "name": call.Name, "arguments": call.Arguments,
				})
			}
		}
	}
	return input
}

func claudeMessages(history []ChatMessage) []any {
	var messages []any
	for len(history) > 0 {
		m := history[0]
		if m.Role == "tool" {
			var results []any
			for len(history) > 0 && history[0].Role == "tool" {
				result := history[0]
				results = append(results, map[string]any{
					"type": "tool_result", "tool_use_id": result.ToolCallID, "content": result.Text, "is_error": result.IsError,
				})
				history = history[1:]
			}
			messages = append(messages, map[string]any{"role": "user", "content": results})
			continue
		}
		history = history[1:]
		blocks := m.blocks
		if len(blocks) == 0 && len(m.ToolCalls) > 0 {
			if m.Text != "" {
				blocks = append(blocks, claudeBlock{Type: "text", Text: m.Text})
			}
			for _, call := range m.ToolCalls {
				blocks = append(blocks, claudeBlock{Type: "tool_use", ID: call.ID, Name: call.Name, Input: json.RawMessage(call.Arguments)})
			}
		}
		if len(blocks) > 0 {
			messages = append(messages, map[string]any{"role": m.Role, "content": blocks})
		} else {
			messages = append(messages, promptMessage{Role: m.Role, Content: m.Text})
		}
	}
	return messages
}
