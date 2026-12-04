package commitmsg

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
)

// ErrorKind groups failures by the action available to the caller.
type ErrorKind int

const (
	ErrKindUnknown ErrorKind = iota
	ErrKindNotConfigured
	ErrKindAuthRequired
	ErrKindNetwork
	ErrKindTimeout
	ErrKindNoChanges
	ErrKindGit
	ErrKindBadOutput
	ErrKindCanceled
)

var (
	ErrAIDisabled      = errors.New("commitmsg: AI is disabled")
	ErrNotConfigured   = errors.New("commitmsg: no commit message generation target is configured")
	ErrProviderMissing = errors.New("commitmsg: selected provider does not exist")
	ErrModelMissing    = errors.New("commitmsg: no provider model is configured")
	ErrInputTooLarge   = errors.New("commitmsg: commit draft exceeds the input budget")
	ErrInvalidOutput   = errors.New("commitmsg: invalid commit message output")

	// ErrProviderFormat also matches ErrNotConfigured.
	ErrProviderFormat = fmt.Errorf("%w: invalid provider API format", ErrNotConfigured)
	// ErrProviderThoughtLevel also matches ErrNotConfigured.
	ErrProviderThoughtLevel = fmt.Errorf("%w: invalid provider thought level", ErrNotConfigured)

	// ErrEmptyOutput also matches ErrInvalidOutput.
	ErrEmptyOutput = fmt.Errorf("%w: empty commit message", ErrInvalidOutput)
)

type gitReadError struct {
	index int
	cause error
}

func (e *gitReadError) Error() string {
	return fmt.Sprintf("commitmsg: could not read changes from repository %d", e.index)
}

func (e *gitReadError) Unwrap() error { return e.cause }

type textGenerationError struct{ cause error }

func (e textGenerationError) Error() string {
	if detail := ErrorDetail(e.cause); detail != "" {
		return "commitmsg: text generation failed (" + detail + ")"
	}
	return "commitmsg: text generation failed"
}

func (e textGenerationError) Unwrap() error { return e.cause }

func wrapBackendError(err error) error {
	if isAny(err, agents.ErrEmptyText, llm.ErrEmptyText) {
		err = errors.Join(ErrEmptyOutput, err)
	}
	return textGenerationError{cause: err}
}

// ClassifyError maps a generation or target resolution error without losing
// the original error chain.
func ClassifyError(err error) ErrorKind {
	switch {
	case isAny(err, context.DeadlineExceeded, llm.ErrTimeout):
		return ErrKindTimeout
	case errors.Is(err, context.Canceled):
		return ErrKindCanceled
	case errors.Is(err, gitx.ErrNoCommitChanges):
		return ErrKindNoChanges
	case isAny(err, gitmulti.ErrNoRepo, ErrInputTooLarge, gitx.ErrNoCommits, gitx.ErrConflicts, gitx.ErrNotRepo):
		return ErrKindGit
	case isConfigurationError(err):
		return ErrKindNotConfigured
	case isOutputError(err):
		return ErrKindBadOutput
	}
	return classifyTypedError(err)
}

func isAny(err error, candidates ...error) bool {
	for _, candidate := range candidates {
		if errors.Is(err, candidate) {
			return true
		}
	}
	return false
}

func isConfigurationError(err error) bool {
	var unavailable *UnavailableAgentError
	return isAny(err, ErrAIDisabled, ErrNotConfigured, ErrProviderMissing, ErrModelMissing,
		llm.ErrBaseURL, llm.ErrModelRequired, llm.ErrSecretNotFound, llm.ErrKeyStoreUnavailable,
		agents.ErrOptionUnavailable, acp.ErrUnsupportedVersion) || errors.As(err, &unavailable)
}

func isOutputError(err error) bool {
	var stopped *agents.TurnStoppedError
	return isAny(err, ErrInvalidOutput, agents.ErrEmptyText, agents.ErrTextTooLarge, agents.ErrUnexpectedTool,
		llm.ErrEmptyText, llm.ErrTextTooLarge, llm.ErrResponseTooLarge, llm.ErrRefused,
		llm.ErrIncompleteResponse, llm.ErrProtocol) || errors.As(err, &stopped)
}

