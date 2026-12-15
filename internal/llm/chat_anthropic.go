package llm

import (
	"encoding/json"
	"strings"
)

type claudeStream struct {
	reply  *chatReply
	blocks map[int]*claudePartial
	stop   string
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Thinking  *string         `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Data      string          `json:"data,omitempty"`
}

type claudePartial struct {
	block     claudeBlock
	data      strings.Builder
	signature strings.Builder
	closed    bool
}

type claudeDelta struct {
	claudeBlock
	PartialJSON *string `json:"partial_json"`
	StopReason  string  `json:"stop_reason"`
}

type claudeMessage struct {
	eventError
	Content    []claudeBlock `json:"content"`
	StopReason string        `json:"stop_reason"`
}

func (s *claudeStream) message(data []byte) (bool, error) {
	var message claudeMessage
	if json.Unmarshal(data, &message) != nil {
		return false, ErrProtocol
	}
	if err := checkEvent(message.eventError, ""); err != nil {
		return false, err
	}
	if err := s.content(message.Content); err != nil {
		return false, err
	}
	s.stop = message.StopReason
	return s.finish()
}

func (s *claudeStream) event(name string, data []byte, stream bool) (bool, error) {
	if !stream {
		return s.message(data)
	}
	var e struct {
		eventError
		Index        *int          `json:"index"`
		Message      claudeMessage `json:"message"`
		ContentBlock claudeBlock   `json:"content_block"`
		Delta        claudeDelta   `json:"delta"`
	}
	if json.Unmarshal(data, &e) != nil {
		return false, ErrProtocol
	}
	if err := checkEvent(e.eventError, name); err != nil {
		return false, err
	}
	kind := eventType(e.Type, name)
	if s.stop != "" && kind != "message_stop" && kind != "ping" {
		return false, ErrProtocol
	}
	if strings.HasPrefix(kind, "content_block_") && e.Index == nil {
		return false, ErrProtocol
	}
	switch kind {
	case "message_start":
		if err := checkEvent(e.Message.eventError, ""); err != nil {
			return false, err
		}
		return false, s.content(e.Message.Content)
	case "content_block_start":
		return false, s.start(*e.Index, e.ContentBlock)
	case "content_block_delta":
		return false, s.delta(*e.Index, e.Delta)
	case "content_block_stop":
		return false, s.close(*e.Index)
	case "message_delta":
		if e.Delta.StopReason != "" {
			s.stop = e.Delta.StopReason
		}
	case "message_stop":
		return s.finish()
	}
	return false, nil
}

func (s *claudeStream) content(blocks []claudeBlock) error {
	for i, block := range blocks {
		if err := s.start(i, block); err != nil {
			return err
		}
		if err := s.close(i); err != nil {
			return err
		}
	}
	return nil
}

func (s *claudeStream) start(index int, block claudeBlock) error {
	if index < 0 || s.blocks[index] != nil {
		return ErrProtocol
	}
	if s.blocks == nil {
		s.blocks = make(map[int]*claudePartial)
	}
	part := &claudePartial{block: block}
	s.blocks[index] = part
	switch block.Type {
	case "text":
		part.data.WriteString(block.Text)
		return s.reply.addText(block.Text)
	case "thinking":
		if block.Thinking != nil {
			part.data.WriteString(*block.Thinking)
		}
		part.signature.WriteString(block.Signature)
	case "refusal":
		return ErrRefused
	}
	return nil
}

func (s *claudeStream) delta(index int, d claudeDelta) error {
	part := s.blocks[index]
	if part == nil || part.closed {
		return ErrProtocol
	}
	switch d.Type {
	case "text_delta":
		if part.block.Type != "text" {
			return ErrProtocol
		}
		part.data.WriteString(d.Text)
		return s.reply.addText(d.Text)
	case "input_json_delta":
		if part.block.Type != "tool_use" || d.PartialJSON == nil {
			return ErrProtocol
		}
		part.data.WriteString(*d.PartialJSON)
	case "thinking_delta":
		if part.block.Type != "thinking" || d.Thinking == nil {
			return ErrProtocol
		}
		part.data.WriteString(*d.Thinking)
	case "signature_delta":
		if part.block.Type != "thinking" {
			return ErrProtocol
		}
		part.signature.WriteString(d.Signature)
	}
	return nil
}

func (s *claudeStream) close(index int) error {
	part := s.blocks[index]
	if part == nil || part.closed {
		return ErrProtocol
	}
	part.closed = true
	switch part.block.Type {
	case "text":
		part.block.Text = part.data.String()
	case "tool_use":
		if part.data.Len() != 0 {
			part.block.Input = json.RawMessage(part.data.String())
		}
	case "thinking":
		// An omitted thinking summary still requires an empty string alongside its signature.
		thinking := part.data.String()
		part.block.Thinking = &thinking
		part.block.Signature = part.signature.String()
	}
	return nil
}

func (s *claudeStream) finish() (bool, error) {
	if s.stop != "tool_use" {
		if done, err := anthropicStop(s.stop); !done {
			return false, err
		}
	}
	for i := range len(s.blocks) {
		part := s.blocks[i]
		if part == nil || !part.closed {
			return false, ErrIncompleteResponse
		}
		block := part.block
		switch block.Type {
		case "tool_use":
			if s.stop != "tool_use" {
				return false, ErrIncompleteResponse
			}
			call := ToolCall{ID: block.ID, Name: block.Name, Arguments: string(block.Input)}
			if err := s.reply.addCall(call); err != nil {
				return false, err
			}
		case "text", "thinking", "redacted_thinking":
		default:
			return false, ErrProtocol
		}
		s.reply.message.blocks = append(s.reply.message.blocks, block)
	}
	if s.stop == "tool_use" && len(s.reply.message.ToolCalls) == 0 {
		return false, ErrIncompleteResponse
	}
	return true, nil
}
