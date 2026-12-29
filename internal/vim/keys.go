package vim

import (
	"strings"
	"unicode"
)

const maxCount = 9999

var specialTokens = map[KeyKind]string{
	KeyLeft: "h", KeyDown: "j", KeyUp: "k", KeyRight: "l",
	KeyRedo: "<Redo>", KeyHalfDown: "<HalfDown>", KeyHalfUp: "<HalfUp>",
	KeyEnter: "<Enter>", KeyBackspace: "<Backspace>", KeyDelete: "<Delete>", KeyTab: "<Tab>",
}

type pendingCommand struct {
	keys          string
	mapping       string
	count         int
	operatorCount int
	countOverflow bool
	operator      Operator
	awaiting      Awaiting
	object        Object
	find          CharFind
}

func (p pendingCommand) countValue() int {
	if p.countOverflow {
		return 0
	}
	if p.count == 0 {
		return p.operatorCount
	}
	return max(p.operatorCount, 1) * p.count
}

// Feed takes at most one logical event. A consumed prefix yields an empty
// request. The host handles native input and applies complete requests.
func (s *Session) Feed(key Key) (Request, bool) {
	if s.promptKind != PromptNone {
		return s.feedPrompt(key.Kind)
	}
	if key.Kind == KeyEscape {
		return s.escape()
	}
	if s.mode == Insert || key.Kind == KeyNative {
		return Request{}, false
	}
	if req, ok := controlRequests[key.Kind]; ok {
		// A bare count belongs to the control command. An unfinished command
		// and its counts are canceled before the control command is issued.
		if s.pending.awaiting != AwaitingNone {
			s.CancelPending()
		}
		return s.complete(req)
	}
	return s.feedCommand(key)
}

func (s *Session) feedPrompt(kind KeyKind) (Request, bool) {
	switch kind {
	case KeyEnter:
		return s.SubmitPrompt()
	case KeyEscape:
		s.CancelPrompt()
		return Request{}, true
	default:
		return Request{}, false
	}
}

func (s *Session) escape() (Request, bool) {
	switch s.mode {
	case Insert:
		return s.complete(Request{Kind: RequestMode, TargetMode: Normal, Motion: MotionExitInsert})
	case Visual, VisualLine:
		s.CancelPending()
		return s.complete(Request{Kind: RequestSelect, TargetMode: Normal})
	default:
		if s.pending.keys == "" {
			return Request{}, false
		}
		s.CancelPending()
		return Request{}, true
	}
}

func (s *Session) feedCommand(key Key) (Request, bool) {
	token := commandToken(key)
	switch s.pending.awaiting {
	case AwaitingFindChar, AwaitingReplaceChar:
		return s.feedArgument(key, token)
	case AwaitingSecondG:
		if key.Kind == KeyText && token == "g" {
			return s.move(Request{Motion: MotionFirstLine})
		}
		return s.reject(UnknownCommand, s.pending.keys+token)
	case AwaitingObject:
		if key.Kind == KeyText && token == "w" {
			return s.move(Request{Object: s.pending.object})
		}
		return s.reject(UnknownCommand, s.pending.keys+token)
	}
	if key.Kind == KeyText && len(token) != 1 {
		return s.reject(UnknownCommand, s.pending.keys+token)
	}
	if len(token) == 1 && token[0] >= '0' && token[0] <= '9' && (token != "0" || s.pending.count != 0) {
		return s.addCount(token)
	}
	if motion, ok := motions[token]; ok {
		return s.move(Request{Motion: motion})
	}
	return s.feedNonMotion(token)
}

func (s *Session) addCount(digit string) (Request, bool) {
	count := s.pending.count*10 + int(digit[0]-'0')
	s.pending.keys += digit
	s.pending.count = min(count, maxCount)
	if count*max(s.pending.operatorCount, 1) > maxCount {
		s.pending.countOverflow = true
		s.message = Message{Code: CountTooLarge, Args: []string{s.pending.keys}, Severity: SeverityError}
	}
	return Request{}, true
}

func (s *Session) waitFor(token string, awaiting Awaiting) (Request, bool) {
	s.pending.keys += token
	s.pending.awaiting = awaiting
	return Request{}, true
}

func (s *Session) feedArgument(key Key, token string) (Request, bool) {
	if key.Kind != KeyText || !printableGrapheme(key.Text) {
		return s.reject(UnsupportedArgument, token)
	}
	if s.pending.awaiting == AwaitingReplaceChar {
		return s.complete(Request{Kind: RequestEdit, Edit: EditReplaceChar, CharArg: key.Text})
	}
	find := s.pending.find
	find.Char = key.Text
	req, consumed := s.move(Request{Motion: MotionFind, CharArg: find.Char, Direction: find.Direction, Till: find.Till})
	if req.Kind != RequestNone {
		s.charFind = find
	}
	return req, consumed
}

func printableGrapheme(text string) bool {
	if strings.IndexFunc(text, unicode.IsControl) >= 0 || strings.IndexFunc(text, unicode.IsPrint) < 0 {
		return false
	}
	boundaries, err := graphemeBoundaries(text)
	return err == nil && len(boundaries) == 2
}

func commandToken(key Key) string {
	if key.Kind == KeyText {
		return key.Text
	}
	return specialTokens[key.Kind]
}
