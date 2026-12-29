package vim

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestVimHighlightQuery(t *testing.T) {
	var s Session
	if _, err := s.applyEx("set ignorecase smartcase hlsearch"); err != nil {
		t.Fatal(err)
	}
	submitVimSearch(t, &s, "/", "kk")
	query := s.HighlightQuery()
	if _, err := s.applyEx("set noignorecase"); err != nil {
		t.Fatal(err)
	}
	const text memoryText = "Kkk\nKk\u0301 kk"
	var hits []Span
	for hit, err := range query.Matches(t.Context(), text, LineRange{0, 1}) {
		if err != nil {
			t.Fatal(err)
		}
		hits = append(hits, hit)
	}
	if !slices.Equal(hits, []Span{{0, 4}, {3, 5}, {11, 13}}) {
		t.Fatalf("folded, overlapping and grapheme-aligned ranges = %v", hits)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	seen := 0
	for _, err := range query.Matches(ctx, text, LineRange{0, 1}) {
		if err != nil {
			if seen != 1 || !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation after %d matches = %v", seen, err)
			}
			return
		}
		seen++
		cancel()
	}
	t.Fatal("highlight scan missed cancellation")
}
