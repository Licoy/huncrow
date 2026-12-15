package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
)

// GenerateText sends a text prompt and returns a completed plain-text result.
func (c *Client) GenerateText(ctx context.Context, req TextRequest) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, payload, err := c.textPayload(req)
	if err != nil {
		return "", err
	}
	limit := c.MaxOutputBytes
	if limit == 0 {
		limit = DefaultMaxOutputBytes
	}
	if limit < 0 {
		return "", ErrProtocol
	}
	parser := textParser{client: c, limit: limit}
	err = c.request(ctx, http.MethodPost, path, nil, payload, parser.read)
	if err != nil {
		return "", err
	}
	text := parser.text.String()
	if strings.TrimSpace(text) == "" {
		return "", ErrEmptyText
	}
	return text, nil
}

type promptMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (c *Client) textPayload(req TextRequest) (string, []byte, error) {
	model := req.Model
	if model == "" {
		model = c.Model
	}
	if strings.TrimSpace(model) == "" {
		return "", nil, ErrModelRequired
	}
	tokens := req.MaxTokens
	if tokens == 0 {
		tokens = c.MaxTokens
	}
	if tokens < 0 {
		return "", nil, fmt.Errorf("%w: negative token limit", ErrProtocol)
	}
	switch req.Effort {
	case "", EffortNone, EffortLow, EffortMedium, EffortHigh, EffortXHigh:
	default:
		return "", nil, fmt.Errorf("%w: invalid reasoning effort", ErrProtocol)
	}
	var path string
	var payload map[string]any
	switch c.format() {
	case FormatChat:
		path, payload = "chat/completions", c.chatPayload(req, tokens)
	case FormatResponses:
		path, payload = "responses", responsesPayload(req, tokens)
	case FormatAnthropic:
		path, payload = "messages", anthropicPayload(req, tokens)
	default:
		return "", nil, fmt.Errorf("%w: unknown API format", ErrProtocol)
	}
	payload["model"], payload["stream"] = model, true
	data, err := json.Marshal(payload)
	return path, data, err
}

func (c *Client) chatPayload(req TextRequest, tokens int) map[string]any {
	messages := make([]promptMessage, 0, 2)
	if req.System != "" {
		messages = append(messages, promptMessage{Role: "system", Content: req.System})
	}
	payload := map[string]any{"messages": append(messages, promptMessage{Role: "user", Content: req.User})}
	if req.Effort != "" {
		payload["reasoning_effort"] = req.Effort
	}
	if tokens > 0 {
		field := "max_completion_tokens"
		if c.LegacyMaxTokens {
			field = "max_tokens"
		}
		payload[field] = tokens
	}
	return payload
}

func responsesPayload(req TextRequest, tokens int) map[string]any {
	payload := map[string]any{"input": req.User, "store": false}
	if req.System != "" {
		payload["instructions"] = req.System
	}
	if req.Effort != "" {
		payload["reasoning"] = map[string]string{"effort": req.Effort}
	}
	if tokens > 0 {
		payload["max_output_tokens"] = tokens
	}
	return payload
}

func anthropicPayload(req TextRequest, tokens int) map[string]any {
	if tokens == 0 {
		tokens = DefaultAnthropicMaxTok
	}
	payload := map[string]any{"messages": []promptMessage{{Role: "user", Content: req.User}}, "max_tokens": tokens}
	if req.System != "" {
		payload["system"] = req.System
	}
	if req.Effort != "" && req.Effort != EffortNone {
		payload["thinking"] = map[string]string{"type": "adaptive", "display": "summarized"}
		payload["output_config"] = map[string]string{"effort": req.Effort}
	}
	return payload
}

type textParser struct {
	client     *Client
	limit      int
	text       strings.Builder
	textBlocks map[int]bool
	stopReason string
}

func (p *textParser) add(text string) error {
	if len(text) > p.limit-p.text.Len() {
		return ErrTextTooLarge
	}
	p.text.WriteString(text)
	return nil
}

func (p *textParser) read(body *bufio.Reader) error {
	return readProtocol(body, p.event)
}

type protocolEvent func(string, []byte, bool) (bool, error)

func readProtocol(body *bufio.Reader, event protocolEvent) error {
	if prefix, _ := body.Peek(3); bytes.Equal(prefix, []byte("\xef\xbb\xbf")) {
		body.Discard(3)
	}
	first, err := firstNonSpace(body)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrIncompleteResponse
	}
	if err != nil {
		return err
	}
	var done bool
	if first == '{' {
		var raw []byte
		raw, err = io.ReadAll(body)
		if err == nil {
			done, err = event("", raw, false)
		}
	} else {
		done, err = readEvents(body, event)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrIncompleteResponse
	}
	if err != nil {
		return err
	}
	if !done {
		return ErrIncompleteResponse
	}
	return nil
}

func firstNonSpace(body *bufio.Reader) (byte, error) {
	for {
		prefix, err := body.Peek(1)
		if err != nil {
			return 0, err
		}
		switch prefix[0] {
		case ' ', '\t', '\r', '\n':
			body.Discard(1)
		default:
			return prefix[0], nil
		}
	}
}

func (p *textParser) event(name string, data []byte, stream bool) (bool, error) {
	switch p.client.format() {
	case FormatChat:
		return p.chat(name, data, stream)
	case FormatResponses:
		return p.responses(name, data, stream)
	default:
		return p.anthropic(name, data, stream)
	}
}

func readEvents(body *bufio.Reader, event protocolEvent) (bool, error) {
	lines := bufio.NewScanner(body)
	// The response reader already enforces the byte limit, including long lines.
	lines.Buffer(nil, math.MaxInt)
	lines.Split(splitEventLine)
	var name string
	var data bytes.Buffer
	for lines.Scan() {
		line := lines.Text()
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				name = value
			case "data":
				data.WriteString(value)
				data.WriteByte('\n')
			}
			continue
		}
		if raw := bytes.TrimSpace(data.Bytes()); len(raw) > 0 {
			if bytes.Equal(raw, []byte("[DONE]")) {
				return false, nil
			}
			if done, err := event(name, raw, true); done || err != nil {
				return done, err
			}
		}
		name = ""
		data.Reset()
	}
	return false, lines.Err()
}

func splitEventLine(data []byte, atEOF bool) (int, []byte, error) {
	end := bytes.IndexAny(data, "\r\n")
	if end < 0 {
		return 0, nil, nil
	}
	advance := end + 1
	if data[end] == '\r' {
		if advance == len(data) && !atEOF {
			return 0, nil, nil
		}
		if advance < len(data) && data[advance] == '\n' {
			advance++
		}
	}
	return advance, data[:end], nil
}

type eventError struct {
	Type    string          `json:"type"`
	Error   json.RawMessage `json:"error"`
	Message string          `json:"message"`
}

func checkEvent(e eventError, name string) error {
	if e.Type == "error" || name == "error" || (len(e.Error) > 0 && string(e.Error) != "null") {
		return &APIError{Message: errorMessage(e.Error, e.Message)}
	}
	return nil
}

func errorMessage(raw json.RawMessage, fallback string) string {
	var message string
	if json.Unmarshal(raw, &message) == nil && message != "" {
		return message
	}
	var object struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &object) == nil && object.Message != "" {
		return object.Message
	}
	return fallback
}