func classifyTypedError(err error) ErrorKind {
	var gitErr *gitReadError
	var authErr *agents.AuthRequiredError
	var apiErr *llm.APIError
	var proxyErr *netproxy.Error
	var netErr net.Error
	switch {
	case errors.As(err, &gitErr):
		return ErrKindGit
	case errors.As(err, &authErr), acp.IsAuthRequired(err):
		return ErrKindAuthRequired
	case errors.As(err, &apiErr):
		if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden {
			return ErrKindAuthRequired
		}
		return ErrKindNetwork
	case errors.As(err, &proxyErr):
		return ErrKindNetwork
	case errors.As(err, &netErr):
		if netErr.Timeout() {
			return ErrKindTimeout
		}
		return ErrKindNetwork
	default:
		return ErrKindUnknown
	}
}

// ErrorDetail returns one display-safe line. It omits arbitrary error strings
// because process and server diagnostics can echo prompts or credentials.
func ErrorDetail(err error) string {
	switch kind := ClassifyError(err); kind {
	case ErrKindNotConfigured:
		return configurationDetail(err)
	case ErrKindAuthRequired, ErrKindNetwork:
		return remoteDetail(err, kind == ErrKindAuthRequired)
	case ErrKindGit:
		if errors.Is(err, ErrInputTooLarge) {
			return "Commit changes or prompt exceed the input budget"
		}
	}
	return ""
}

func configurationDetail(err error) string {
	var unavailable *UnavailableAgentError
	switch {
	case errors.Is(err, ErrAIDisabled):
		return "AI is disabled"
	case errors.Is(err, ErrProviderMissing):
		return "The configured provider no longer exists"
	case isAny(err, ErrModelMissing, llm.ErrModelRequired):
		return "No model is configured for the provider"
	case errors.Is(err, llm.ErrBaseURL):
		return "The provider base URL is invalid"
	case errors.Is(err, ErrProviderFormat):
		return "The provider API format is invalid"
	case errors.Is(err, ErrProviderThoughtLevel):
		return "The provider thought level is invalid"
	case errors.Is(err, llm.ErrSecretNotFound):
		return "The provider API key is missing"
	case errors.Is(err, llm.ErrKeyStoreUnavailable):
		return "The system key store is unavailable"
	case errors.Is(err, agents.ErrOptionUnavailable):
		return "The selected model or thought level is unavailable"
	case errors.Is(err, acp.ErrUnsupportedVersion):
		return "The agent uses an unsupported ACP version"
	case errors.As(err, &unavailable):
		return unavailableDetail(unavailable.Status)
	default:
		return "No commit message generation target is configured"
	}
}

func unavailableDetail(status agents.Status) string {
	switch status {
	case agents.MissingCLI:
		return "The agent CLI is missing"
	case agents.MissingAdapter:
		return "The agent ACP adapter is missing"
	case agents.NeedsNode:
		return "The agent requires Node.js"
	case agents.Disabled:
		return "The selected agent is disabled"
	case agents.Invalid:
		return "The selected agent configuration is invalid"
	default:
		return "The selected agent is unavailable"
	}
}

func remoteDetail(err error, authRequired bool) string {
	var apiErr *llm.APIError
	var proxyErr *netproxy.Error
	switch {
	case errors.As(err, &apiErr):
		return apiDetail(apiErr)
	case errors.As(err, &proxyErr):
		if proxyErr.StatusCode != 0 {
			return fmt.Sprintf("Proxy HTTP %d", proxyErr.StatusCode)
		}
		return "Network proxy request failed"
	case authRequired:
		return "The ACP agent requires sign-in"
	default:
		return ""
	}
}

func apiDetail(err *llm.APIError) string {
	status := "Provider request failed"
	if err.Status != 0 {
		status = fmt.Sprintf("HTTP %d", err.Status)
	}
	if err.Truncated || len(err.Message) > 100 {
		return status
	}
	// Only known short reasons can be displayed. Even a short arbitrary
	// message may contain a diff, custom authorization header, or reply.
	switch detail := strings.ToLower(strings.TrimRight(err.Detail(), ".!")); detail {
	case "unauthorized", "forbidden", "invalid api key", "invalid request", "model not found",
		"rate limited", "rate limit exceeded", "too many requests", "quota exceeded",
		"service unavailable", "overloaded", "internal server error":
		return status + " · " + detail
	default:
		return status
	}
}
