package llm

import "encoding/json"

type chatPart struct {
	Content string `json:"content"`
	Refusal string `json:"refusal"`
}

func (p *textParser) chat(name string, data []byte, stream bool) (bool, error) {
	var chunk struct {
		eventError
		Choices []struct {
			Index        int      `json:"index"`
			Delta        chatPart `json:"delta"`
			Message      chatPart `json:"message"`
			FinishReason string   `json:"finish_reason"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &chunk) != nil {
		return false, ErrProtocol
	}
	if err := checkEvent(chunk.eventError, name); err != nil {
		return false, err
	}
	for _, choice := range chunk.Choices {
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
		if err := p.add(part.Content); err != nil {
			return false, err
		}
		switch choice.FinishReason {
		case "stop":
			return true, nil
		case "":
		default:
			return false, ErrIncompleteResponse
		}
	}
	return false, nil
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responseStatus struct {
	eventError
	Status            string `json:"status"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

type responsesResult struct {
	responseStatus
	Output []struct {
		Type    string      `json:"type"`
		Content []textBlock `json:"content"`
	} `json:"output"`
}

func (p *textParser) responses(name string, data []byte, stream bool) (bool, error) {
	if !stream {
		var result responsesResult
		if json.Unmarshal(data, &result) != nil {
			return false, ErrProtocol
		}
		return p.responsesResult(&result)
	}
	var chunk struct {
		eventError
		Delta    json.RawMessage  `json:"delta"`
		Response *responsesResult `json:"response"`
	}
	if json.Unmarshal(data, &chunk) != nil {
		return false, ErrProtocol
	}
	if err := checkEvent(chunk.eventError, name); err != nil {
		return false, err
	}
	switch eventType(chunk.Type, name) {
	case "response.output_text.delta":
		var text string
		if json.Unmarshal(chunk.Delta, &text) != nil {
			return false, ErrProtocol
		}
		return false, p.add(text)
	case "response.refusal.delta", "response.refusal.done":
		return false, ErrRefused
	case "response.failed":
		if chunk.Response != nil {
			return false, checkEvent(chunk.Response.eventError, "error")
		}
		return false, &APIError{}
	case "response.completed", "response.incomplete":
		if chunk.Response == nil {
			return false, ErrIncompleteResponse
		}
		return p.responsesResult(chunk.Response)
	default:
		return false, nil
	}
}

func (result *responseStatus) check() error {
	if err := checkEvent(result.eventError, ""); err != nil {
		return err
	}
	if result.Status == "failed" {
		return &APIError{}
	}
	if result.Status == "incomplete" {
		switch result.IncompleteDetails.Reason {
		case "max_output_tokens":
			return ErrTokenLimit
		case "content_filter":
			return ErrRefused
		}
	}
	return nil
}

func (p *textParser) responsesResult(result *responsesResult) (bool, error) {
	if err := result.check(); err != nil {
		return false, err
	}
	useFinalText := false
	for _, item := range result.Output {
		if item.Type != "message" {
			continue
		}
		for _, block := range item.Content {
			switch block.Type {
			case "refusal":
				return false, ErrRefused
			case "output_text":
				if result.Status == "completed" {
					if !useFinalText {
						p.text.Reset()
						useFinalText = true
					}
					if err := p.add(block.Text); err != nil {
						return false, err
					}
				}
			}
		}
	}
	return result.Status == "completed", nil
}

type anthropicMessage struct {
	eventError
	Content    []textBlock `json:"content"`
	StopReason string      `json:"stop_reason"`
}

func (p *textParser) anthropic(name string, data []byte, stream bool) (bool, error) {
	if !stream {
		var message anthropicMessage
		if json.Unmarshal(data, &message) != nil {
			return false, ErrProtocol
		}
		if err := checkEvent(message.eventError, name); err != nil {
			return false, err
		}
		if done, err := anthropicStop(message.StopReason); !done {
			return false, err
		}
		return true, p.anthropicBlocks(message.Content)
	}
	var chunk struct {
		eventError
		Index        int              `json:"index"`
		Message      anthropicMessage `json:"message"`
		ContentBlock textBlock        `json:"content_block"`
		Delta        struct {
			textBlock
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
	}
	if json.Unmarshal(data, &chunk) != nil {
		return false, ErrProtocol
	}
	if err := checkEvent(chunk.eventError, name); err != nil {
		return false, err
	}
	switch eventType(chunk.Type, name) {
	case "message_start":
		return false, p.anthropicBlocks(chunk.Message.Content)
	case "content_block_start":
		return false, p.anthropicBlock(chunk.Index, chunk.ContentBlock)
	case "content_block_delta":
		if text, known := p.textBlocks[chunk.Index]; chunk.Delta.Type == "text_delta" && (!known || text) {
			return false, p.add(chunk.Delta.Text)
		}
	case "message_delta":
		if chunk.Delta.StopReason != "" {
			p.stopReason = chunk.Delta.StopReason
		}
	case "message_stop":
		return anthropicStop(p.stopReason)
	}
	return false, nil
}

func (p *textParser) anthropicBlocks(blocks []textBlock) error {
	for index, block := range blocks {
		if err := p.anthropicBlock(index, block); err != nil {
			return err
		}
	}
	return nil
}

func (p *textParser) anthropicBlock(index int, block textBlock) error {
	if p.textBlocks == nil {
		p.textBlocks = make(map[int]bool)
	}
	p.textBlocks[index] = block.Type == "text"
	if block.Type == "text" {
		return p.add(block.Text)
	}
	return nil
}

func anthropicStop(reason string) (bool, error) {
	switch reason {
	case "end_turn", "stop_sequence":
		return true, nil
	case "max_tokens":
		return false, ErrTokenLimit
	case "refusal":
		return false, ErrRefused
	default:
		return false, ErrIncompleteResponse
	}
}

func eventType(kind, name string) string {
	if kind == "" {
		return name
	}
	return kind
}
