package commitmsg

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
)

func testErrorClassification(t *testing.T) {
	for _, group := range []struct {
		kind ErrorKind
		errs []error
	}{
		{ErrKindUnknown, []error{errors.New("unknown"), acp.ErrClosed, &acp.RPCError{Code: -32001}}},
		{ErrKindNotConfigured, []error{ErrAIDisabled, ErrNotConfigured, ErrProviderMissing, ErrModelMissing,
			ErrProviderFormat, ErrProviderThoughtLevel,
			llm.ErrModelRequired, llm.ErrBaseURL, llm.ErrSecretNotFound, llm.ErrKeyStoreUnavailable,
			agents.ErrOptionUnavailable, acp.ErrUnsupportedVersion, &UnavailableAgentError{Status: agents.NeedsNode}}},
		{ErrKindAuthRequired, []error{&agents.AuthRequiredError{}, &acp.RPCError{Code: -32000},
			&llm.APIError{Status: 401}, &llm.APIError{Status: 403}}},
		{ErrKindNetwork, []error{&llm.APIError{}, &llm.APIError{Status: 400}, &llm.APIError{Status: 429},
			&llm.APIError{Status: 503}, &netproxy.Error{Kind: netproxy.KindNetwork},
			&net.DNSError{Err: "name lookup failed"}}},
		{ErrKindTimeout, []error{context.DeadlineExceeded, llm.ErrTimeout, &net.DNSError{IsTimeout: true}}},
		{ErrKindNoChanges, []error{gitx.ErrNoCommitChanges}},
		{ErrKindGit, []error{ErrInputTooLarge, gitmulti.ErrNoRepo, gitx.ErrConflicts, gitx.ErrNoCommits, gitx.ErrNotRepo,
			&gitReadError{cause: errors.New("git failed")}}},
		{ErrKindBadOutput, []error{ErrEmptyOutput, ErrInvalidOutput, llm.ErrRefused, llm.ErrTokenLimit,
			llm.ErrEmptyText, llm.ErrTextTooLarge, llm.ErrResponseTooLarge, llm.ErrIncompleteResponse, llm.ErrProtocol,
			agents.ErrUnexpectedTool, agents.ErrEmptyText, agents.ErrTextTooLarge,
			&agents.TurnStoppedError{Reason: acp.StopRefusal}, &agents.TurnStoppedError{Reason: acp.StopMaxTokens}}},
		{ErrKindCanceled, []error{context.Canceled}},
	} {
		for _, cause := range group.errs {
			err := fmt.Errorf("wrapper: %w", cause)
			if got := ClassifyError(err); got != group.kind {
				t.Errorf("%v: kind = %d, want %d", err, got, group.kind)
			}
		}
	}
	if ClassifyError(nil) != ErrKindUnknown || ErrorDetail(nil) != "" {
		t.Error("unexpected classification or detail for nil")
	}
	testErrorDetails(t)
}

func testErrorDetails(t *testing.T) {
	const sensitive = "sensitive material"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{ErrAIDisabled, "AI is disabled"},
		{ErrNotConfigured, "No commit message generation target is configured"},
		{ErrProviderMissing, "The configured provider no longer exists"},
		{ErrModelMissing, "No model is configured for the provider"},
		{ErrProviderFormat, "The provider API format is invalid"},
		{ErrProviderThoughtLevel, "The provider thought level is invalid"},
		{llm.ErrBaseURL, "The provider base URL is invalid"},
		{llm.ErrSecretNotFound, "The provider API key is missing"},
		{llm.ErrKeyStoreUnavailable, "The system key store is unavailable"},
		{agents.ErrOptionUnavailable, "The selected model or thought level is unavailable"},
		{acp.ErrUnsupportedVersion, "The agent uses an unsupported ACP version"},
		{&UnavailableAgentError{AgentID: sensitive, Status: agents.MissingCLI}, "The agent CLI is missing"},
		{&UnavailableAgentError{Status: agents.MissingAdapter}, "The agent ACP adapter is missing"},
		{&UnavailableAgentError{Status: agents.NeedsNode}, "The agent requires Node.js"},
		{&UnavailableAgentError{Status: agents.Disabled}, "The selected agent is disabled"},
		{&UnavailableAgentError{Status: agents.Invalid}, "The selected agent configuration is invalid"},
		{&UnavailableAgentError{}, "The selected agent is unavailable"},
		{&acp.RPCError{Code: -32000, Message: sensitive}, "The ACP agent requires sign-in"},
		{&llm.APIError{Status: 429, Message: "Rate limit\r\nexceeded."}, "HTTP 429 · rate limit exceeded"},
		{&llm.APIError{Status: 400, Message: sensitive}, "HTTP 400"},
		{&llm.APIError{Status: 503, Message: strings.Repeat(sensitive, 500)}, "HTTP 503"},
		{&llm.APIError{Status: 503, Message: "service unavailable", Truncated: true}, "HTTP 503"},
		{&llm.APIError{}, "Provider request failed"},
		{&netproxy.Error{Kind: sensitive, Field: sensitive}, "Network proxy request failed"},
		{&netproxy.Error{Kind: netproxy.KindAuth, StatusCode: 407}, "Proxy HTTP 407"},
		{&gitReadError{cause: errors.New(sensitive)}, ""},
		{ErrInputTooLarge, "Commit changes or prompt exceed the input budget"},
		{context.Canceled, ""},
	} {
		if got := ErrorDetail(fmt.Errorf("%s: %w", sensitive, tc.err)); got != tc.want || strings.ContainsAny(got, "\r\n") {
			t.Errorf("%T: detail = %q, want %q", tc.err, got, tc.want)
		}
	}
}
