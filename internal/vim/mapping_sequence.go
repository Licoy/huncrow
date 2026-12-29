package vim

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

var mappingSpecialKeys = map[string]Key{
	"esc": {Kind: KeyEscape}, "space": {Text: " "}, "lt": {Text: "<"},
	"left": {Kind: KeyLeft}, "right": {Kind: KeyRight},
	"up": {Kind: KeyUp}, "down": {Kind: KeyDown},
	"c-r": {Kind: KeyRedo}, "c-d": {Kind: KeyHalfDown}, "c-u": {Kind: KeyHalfUp},
}

// Keys decodes a non-recursive target into native Vim events.
func (m Mapping) Keys() ([]Key, error) {
	var keys []Key
	for text := m.To; text != ""; {
		if text[0] == '<' {
			name, rest, found := strings.Cut(text[1:], ">")
			key, ok := mappingSpecialKeys[strings.ToLower(name)]
			if !found || !ok {
				return nil, fmt.Errorf("invalid Vim key <%s>", name)
			}
			keys = append(keys, key)
			text = rest
			continue
		}
		r, n := utf8.DecodeRuneInString(text)
		if !unicode.IsPrint(r) || r == utf8.RuneError && n == 1 {
			return nil, fmt.Errorf("invalid Vim character %q", r)
		}
		keys = append(keys, Key{Text: text[:n]})
		text = text[n:]
	}
	return keys, nil
}

// Parse before allowing any edits. Prompts and asynchronous commands finish
// the sequence because they require more input or a later host callback.
func (m Mapping) validateSequence() error {
	keys, err := m.Keys()
	if err != nil {
		return err
	}
	s := Session{mode: mappingModes[m.Mode]}
	for i, key := range keys {
		if s.mode == Insert && key.Kind == KeyText {
			continue
		}
		req, used := s.Feed(key)
		if !used && key.Kind != KeyEscape {
			return fmt.Errorf("unsupported key in %q", m.To)
		}
		switch s.message.Code {
		case "", NoPreviousCharFind, NoPreviousSearch:
			// Search and character history are only available at runtime.
		default:
			return fmt.Errorf("%s in %q", s.message.Code, m.To)
		}
		async := req.Kind == RequestSearch || req.Motion == MotionMatchPair || s.message.Code == NoPreviousSearch
		if i < len(keys)-1 && (async || s.promptKind != PromptNone) {
			return fmt.Errorf("prompt or asynchronous command must be last in %q", m.To)
		}
		switch req.Kind {
		case RequestMode, RequestSelect, RequestEdit:
			s.mode = req.TargetMode
		}
	}
	return nil
}
