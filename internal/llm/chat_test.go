package llm

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type conversationCase struct {
	format, path, stream, json, followup, want string
}

func chatToolsCase() conversationCase {
	const calls = `[{"type":"function","id":"a","function":{"name":"lookup","arguments":"{\"n\":1}"}},{"type":"function","id":"b","function":{"name":"lookup","arguments":"{\"n\":2}"}}]`
	const assistant = `{"role":"assistant","content":"plan","reasoning_content":"private","tool_calls":` + calls + `}`
	return conversationCase{
		format: FormatChat, path: "/chat/completions", followup: chatJSON,
		stream: sse(
			`{"choices":[{"index":1,"delta":{"content":"other"}},{"delta":{"content":"pl","reasoning_content":"pri"}}]}`,
			`{"choices":[{"delta":{"content":"an","reasoning_content":"vate","tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"lookup","arguments":"{\"n\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"b","function":{"name":"lookup","arguments":"{\"n\":2"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"}"}},{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}`,
			`[DONE]`,
		),
		json: `{"choices":[{"message":` + assistant + `,"finish_reason":"tool_calls"}]}`,
		want: `{"model":"model","stream":true,"max_tokens":88,
		"tools":[{"type":"function","function":{"name":"lookup","description":"desc","parameters":{"type":"object"}}}],
		"messages":[{"role":"system","content":"rules"},{"role":"user","content":"question"},` + assistant + `,
		{"role":"tool","tool_call_id":"a","content":"ok"},{"role":"tool","tool_call_id":"b","content":"error"}]}`,
	}
}

func responseToolsCase() conversationCase {
	const thought = `{"type":"reasoning","id":"r","summary":[],"encrypted_content":"private"}`
	const message = `{"type":"message","id":"m","phase":"commentary","role":"assistant","content":[{"type":"output_text","text":"plan"}]}`
	const first = `{"type":"function_call","id":"fa","call_id":"a","name":"lookup","arguments":"{\"n\":1}","status":"completed"}`
	const second = `{"type":"function_call","id":"fb","call_id":"b","name":"lookup","arguments":"{\"n\":2}"}`
	const items = thought + "," + message + "," + first + "," + second
	const output = `{"status":"completed","output":[` + items + `]}`
	return conversationCase{
		format: FormatResponses, path: "/responses", followup: responsesJSON,
		stream: sse(
			`{"type":"response.output_item.done","output_index":0,"item":`+thought+`}`,
			`{"type":"response.output_text.delta","output_index":1,"delta":"pl"}`,
			`{"type":"response.output_text.delta","output_index":1,"delta":"an"}`,
			`{"type":"response.output_item.done","output_index":1,"item":`+message+`}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fa","call_id":"a","name":"lookup","arguments":""}}`,
			`{"type":"response.output_item.added","output_index":3,"item":{"type":"function_call","id":"fb","call_id":"b","name":"lookup","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":2,"item_id":"fa","delta":"{\"n\":"}`,
			`{"type":"response.function_call_arguments.delta","output_index":3,"item_id":"fb","delta":"{\"n\":2}"}`,
			`{"type":"response.function_call_arguments.delta","output_index":2,"item_id":"fa","delta":"1}"}`,
			`{"type":"response.function_call_arguments.done","output_index":2,"item_id":"fa","arguments":"{\"n\":1}"}`,
			`{"type":"response.output_item.done","output_index":2,"item":`+first+`}`,
			`{"type":"response.output_item.done","output_index":3,"item":`+second+`}`,
			`{"type":"response.completed","response":`+output+`}`,
		),
		json: output,
		want: `{"model":"model","stream":true,"max_output_tokens":88,"store":false,"instructions":"rules","include":["reasoning.encrypted_content"],
		"tools":[{"type":"function","name":"lookup","description":"desc","parameters":{"type":"object"},"strict":false}],
		"input":[{"role":"user","content":"question"},` + items + `,
		{"type":"function_call_output","call_id":"a","output":"ok"},{"type":"function_call_output","call_id":"b","output":"error"}]}`,
	}
}

