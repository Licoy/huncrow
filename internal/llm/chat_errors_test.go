package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func conversationPrompt() ChatRequest {
	return ChatRequest{Messages: []ChatMessage{{Role: "user", Text: "hello"}}}
}

func TestChatRejectsInvalidCalls(t *testing.T) {
	const call = `{"index":0,"id":"id","function":{"name":"lookup","arguments":"{}"}}`
	const first = `{"choices":[{"delta":{"tool_calls":[` + call + `]}}]}`
	const finish = `{"choices":[{"finish_reason":"tool_calls"}]}`
	const added = `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"a","name":"lookup","arguments":""}}`
	const args = `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc","delta":"{}"}`
	const block = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"a","name":"lookup","input":{}}}`
	const end = `{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`
	for _, tc := range []struct {
		name, format, body string
		want               error
	}{
		{"truncated", FormatChat, sse(first, "[DONE]"), ErrIncompleteResponse},
		{"wrong finish", FormatChat, sse(first, `{"choices":[{"finish_reason":"stop"}]}`), ErrIncompleteResponse},
		{"missing calls", FormatChat, sse(finish), ErrIncompleteResponse},
		{"sparse index", FormatChat, sse(strings.Replace(first, "0", "3", 1), finish), ErrProtocol},
		{"wrong id", FormatChat, sse(first, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"b"}]}}]}`, finish), ErrProtocol},
		{"duplicate id", FormatChat, sse(first, strings.Replace(first, "0", "1", 1), finish), ErrProtocol},
		{"incomplete JSON", FormatChat, sse(strings.Replace(first, "{}", "{", 1), finish), ErrProtocol},
		{"arguments array", FormatChat, sse(strings.Replace(first, "{}", "[]", 1), finish), ErrProtocol},
		{"refused", FormatChat, sse(first, `{"choices":[{"finish_reason":"content_filter"}]}`), ErrRefused},
		{"length", FormatChat, sse(first, `{"choices":[{"finish_reason":"length"}]}`), ErrTokenLimit},
		{"orphan delta", FormatResponses, sse(args), ErrProtocol},
		{"no output index", FormatResponses, sse(added, strings.Replace(args, `"output_index":0,`, "", 1)), ErrProtocol},
		{"conflicting snapshot", FormatResponses, sse(`{"type":"response.output_text.delta","delta":"wrong"}`, `{"type":"response.completed","response":`+responsesJSON+`}`), ErrProtocol},
		{"item mismatch", FormatResponses, sse(added, strings.Replace(args, "fc", "fb", 1)), ErrProtocol},
		{"args mismatch", FormatResponses, sse(added, args, `{"type":"response.function_call_arguments.done","output_index":0,"arguments":"[]"}`), ErrProtocol},
		{"unfinished item", FormatResponses, sse(added, args, `{"type":"response.completed","response":{"status":"completed","output":[]}}`), ErrIncompleteResponse},
		{"missing completed", FormatResponses, sse(added, args, "[DONE]"), ErrIncompleteResponse},
		{"incomplete", FormatResponses, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}`, ErrTokenLimit},
		{"refusal", FormatResponses, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal"}]}]}`, ErrRefused},
		{"missing tool_use", FormatAnthropic, sse(end, `{"type":"message_stop"}`), ErrIncompleteResponse},
		{"missing block stop", FormatAnthropic, sse(block, end, `{"type":"message_stop"}`), ErrIncompleteResponse},
		{"no block index", FormatAnthropic, sse(block, `{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"{}"}}`), ErrProtocol},
		{"missing partial JSON", FormatAnthropic, sse(block, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta"}}`), ErrProtocol},
		{"orphan input", FormatAnthropic, sse(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`), ErrProtocol},
		{"missing message stop", FormatAnthropic, sse(block, `{"type":"content_block_stop","index":0}`, end), ErrIncompleteResponse},
		{"refusal with tools", FormatAnthropic, strings.Replace(claudeToolsCase().json, "tool_use", "refusal", 1), ErrRefused},
	} {
		t.Run(tc.format+"/"+tc.name, func(t *testing.T) {
			c := errorClient(t, 200, tc.body)
			c.Format = tc.format
			reply, err := c.Chat(t.Context(), conversationPrompt(), nil)
			if !errors.Is(err, tc.want) || reply.Role != "" || len(reply.ToolCalls) != 0 {
				t.Fatalf("Chat = %+v, %v, want empty reply and %v", reply, err, tc.want)
			}
		})
	}
}

func TestChatLimitsAndErrors(t *testing.T) {
	for _, tc := range []conversationCase{chatToolsCase(), responseToolsCase(), claudeToolsCase()} {
		t.Run(tc.format, func(t *testing.T) {
			c := errorClient(t, 200, tc.stream)
			c.Format, c.MaxOutputBytes = tc.format, 17 // "plan" and both argument objects need 18 bytes.
			if reply, err := c.Chat(t.Context(), conversationPrompt(), nil); !errors.Is(err, ErrTextTooLarge) || len(reply.ToolCalls) > 0 {
				t.Fatalf("output limit = %+v, %v", reply, err)
			}
			c.MaxResponseBytes = 10
			if _, err := c.Chat(t.Context(), conversationPrompt(), nil); !errors.Is(err, ErrResponseTooLarge) {
				t.Fatalf("response limit = %v", err)
			}
			c = errorClient(t, 200, sse(`{"type":"error","error":{"message":"invalid test-token"}}`))
			c.Format, c.APIKey = tc.format, "test-token"
			_, err := c.Chat(t.Context(), conversationPrompt(), nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Detail() != "invalid [redacted]" {
				t.Fatalf("unsanitized Chat error = %v", err)
			}
		})
	}
}

func TestChatRejectsInvalidHistory(t *testing.T) {
	assistant := ChatMessage{Role: "assistant", ToolCalls: []ToolCall{{ID: "a", Name: "lookup", Arguments: "{}"}}}
	result := ChatMessage{Role: "tool", ToolCallID: "a", Text: "ok"}
	c := &Client{Model: "test"}
	for _, req := range []ChatRequest{
		{}, {Messages: []ChatMessage{{Role: "system", Text: "invalid"}}},
		{Messages: []ChatMessage{result}},
		{Messages: []ChatMessage{assistant}},
		{Messages: []ChatMessage{assistant, result, result}},
		{Messages: []ChatMessage{assistant, {Role: "user", Text: "interrupt"}, result}},
		{Messages: []ChatMessage{assistant, {Role: "tool", ToolCallID: "b"}}},
		{Messages: conversationPrompt().Messages, Tools: []ToolDefinition{{Name: "lookup"}}},
	} {
		if _, err := c.Chat(t.Context(), req, nil); !errors.Is(err, ErrProtocol) {
			t.Errorf("Chat(%+v) = %v", req, err)
		}
	}
}

func TestChatDeliversBeforeCompletionAndCancels(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, sse(`{"choices":[{"delta":{"content":"hello"}}]}`))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL, Model: "test"}
	var seen string
	reply, err := c.Chat(ctx, conversationPrompt(), func(text string) {
		seen += text
		cancel()
	})
	if seen != "hello" || !errors.Is(err, context.Canceled) || reply.Text != "" {
		t.Fatalf("Chat = %+v, %v, streamed %q", reply, err, seen)
	}
}
