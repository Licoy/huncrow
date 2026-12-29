package vim

import "strings"

// Action is an application intent from a complete Ex command.
type Action uint8

const (
	ActionNone Action = iota
	Save
	Close
	SaveAndClose
	Redo
)

// ParseEx validates the entire text after the colon and returns the host
// action. Session-local commands require no action from the host.
func ParseEx(text string) (Action, error) {
	var s Session
	return s.applyEx(text)
}

func (s *Session) applyEx(text string) (Action, error) {
	command := strings.TrimSpace(text)
	switch command {
	case "":
		return ActionNone, nil
	case "w":
		return Save, nil
	case "q":
		return Close, nil
	case "wq":
		return SaveAndClose, nil
	case "noh", "nohlsearch":
		s.options.hidden = true
		s.message = Message{}
		return ActionNone, nil
	case "redo":
		return Redo, nil
	default:
		args := strings.Fields(command)
		if args[0] == "set" && !strings.ContainsAny(command, "\r\n") {
			return ActionNone, s.setOptions(args[1:])
		}
		return ActionNone, commandError(UnknownCommand, command)
	}
}
