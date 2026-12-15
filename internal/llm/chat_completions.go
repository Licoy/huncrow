package llm

import (
	"encoding/json"
	"strings"
)

type completionStream struct {
	reply     *chatReply
	calls     map[int]*completionCall
	reasoning strings.Builder
}

type completionCall struct {
	id, name string
	args     strings.Builder
}

type completionDelta struct {
	chatPart
	Reasoning string         `json:"reasoning_content"`
	Calls     []functionPart `json:"tool_calls"`
}

type functionPart struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func (s *completionStream) event(name string, data []byte, stream bool) (bool, error) {
	var e struct {
		eventError
		Choices []struct {
			Index        int             `json:"index"`
			Delta        completionDelta `json:"delta"`
			Message      completionDelta `json:"message"`
			FinishReason string          `json:"finish_reason"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &e) != nil {
		return false, ErrProtocol
	}
	if err := checkEvent(e.eventError, name); err != nil {
		return false, err
	}
	for _, choice := range e.Choices {
		if choice.Index != 0 {
			continue
		}
		part := choice.Message
		if stream {
			part = choice.Delta
		}
		switch {
		case part.Refusal != "", choice.FinishReason == "content_filter", choice.FinishReason == "refusal":
			return false, ErrRefused
		case choice.FinishReason == "length":
			return false, ErrTokenLimit
		}
		if err := s.reply.addText(part.Content); err != nil {
			return false, err
		}
		s.reasoning.WriteString(part.Reasoning)
		if err := s.addCalls(part.Calls, stream); err != nil {
			return false, err
		}
		if choice.FinishReason != "" {
			return s.finish(choice.FinishReason)
		}
	}
	return false, nil
}

func (s *completionStream) addCalls(parts []functionPart, stream bool) error {
	for i, part := range parts {
		if part.Type != "" && part.Type != "function" {
			return ErrProtocol
		}
		if stream {
			if part.Index == nil || *part.Index < 0 {
				return ErrProtocol
			}
			i = *part.Index
		}
		if s.calls == nil {
			s.calls = make(map[int]*completionCall)
		}
		call := s.calls[i]
		if call == nil {
			call = &completionCall{}
			s.calls[i] = call
		}
		if part.ID != "" {
			if call.id != "" && call.id != part.ID {
				return ErrProtocol
			}
			call.id = part.ID
		}
		if name := part.Function.Name; name != "" {
			if call.name != "" && call.name != name {
				return ErrProtocol
			}
			call.name = name
		}
		call.args.WriteString(part.Function.Arguments)
	}
	return nil
}

func (s *completionStream) finish(reason string) (bool, error) {
	if reason == "stop" && len(s.calls) == 0 {
		return true, nil
	}
	if reason != "tool_calls" || len(s.calls) == 0 {
		return false, ErrIncompleteResponse
	}
	s.reply.message.reasoning = s.reasoning.String()
	for i := range len(s.calls) {
		part := s.calls[i]
		if part == nil {
			return false, ErrProtocol
		}
		call := ToolCall{ID: part.id, Name: part.name, Arguments: part.args.String()}
		if err := s.reply.addCall(call); err != nil {
			return false, err
		}
	}
	return true, nil
}
