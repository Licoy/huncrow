// Package llm provides text generation and tool-calling chat for custom AI endpoints.
package llm

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const (
	FormatChat      = "chat"
	FormatResponses = "responses"
	FormatAnthropic = "anthropic"
)

const (
	EffortNone   = "none"
	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
	EffortXHigh  = "xhigh"
)

const (
	DefaultMaxResponseBytes = 2 << 20
	DefaultMaxOutputBytes   = 16 << 10
	DefaultIdleTimeout      = 60 * time.Second
	DefaultAnthropicMaxTok  = 4096
	MaxModels               = 1000
	MaxAPIKeyBytes          = 2560 // MyGo Secrets.MaxSecretSize.
)

var (
	ErrBaseURL             = errors.New("llm: invalid base URL")
	ErrModelRequired       = errors.New("llm: model is required")
	ErrEmptyText           = errors.New("llm: empty generated text")
	ErrTextTooLarge        = errors.New("llm: generated text exceeds the size limit")
	ErrResponseTooLarge    = errors.New("llm: response body exceeds the size limit")
	ErrProtocol            = errors.New("llm: invalid protocol data")
	ErrIncompleteResponse  = errors.New("llm: incomplete response")
	ErrTokenLimit          = fmt.Errorf("%w: output token limit reached", ErrIncompleteResponse)
	ErrRefused             = errors.New("llm: generation refused")
	ErrTimeout             = errors.New("llm: response idle timeout")
	ErrSecretNotFound      = errors.New("llm: secret not found")
	ErrKeyStoreUnavailable = errors.New("llm: key store unavailable")
	ErrKeyCleanupFailed    = errors.New("llm: could not remove retired API key")
)

// Client can be reused concurrently once configured. Keep its fields,
// Headers, and the supplied HTTP transport configuration immutable during use.
type Client struct {
	Format           string // Empty uses FormatChat.
	BaseURL          string
	APIKey           string // Empty omits the authentication header.
	Model            string
	Headers          map[string]string
	MaxTokens        int
	LegacyMaxTokens  bool          // Use max_tokens for FormatChat.
	MaxResponseBytes int           // Zero uses DefaultMaxResponseBytes.
	MaxOutputBytes   int           // Zero uses DefaultMaxOutputBytes.
	IdleTimeout      time.Duration // Zero uses only the caller's context.
	Proxy            *netproxy.Service
	HTTP             *http.Client // Only Transport is used.
}

// TextRequest is a single pure-text generation request.
type TextRequest struct {
	System    string
	User      string
	Model     string // Overrides Client.Model when nonempty.
	Effort    string // Empty omits the effort parameter.
	MaxTokens int    // Overrides Client.MaxTokens when nonzero.
}

func (c *Client) format() string {
	if c.Format == "" {
		return FormatChat
	}
	return c.Format
}

// APIError is a server error. Status is zero for errors reported inside a
// successful HTTP response, and Message is sanitized before it is stored.
type APIError struct {
	Status    int
	Message   string
	Truncated bool
}

func (e *APIError) Error() string {
	prefix := "llm: server error"
	if e.Status != 0 {
		prefix = fmt.Sprintf("llm: HTTP %d", e.Status)
	}
	if detail := e.Detail(); detail != "" {
		return prefix + ": " + detail
	}
	return prefix
}

// Detail returns the sanitized diagnostic on one line, capped at 300 runes.
func (e *APIError) Detail() string {
	normalized := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, e.Message)
	detail := strings.Join(strings.Fields(normalized), " ")
	count := 0
	for offset := range detail {
		if count == 300 {
			return detail[:offset]
		}
		count++
	}
	return detail
}
