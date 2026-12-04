package commitmsg

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

func parseOutput(raw string) (string, error) {
	if len(raw) > MaxRawOutputBytes || strings.ContainsRune(raw, 0) {
		return "", ErrInvalidOutput
	}
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	message := outputMessage(text)
	if message == "" {
		return "", ErrEmptyOutput
	}
	if len(message) > MaxRawOutputBytes || strings.ContainsRune(message, 0) {
		return "", ErrInvalidOutput
	}
	return message, nil
}

func outputMessage(text string) string {
	plain := stripIntro(text)
	block, fenced := stripFence(plain)
	if !fenced {
		if message, ok := jsonMessage(text); ok {
			return message
		}
		return plainMessage(plain)
	}
	if message, ok := jsonMessage(block); ok {
		return message
	}
	if plain == text {
		block = stripIntro(block)
	}
	return normalizeMessage(block)
}

func stripFence(text string) (string, bool) {
	open, rest, found := strings.Cut(text, "\n")
	if !found {
		return "", false
	}
	open = strings.TrimSpace(open)
	info := strings.TrimLeft(open, "`")
	marker := open[:len(open)-len(info)]
	if len(marker) < 3 {
		return "", false
	}
	switch strings.ToLower(strings.TrimSpace(info)) {
	case "", "json", "text", "gitcommit":
	default:
		return "", false
	}
	// A commit body can itself contain fenced examples with the same marker.
	end, offset := -1, 0
	for line := range strings.SplitSeq(rest, "\n") {
		if strings.TrimSpace(line) == marker {
			end = offset
		}
		offset += len(line) + 1
	}
	if end < 0 {
		return "", false
	}
	return strings.TrimSpace(rest[:end]), true
}

func jsonMessage(text string) (string, bool) {
	for {
		start := strings.IndexByte(text, '{')
		if start < 0 {
			return "", false
		}
		candidate := text[start:]
		text = candidate[1:]
		decoder := json.NewDecoder(strings.NewReader(candidate))
		var fields map[string]json.RawMessage
		if err := decoder.Decode(&fields); err != nil {
			continue
		}
		var subject *string
		if err := json.Unmarshal(fields["subject"], &subject); err != nil || subject == nil {
			continue
		}
		var body string
		if raw, ok := fields["body"]; ok {
			// The body is optional, even when the model sends an unexpected type.
			if err := json.Unmarshal(raw, &body); err != nil {
				body = ""
			}
		}
		return normalizeMessage(joinBody(*subject, body)), true
	}
}

func plainMessage(text string) string {
	for text != "" {
		last := strings.LastIndexByte(text, '\n')
		if !isOutro(text[last+1:]) {
			break
		}
		text = strings.TrimSpace(text[:max(last, 0)])
	}
	return normalizeMessage(text)
}

func stripIntro(text string) string {
	head, rest, _ := strings.Cut(text, "\n")
	label := head
	if colon := strings.IndexAny(head, ":："); colon >= 0 {
		_, width := utf8.DecodeRuneInString(head[colon:])
		label, rest = head[:colon], text[colon+width:]
	}
	rest = strings.TrimSpace(rest)
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "提交信息", "提交訊息", "以下是提交信息", "以下是提交訊息", "以下是建议的提交信息", "以下是推荐的提交信息",
		"commit message", "suggested commit message", "here is the message",
		"here is the commit message", "here's the commit message", "here is a commit message",
		"here's a commit message", "here is your commit message", "here's your commit message",
		"here is a suggested commit message", "here's a suggested commit message":
		if rest != "" {
			return rest
		}
	case "result":
		if strings.HasPrefix(rest, "```") {
			return rest
		}
	}
	return text
}

func isOutro(line string) bool {
	line = strings.ToLower(strings.TrimSpace(line))
	switch strings.TrimRight(line, ".!。！") {
	case "hope this helps", "i hope this helps", "希望这有帮助", "希望对你有帮助", "以上是建议的提交信息":
		return true
	}
	return strings.HasPrefix(line, "let me know if ")
}

func normalizeMessage(text string) string {
	text = strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n")
	subject, body, _ := strings.Cut(text, "\n")
	return joinBody(subject, body)
}

func joinBody(first, second string) string {
	first, second = strings.TrimSpace(first), strings.TrimSpace(second)
	switch {
	case first == "":
		return second
	case second == "":
		return first
	default:
		return first + "\n\n" + second
	}
}
