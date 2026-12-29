package vim

import (
	"reflect"
	"testing"
)

func TestVimSearchPreview(t *testing.T) {
	var s Session
	frame := Frame{Text: memoryText("foo Foo FOO"), Primary: caret(4)}
	if _, err := s.applyEx("set incsearch ignorecase smartcase hlsearch"); err != nil {
		t.Fatal(err)
	}
	submitVimSearch(t, &s, "/", "Foo")
	s.Finish(Result{Success: true, SearchDone: true, Match: &Match{Start: 4, End: 7}})
	before := s.Status()
	feedText(t, &s, "?")
	if s.PreviewSearch(frame) != nil {
		t.Fatal("empty draft should not start a search")
	}
	s.SetPromptText("foo")
	lower := s.PreviewSearch(frame)
	s.SetPromptText("Foo")
	upper := s.PreviewSearch(frame)
	s.CancelPrompt()
	if !reflect.DeepEqual(s.Status(), before) {
		t.Fatalf("draft changed session: %+v, was %+v", s.Status(), before)
	}
	if match, err := lower(t.Context()); err != nil || match != (Match{0, 3, false}) {
		t.Fatalf("lowercase backward preview = %+v, %v", match, err)
	}
	if match, err := upper(t.Context()); err != nil || match != (Match{4, 7, true}) {
		t.Fatalf("uppercase backward preview = %+v, %v", match, err)
	}
	feedText(t, &s, ":")
	s.SetPromptText("set noincsearch incsearch?")
	if s.PreviewSearch(frame) != nil {
		t.Fatal("Ex prompt enabled search preview")
	}
	if _, err := s.applyEx(s.Status().PromptText); err != nil || s.Status().Message.Args[0] != "noincsearch" {
		t.Fatalf("noincsearch = %+v, %v", s.Status(), err)
	}
	s.CancelPrompt()
	feedText(t, &s, "/")
	s.SetPromptText("foo")
	if s.PreviewSearch(frame) != nil {
		t.Fatal("noincsearch still previewed")
	}
}
