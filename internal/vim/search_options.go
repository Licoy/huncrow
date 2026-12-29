package vim

import (
	"strings"
	"unicode"
)

// OptionValues carries the literal Vim option names printed by :set.
const OptionValues MessageCode = "OptionValues"

type searchOptions struct {
	ignoreCase bool
	smartCase  bool
	hlSearch   bool
	incSearch  bool
	hidden     bool
}

func (o searchOptions) ignoreCaseFor(query string) bool {
	return o.ignoreCase && (!o.smartCase || strings.IndexFunc(query, unicode.IsUpper) < 0)
}

// Validate the whole line against a copy so a bad argument changes nothing.
func (s *Session) setOptions(args []string) error {
	next := s.options
	if len(args) == 0 {
		args = []string{"ignorecase?", "smartcase?", "hlsearch?", "incsearch?"}
	}
	var values []string
	for _, arg := range args {
		name, query := strings.CutSuffix(arg, "?")
		name, disable := strings.CutPrefix(name, "no")
		var value *bool
		switch name {
		case "ignorecase":
			value = &next.ignoreCase
		case "smartcase":
			value = &next.smartCase
		case "incsearch":
			value = &next.incSearch
		case "hlsearch":
			value = &next.hlSearch
			if !query {
				next.hidden = false
			}
		default:
			return commandError(UnsupportedArgument, arg)
		}
		if query {
			if !*value {
				name = "no" + name
			}
			values = append(values, name)
		} else {
			*value = !disable
		}
	}
	s.options, s.message = next, Message{}
	if len(values) != 0 {
		s.message = Message{Code: OptionValues, Args: []string{strings.Join(values, " ")}}
	}
	return nil
}
