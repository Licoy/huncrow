package llm

import (
	"encoding/json"
	"strings"
)

type responseStream struct {
	reply *chatReply
	items map[int]*responsePartial
}

type responsePartial struct {
	item     responseItem
	args     strings.Builder
	argsDone bool
	done     json.RawMessage
}

type responseItem struct {
	Type      string      `json:"type"`
	ID        string      `json:"id"`
	Status    string      `json:"status"`
	CallID    string      `json:"call_id"`
	Name      string      `json:"name"`
	Arguments string      `json:"arguments"`
	Content   []textBlock `json:"content"`
}

type responseOutput struct {
	responseStatus
	Output []json.RawMessage `json:"output"`
}

type responseChunk struct {
	eventError
	Index     *int            `json:"output_index"`
	Item      json.RawMessage `json:"item"`
	ItemID    string          `json:"item_id"`
	Delta     *string         `json:"delta"`
	Arguments string          `json:"arguments"`
	Response  *responseOutput `json:"response"`
}

func (s *responseStream) event(name string, data []byte, stream bool) (bool, error) {
	if !stream {
		var output responseOutput
		if json.Unmarshal(data, &output) != nil {
			return false, ErrProtocol
		}
		return s.finish(&output)
	}
	var e responseChunk
	if json.Unmarshal(data, &e) != nil {
		return false, ErrProtocol
	}
	if err := checkEvent(e.eventError, name); err != nil {
		return false, err
	}
	kind := eventType(e.Type, name)
	switch kind {
	case "response.output_text.delta":
		if e.Delta == nil {
			return false, ErrProtocol
		}
		return false, s.reply.addText(*e.Delta)
	case "response.refusal.delta", "response.refusal.done":
		return false, ErrRefused
	case "response.output_item.added", "response.output_item.done":
		return false, s.updateItem(e, kind == "response.output_item.done")
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		return false, s.updateArguments(e, kind == "response.function_call_arguments.done")
	case "response.failed":
		if e.Response != nil {
			return false, checkEvent(e.Response.eventError, "error")
		}
		return false, &APIError{}
	case "response.incomplete", "response.completed":
		if e.Response == nil || kind == "response.incomplete" && e.Response.Status == "completed" {
			return false, ErrIncompleteResponse
		}
		return s.finish(e.Response)
	}
	return false, nil
}

func (s *responseStream) updateItem(e responseChunk, done bool) error {
	var item responseItem
	if e.Index == nil || *e.Index < 0 || json.Unmarshal(e.Item, &item) != nil || item.Type == "" {
		return ErrProtocol
	}
	for _, b := range item.Content {
		if b.Type == "refusal" {
			return ErrRefused
		}
	}
	if done && item.Status != "" && item.Status != "completed" {
		return ErrIncompleteResponse
	}
	if s.items == nil {
		s.items = make(map[int]*responsePartial)
	}
	part := s.items[*e.Index]
	if part == nil {
		part = &responsePartial{item: item}
		s.items[*e.Index] = part
	} else if !done || part.done != nil || !part.matches(item) {
		return ErrProtocol
	}
	if done {
		part.done, part.item = e.Item, item
	} else if item.Type == "function_call" {
		part.args.WriteString(item.Arguments)
	}
	return nil
}

func (s *responseStream) updateArguments(e responseChunk, done bool) error {
	if e.Index == nil {
		return ErrProtocol
	}
	part := s.items[*e.Index]
	if part == nil || part.item.Type != "function_call" || part.argsDone || part.done != nil {
		return ErrProtocol
	}
	if e.ItemID != "" && e.ItemID != part.item.ID {
		return ErrProtocol
	}
	if done {
		if part.args.Len() > 0 && part.args.String() != e.Arguments {
			return ErrProtocol
		}
		part.argsDone, part.item.Arguments = true, e.Arguments
	} else if e.Delta != nil {
		part.args.WriteString(*e.Delta)
	} else {
		return ErrProtocol
	}
	return nil
}

func (p *responsePartial) matches(item responseItem) bool {
	if p.item.ID != item.ID || p.item.Type != item.Type {
		return false
	}
	if item.Type != "function_call" {
		return true
	}
	if p.item.CallID != item.CallID || p.item.Name != item.Name {
		return false
	}
	if p.done != nil || p.argsDone {
		return p.item.Arguments == item.Arguments
	}
	return p.args.Len() == 0 || p.args.String() == item.Arguments
}

// Some compatible servers omit the output array from response.completed.
// Accept only finished items. Never dispatch an in-progress call at EOF.
func (s *responseStream) finishedItems() ([]json.RawMessage, error) {
	var output []json.RawMessage
	for i := range len(s.items) {
		part := s.items[i]
		if part == nil || part.done == nil {
			return nil, ErrIncompleteResponse
		}
		output = append(output, part.done)
	}
	return output, nil
}

func (s *responseStream) finish(result *responseOutput) (bool, error) {
	if err := result.check(); err != nil {
		return false, err
	}
	if result.Status != "completed" {
		return false, ErrIncompleteResponse
	}
	output := result.Output
	if len(output) == 0 {
		var err error
		output, err = s.finishedItems()
		if err != nil {
			return false, err
		}
	}
	for index := range s.items {
		if index >= len(output) {
			return false, ErrIncompleteResponse
		}
	}
	var final strings.Builder
	for i, raw := range output {
		var item responseItem
		if json.Unmarshal(raw, &item) != nil || s.items[i] != nil && !s.items[i].matches(item) {
			return false, ErrProtocol
		}
		if err := s.acceptItem(item, &final); err != nil {
			return false, err
		}
	}
	s.reply.message.output = output
	if err := s.finalText(final.String()); err != nil {
		return false, err
	}
	return true, nil
}

func (s *responseStream) finalText(final string) error {
	// Some gateways only put tool calls in the final snapshot. Keep text
	// delivered via deltas in the next turn alongside those native items.
	if final == "" && s.reply.text.Len() > 0 {
		if len(s.reply.message.output) > 0 {
			message, err := json.Marshal(promptMessage{Role: "assistant", Content: s.reply.text.String()})
			if err != nil {
				return err
			}
			s.reply.message.output = append([]json.RawMessage{message}, s.reply.message.output...)
		}
		return nil
	}
	rest, ok := strings.CutPrefix(final, s.reply.text.String())
	if !ok {
		return ErrProtocol
	}
	return s.reply.addText(rest)
}

func (s *responseStream) acceptItem(item responseItem, final *strings.Builder) error {
	if item.Status != "" && item.Status != "completed" {
		return ErrIncompleteResponse
	}
	switch item.Type {
	case "message":
		for _, b := range item.Content {
			switch b.Type {
			case "refusal":
				return ErrRefused
			case "output_text":
				final.WriteString(b.Text)
			}
		}
	case "function_call":
		return s.reply.addCall(ToolCall{ID: item.CallID, Name: item.Name, Arguments: item.Arguments})
	case "reasoning":
		// Preserve encrypted reasoning and metadata unchanged for the next request.
	default:
		return ErrProtocol
	}
	return nil
}
