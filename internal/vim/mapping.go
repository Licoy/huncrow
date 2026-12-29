package vim

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/keymap"
)

// Mapping binds literal text in one Vim mode. Values can be shared by goroutines.
type Mapping struct {
	Mode    string `json:"mode"`
	From    string `json:"from"`
	Command string `json:"command,omitempty"`
	To      string `json:"to,omitempty"`
}

var mappingModes = map[string]Mode{"normal": Normal, "insert": Insert, "visual": Visual, "visualLine": VisualLine}

// ValidateMappings rejects ambiguous bindings regardless of file order.
func ValidateMappings(mappings []Mapping) error {
	for i, m := range mappings {
		mode, ok := mappingModes[m.Mode]
		if !ok {
			return fmt.Errorf("[%d].mode: unknown Vim mode %q", i, m.Mode)
		}
		if !literalKeys(m.From) || mode != Insert && m.From[0] >= '1' && m.From[0] <= '9' {
			return fmt.Errorf("[%d].from: expected printable keys without a leading count, got %q", i, m.From)
		}
		if mode != Insert && !replayablePrefix(m) {
			return fmt.Errorf("[%d].from: prefix of %q changes mode, opens a prompt or edits the buffer", i, m.From)
		}
		if (m.Command == "") == (m.To == "") {
			return fmt.Errorf("[%d]: expected exactly one of command or to", i)
		}
		if m.To != "" {
			if err := m.validateSequence(); err != nil {
				return fmt.Errorf("[%d].to: %w", i, err)
			}
		} else if !keymap.VimEditorAction(m.Command) {
			return fmt.Errorf("[%d].command: unknown editor action %q", i, m.Command)
		}
		for j, other := range mappings[:i] {
			if other.Mode != m.Mode {
				continue
			}
			if m.From == other.From {
				return fmt.Errorf("[%d].from: duplicate %q in %s, already bound at [%d]", i, m.From, m.Mode, j)
			}
			if strings.HasPrefix(m.From, other.From) || strings.HasPrefix(other.From, m.From) {
				return fmt.Errorf("[%d].from: ambiguous prefix %q and [%d] %q in %s", i, m.From, j, other.From, m.Mode)
			}
		}
	}
	return nil
}

// A timeout may replay the partial sequence before more text arrives.
// Never enter Insert, open a prompt or edit a document on a timer.
func replayablePrefix(m Mapping) bool {
	s := Session{mode: mappingModes[m.Mode]}
	_, last := utf8.DecodeLastRuneInString(m.From)
	for _, r := range m.From[:len(m.From)-last] {
		req, _ := s.Feed(Key{Text: string(r)})
		if s.promptKind != PromptNone || req.Kind != RequestNone && req.Kind != RequestMove || req.Motion == MotionMatchPair {
			return false
		}
		if s.message.Code == NoPreviousSearch {
			return false // A previous query would start asynchronous work.
		}
		if s.message.Severity == SeverityError && s.message.Code != NoPreviousCharFind {
			break // A leader unknown to native Vim stops replay.
		}
	}
	return true
}

func literalKeys(keys string) bool {
	return keys != "" && utf8.ValidString(keys) && strings.IndexFunc(keys, func(r rune) bool {
		return !unicode.IsPrint(r) || r == '<' || r == '>'
	}) < 0
}

// MappingPrefix is the unconsumed part of PendingKeys after any count.
func (s *Session) MappingPrefix() string { return s.pending.mapping }

// TakeMappingPrefix detaches buffered keys for native replay, keeping the count.
func (s *Session) TakeMappingPrefix() string {
	prefix := s.pending.mapping
	s.pending.keys = strings.TrimSuffix(s.pending.keys, prefix)
	s.pending.mapping = ""
	return prefix
}

// MapText matches a single typed character at a command boundary. Arguments
// (e.g. the second key of f or r) and operator tails belong to the Vim parser.
// An empty, handled mapping means the key is pending or was rejected.
func (s *Session) MapText(text string, mappings []Mapping) (Mapping, bool) {
	if s.promptKind != PromptNone || s.pending.awaiting != AwaitingNone || utf8.RuneCountInString(text) != 1 {
		return Mapping{}, false
	}
	if s.pending.count != 0 && s.pending.mapping == "" && text == "0" {
		return Mapping{}, false
	}
	keys := s.pending.mapping + text
	for _, m := range mappings {
		if mode, ok := mappingModes[m.Mode]; !ok || mode != s.mode || !strings.HasPrefix(m.From, keys) {
			continue
		}
		if m.From != keys {
			s.pending.keys += text
			s.pending.mapping = keys
			return Mapping{}, true
		}
		if m.Command != "" && s.pending.count != 0 {
			s.reject(UnsupportedCount, s.pending.keys+text)
			return Mapping{}, true
		}
		s.TakeMappingPrefix() // A Vim sequence inherits the typed count.
		return m, true
	}
	return Mapping{}, false
}
