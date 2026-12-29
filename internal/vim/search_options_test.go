package vim

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestVimSetSearchOptions(t *testing.T) {
	view := newEditView(editState{text: "foo"}, nil)
	view.readOnly = true
	s := &view.session
	for _, step := range []struct {
		command, query string
		code           MessageCode
	}{
		{"set smartcase?", "nosmartcase", OptionValues},
		{"set ignorecase\tsmartcase smartcase? ignorecase?", "smartcase ignorecase", OptionValues},
		{"set noignorecase wrong", "", UnsupportedArgument},
		{"set ignorecase?", "ignorecase", OptionValues},
		{"set nosmartcase\nnoignorecase", "", UnknownCommand},
		{"set nosmartcase smartcase?", "nosmartcase", OptionValues},
		{"set noignorecase", "", ""},
		{"set ignorecase? smartcase?", "noignorecase nosmartcase", OptionValues},
		{"set ignorecase smartcase", "", ""},
	} {
		feedText(t, s, ":")
		s.SetPromptText(step.command)
		req, _ := s.SubmitPrompt()
		err := s.Execute(req, Host{Editor: view})
		msg := s.Status().Message
		if msg.Code != step.code || (err != nil) != (msg.Severity == SeverityError) {
			t.Fatalf(":%s = %+v, %v", step.command, msg, err)
		}
		if step.code == OptionValues && !slices.Equal(msg.Args, []string{step.query}) {
			t.Fatalf(":%s returned %q, want %q", step.command, msg.Args, step.query)
		}
	}
	if !s.options.ignoreCase || !s.options.smartCase || (Session{}).options != (searchOptions{}) {
		t.Fatal("options should only apply to the current session")
	}
	s.Reset()
	if s.options != (searchOptions{}) {
		t.Fatal("reset kept search options")
	}
}

func TestVimSmartCaseNavigation(t *testing.T) {
	view := newEditView(editState{text: "x foo Foo FOO"}, nil)
	s := &view.session
	host := Host{Editor: view, Search: func(_ Frame, compute func(context.Context) (SearchResult, error), publish func(SearchResult, error)) {
		publish(compute(t.Context()))
	}}
	for _, step := range []struct {
		command string
		head    int
	}{
		{":set ignorecase smartcase", 0},
		{"/foo", 2}, {"n", 6}, {"n", 10}, {"2N", 2},
		{"/Foo", 6}, {"n", 6}, {"N", 6},
		{"?foo", 2}, {"n", 10}, {"N", 2},
		{":set noignorecase", 2}, {"n", 2},
		{":set ignorecase nosmartcase", 2}, {"?Foo", 10}, {"n", 6},
	} {
		cmd := step.command
		var req Request
		switch cmd[0] {
		case ':':
			req = Request{Kind: RequestAction, PromptText: cmd[1:]}
		case '/', '?':
			req = submitVimSearch(t, s, cmd[:1], cmd[1:])
		default:
			req = feedText(t, s, strings.Split(cmd, "")...)
		}
		if err := s.Execute(req, host); err != nil || s.Status().Message.Code != "" || view.state.selection != caret(step.head) {
			t.Fatalf("%s = %v, %+v, head %d, want %d", cmd, err, s.Status(), view.state.selection.Head, step.head)
		}
	}
}

func TestVimCaseFoldOffsets(t *testing.T) {
	options := searchOptions{ignoreCase: true, smartCase: true}
	for _, tc := range []struct {
		text memoryText
		req  SearchRequest
		want Match
	}{
		{"xK k", SearchRequest{"k", Forward, 0, 3}, Match{1, 4, true}},
		{"xK k", SearchRequest{"k", Backward, 0, 1}, Match{5, 6, true}},
		{"KKk", SearchRequest{"kk", Backward, 5, 1}, Match{3, 7, false}},
		{"xſa sa", SearchRequest{"sa", Forward, 0, 1}, Match{1, 4, false}},
		{"xΣ ς σ", SearchRequest{"σ", Forward, 0, 2}, Match{4, 6, false}},
		{"xσ ς Σ", SearchRequest{"Σ", Forward, 0, 1}, Match{7, 9, false}},
		{"xE\u0301 E", SearchRequest{"e", Forward, 0, 1}, Match{5, 6, false}},
		{"x👩‍💻💻", SearchRequest{"💻", Forward, 0, 1}, Match{12, 16, false}},
	} {
		got, err := options.findLiteral(t.Context(), tc.text, tc.req)
		if got != tc.want || err != nil {
			t.Fatalf("%q in %q = %+v, %v, want %+v", tc.req.Query, tc.text, got, err, tc.want)
		}
	}
}