func claudeToolsCase() conversationCase {
	const blocks = `[{"type":"thinking","thinking":"private","signature":"signed"},{"type":"text","text":"plan"},
		{"type":"tool_use","id":"a","name":"lookup","input":{"n":1}},{"type":"tool_use","id":"b","name":"lookup","input":{"n":2}}]`
	return conversationCase{
		format: FormatAnthropic, path: "/messages", followup: anthropicJSON,
		stream: sse(
			`{"type":"message_start","message":{"content":[]}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"pl"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"an"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"a","name":"lookup","input":{}}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"n\":"}}`,
			`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"b","name":"lookup","input":{}}}`,
			`{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"n\":2}"}}`,
			`{"type":"content_block_stop","index":3}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"1}"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`{"type":"message_stop"}`,
		),
		json: `{"stop_reason":"tool_use","content":` + blocks + `}`,
		want: `{"model":"model","stream":true,"max_tokens":88,"system":"rules",
		"tools":[{"name":"lookup","description":"desc","input_schema":{"type":"object"}}],
		"messages":[{"role":"user","content":"question"},{"role":"assistant","content":` + blocks + `},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"ok","is_error":false},
		{"type":"tool_result","tool_use_id":"b","content":"error","is_error":true}]}]}`,
	}
}

func TestChatToolRoundTrip(t *testing.T) {
	for _, tc := range []conversationCase{chatToolsCase(), responseToolsCase(), claudeToolsCase()} {
		t.Run(tc.format+"/SSE", func(t *testing.T) { tc.run(t, tc.stream, []string{"pl", "an"}) })
		t.Run(tc.format+"/JSON", func(t *testing.T) { tc.run(t, tc.json, []string{"plan"}) })
		if tc.format == FormatResponses {
			t.Run("responses/item snapshots", func(t *testing.T) {
				stream := strings.Replace(tc.stream, tc.json, `{"status":"completed","output":[]}`, 1)
				tc.run(t, stream, []string{"pl", "an"})
			})
		}
	}
}

func (tc conversationCase) run(t *testing.T, body string, deltas []string) {
	t.Helper()
	c := errorClient(t, 200, body)
	c.Format, c.MaxTokens, c.LegacyMaxTokens = tc.format, 88, true
	req := ChatRequest{
		System:   "rules",
		Messages: []ChatMessage{{Role: "user", Text: "question"}},
		Tools:    []ToolDefinition{{Name: "lookup", Description: "desc", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}
	var got []string
	assistant, err := c.Chat(t.Context(), req, func(delta string) { got = append(got, delta) })
	if err != nil || assistant.Role != "assistant" || assistant.Text != "plan" || !slices.Equal(got, deltas) {
		t.Fatalf("first reply = %+v, %v, deltas = %q", assistant, err, got)
	}
	calls := []ToolCall{{"a", "lookup", `{"n":1}`}, {"b", "lookup", `{"n":2}`}}
	minSize := len(assistant.Role) + len(assistant.Text) + len("private")
	for _, call := range calls {
		minSize += len(call.ID) + len(call.Name) + len(call.Arguments)
	}
	if !slices.Equal(assistant.ToolCalls, calls) || assistant.SizeBytes() < minSize {
		t.Fatalf("tool calls = %+v, size = %d", assistant.ToolCalls, assistant.SizeBytes())
	}
	req.Messages = append(req.Messages, assistant, ChatMessage{Role: "tool", ToolCallID: "a", Text: "ok"},
		ChatMessage{Role: "tool", ToolCallID: "b", Text: "error", IsError: true})
	var want map[string]any
	if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
		t.Fatal(err)
	}
	server := serveProtocol(t, tc.path, tc.followup, func(h http.Header, payload map[string]any) {
		if tc.format == FormatAnthropic && (h.Get("X-Api-Key") != "test-key" || h.Get("Anthropic-Version") != "2023-06-01") ||
			tc.format != FormatAnthropic && h.Get("Authorization") != "Bearer test-key" {
			t.Errorf("headers = %v", h)
		}
		assertPayload(t, payload, want)
	})
	c.BaseURL, c.APIKey = server.URL, "test-key"
	final, err := c.Chat(t.Context(), req, nil)
	if err != nil || final.Text != "draft" || len(final.ToolCalls) != 0 {
		t.Fatalf("follow-up = %+v, %v", final, err)
	}
}

func TestChatResponseSnapshots(t *testing.T) {
	const delta = `{"type":"response.output_text.delta","delta":"dra"}`
	const empty = `{"type":"response.completed","response":{"status":"completed","output":[]}}`
	const full = `{"type":"response.completed","response":` + responsesJSON + `}`
	const call = `{"type":"function_call","call_id":"id1","name":"lookup","arguments":"{}"}`
	const withCall = `{"type":"response.completed","response":{"status":"completed","output":[` + call + `]}}`
	for _, tc := range []struct {
		name, body string
		deltas     []string
	}{
		{"deltas only", sse(delta, empty), []string{"dra"}},
		{"missing suffix", sse(delta, full), []string{"dra", "ft"}},
		{"final only", sse(full), []string{"draft"}},
		{"text and native tool item", sse(delta, withCall), []string{"dra"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := errorClient(t, http.StatusOK, tc.body)
			c.Format = FormatResponses
			var got []string
			reply, err := c.Chat(t.Context(), conversationPrompt(), func(delta string) { got = append(got, delta) })
			if err != nil || !slices.Equal(got, tc.deltas) || reply.Text != strings.Join(tc.deltas, "") {
				t.Fatalf("reply = %+v, %v, deltas = %q", reply, err, got)
			}
			if tc.body == sse(delta, withCall) {
				history := responseInput([]ChatMessage{reply, {Role: "tool", ToolCallID: "id1", Text: "ok"}})
				data, err := json.Marshal(history)
				want := `[{"role":"assistant","content":"dra"},` + call + `,{"call_id":"id1","output":"ok","type":"function_call_output"}]`
				if err != nil || string(data) != want {
					t.Fatalf("history = %s, %v", data, err)
				}
			}
		})
	}
}

func TestChatToolOnlyReply(t *testing.T) {
	for _, tc := range []struct{ format, body string }{
		{FormatChat, `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"id","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`},
		{FormatResponses, `{"status":"completed","output":[{"type":"function_call","call_id":"id","name":"lookup","arguments":"{}"}]}`},
		{FormatAnthropic, `{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"id","name":"lookup","input":{}}]}`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			c := errorClient(t, http.StatusOK, tc.body)
			c.Format = tc.format
			m, err := c.Chat(t.Context(), conversationPrompt(), func(text string) { t.Errorf("unexpected %q", text) })
			want := []ToolCall{{ID: "id", Name: "lookup", Arguments: "{}"}}
			if err != nil || m.Text != "" || !slices.Equal(m.ToolCalls, want) {
				t.Fatalf("reply = %+v, %v", m, err)
			}
		})
	}
}
