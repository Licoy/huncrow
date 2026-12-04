package commitmsg

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/llm"
)

func testCommitOptions(t *testing.T) {
	repo := newDraftRepo(t, "scope")
	putDraftFile(t, repo, "tracked.txt", "content from initial commit\n")
	commitDraftFixture(t, repo, "initial commit")
	putDraftFile(t, repo, "tracked.txt", "updated tracked content\n")
	putDraftFile(t, repo, "untracked.txt", "untracked content\n")
	targets := []gitmulti.Target{{Repo: repo}}
	for _, tc := range []struct {
		name, material, excluded string
		options                  gitx.CommitOptions
	}{
		{"commit all", "+updated tracked content", "untracked content", gitx.CommitOptions{All: true}},
		{"amend message only", "+content from initial commit", "updated tracked content", gitx.CommitOptions{Amend: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft, err := Generate(t.Context(), Request{Targets: targets, Options: tc.options},
				textBackendFunc(func(_ context.Context, in PromptInput) (string, error) {
					assertPromptText(t, in.User, []string{tc.material}, []string{tc.excluded, "untracked.txt"})
					return "fix: change tracked file", nil
				}))
			if err != nil || draft.Message != "fix: change tracked file" {
				t.Fatalf("draft = %+v, error = %v", draft, err)
			}
		})
	}
}

func testNoPartialDraft(t *testing.T, repo *gitx.Repo) {
	req := Request{Targets: []gitmulti.Target{{Repo: repo}}}
	for _, cause := range []error{llm.ErrEmptyText, &llm.APIError{Status: 400, Message: "raw diff or model reply"}} {
		calls := 0
		draft, err := Generate(t.Context(), req, textBackendFunc(func(context.Context, PromptInput) (string, error) {
			calls++
			return "half a generated message", cause
		}))
		if calls != 1 || !reflect.DeepEqual(draft, Draft{}) || !errors.Is(err, cause) ||
			strings.Contains(err.Error(), "raw diff or model reply") {
			t.Fatalf("calls = %d, draft = %+v, error = %v", calls, draft, err)
		}
		if cause == llm.ErrEmptyText && (!errors.Is(err, ErrEmptyOutput) || !errors.Is(err, ErrInvalidOutput)) {
			t.Fatalf("empty response error lost commitmsg classification: %v", err)
		}
	}
}

func checkExactPromptBudget(t *testing.T, material []repoMaterial) {
	t.Helper()
	prompt, err := buildPrompt(material, "x")
	if err != nil {
		t.Fatal(err)
	}
	custom := strings.Repeat("x", 1+MaxPromptBytes-len(prompt.System)-len(prompt.User))
	prompt, err = buildPrompt(material, custom)
	if err != nil || len(prompt.System)+len(prompt.User) != MaxPromptBytes {
		t.Fatalf("prompt bytes = %d, error = %v", len(prompt.System)+len(prompt.User), err)
	}
	if _, err := buildPrompt(material, custom+"x"); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("over budget by one byte: %v", err)
	}
}

func testUnlistedCoverage(t *testing.T) {
	repo := newDraftRepo(t, "many-files")
	for i := range 200 {
		putDraftFile(t, repo, fmt.Sprintf("%03d-%s.min.js", i, strings.Repeat("x", 210)), "generated content\n")
	}
	stageDraftFiles(t, repo)
	req := Request{Targets: []gitmulti.Target{{Repo: repo}}}
	draft, err := Generate(t.Context(), req, textBackendFunc(func(_ context.Context, prompt PromptInput) (string, error) {
		assertPromptText(t, prompt.User, []string{"Files: 200"}, []string{"generated content", "unlisted: 0"})
		return "chore: refresh generated assets", nil
	}))
	if err != nil || len(draft.Coverage) != 1 {
		t.Fatalf("draft = %+v, error = %v", draft, err)
	}
	got := draft.Coverage[0]
	if got.Files != 200 || got.Unlisted == 0 || got.SummaryOnly+got.Unlisted != got.Files || got.Partial != 0 {
		t.Fatalf("coverage = %+v", got)
	}
}
