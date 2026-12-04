package app

import "strings"

// commitHistoryKey omits a final, separately spaced trailer block from the
// comparison. The original message still supplies the text shown and inserted.
func commitHistoryKey(message string) string {
	text := strings.TrimSpace(strings.ReplaceAll(message, "\r\n", "\n"))
	lines := strings.Split(text, "\n")
	start := len(lines) - 1
	for start > 0 && strings.TrimSpace(lines[start-1]) != "" {
		start--
	}
	if start == 0 {
		return text
	}
	for i, line := range lines[start:] {
		if i > 0 && strings.TrimLeft(line, " \t") != line {
			continue
		}
		key, _, ok := strings.Cut(line, ":")
		key = strings.TrimRight(key, " \t")
		if !ok || key == "" || strings.ContainsFunc(key, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
		}) {
			return text
		}
	}
	return strings.TrimSpace(strings.Join(lines[:start], "\n"))
}

func mergeCommitHistory(local, recent []string) []string {
	preferred := make(map[string]string, len(recent))
	for i := len(recent) - 1; i >= 0; i-- {
		preferred[commitHistoryKey(recent[i])] = recent[i]
	}
	seen := make(map[string]bool)
	var messages []string
	for _, group := range [2][]string{local, recent} {
		for _, msg := range group {
			key := commitHistoryKey(msg)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			messages = append(messages, nonempty(preferred[key], msg))
		}
	}
	return messages
}

func (s *commitEditorState) rememberMessage(msg string) {
	s.local = mergeCommitHistory(append([]string{msg}, s.local...), nil)
	s.local = s.local[:min(len(s.local), commitHistoryLimit)]
}

func (g *gitState) chooseCommitMessage(msg string) {
	s := &g.commitEditor
	draft, edited := g.msg, s.edited
	if s.cycle != nil {
		draft, edited = s.cycle.draft, s.cycle.edited
	}
	if draft != msg && edited {
		// An edited copy of a message must not replace the committed version.
		s.local = mergeCommitHistory([]string{draft}, s.local)
		s.local = s.local[:min(len(s.local), commitHistoryLimit)]
	}
	g.setCommitMessage(msg)
	g.focusMsg = true
}

type commitHistoryNavigation struct {
	messages []string
	row      int
	draft    string
	edited   bool
}

func (g *gitState) cycleCommitMessage(step int) {
	s := &g.commitEditor
	if s.cycle == nil {
		if step > 0 {
			return
		}
		messages := mergeCommitHistory(s.local, s.recent)
		if len(messages) == 0 {
			return
		}
		s.cycle = &commitHistoryNavigation{messages: messages, row: -1, draft: g.msg, edited: s.edited}
	}
	nav := s.cycle
	row := nav.row - step
	if row < 0 {
		g.msg, s.edited = nav.draft, nav.edited
		s.cycle = nil
		s.ai.noteDraftEdited()
		return
	}
	nav.row = min(row, len(nav.messages)-1)
	g.msg, s.edited = nav.messages[nav.row], true
	s.ai.noteDraftEdited()
}
