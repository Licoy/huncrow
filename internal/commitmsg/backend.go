package commitmsg

import (
	"context"
	"strings"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
)

// PromptInput holds the instructions and separated user data for one request.
type PromptInput struct {
	System string
	User   string
}

// TextBackend generates one text response. Implementations must be concurrent
// safe, honor context cancellation and deadlines, and return no text on error.
type TextBackend interface {
	Generate(ctx context.Context, in PromptInput) (string, error)
}

type textBackendFunc func(context.Context, PromptInput) (string, error)

func (f textBackendFunc) Generate(ctx context.Context, in PromptInput) (string, error) {
	return f(ctx, in)
}

// NewBackend captures the resolved target. Credentials are read only on a
// provider generation request that references a stored key.
func NewBackend(target TargetSpec, agentsSvc *agents.Service, keyStore *llm.KeyStore, proxy *netproxy.Service) TextBackend {
	switch target.Kind {
	case BackendACP:
		if agentsSvc != nil {
			request := agents.TextRequest{
				Agent: cloneAgent(target.Agent), Model: target.Model, ThoughtLevel: target.ThoughtLevel,
			}
			return textBackendFunc(func(ctx context.Context, in PromptInput) (string, error) {
				req := request
				req.Prompt = strings.TrimRight(in.System, "\n") + acpPromptSeparator + in.User
				return agentsSvc.GenerateText(ctx, req)
			})
		}
	case BackendProvider:
		provider := target.Provider.Clone()
		return textBackendFunc(func(ctx context.Context, in PromptInput) (string, error) {
			if err := validateProviderOptions(provider.Format, target.ThoughtLevel); err != nil {
				return "", err
			}
			var key string
			if provider.CredentialRef != "" {
				if keyStore == nil {
					return "", llm.ErrKeyStoreUnavailable
				}
				var err error
				key, err = keyStore.Load(ctx, target.ProviderID, provider.CredentialRef)
				if err != nil {
					return "", err
				}
			}
			client := llm.Client{
				Format: provider.Format, BaseURL: provider.BaseURL, APIKey: key,
				Model: target.Model, Headers: provider.Headers, LegacyMaxTokens: provider.LegacyMaxTokens,
				MaxOutputBytes: MaxRawOutputBytes, IdleTimeout: llm.DefaultIdleTimeout, Proxy: proxy,
			}
			return client.GenerateText(ctx, llm.TextRequest{System: in.System, User: in.User, Effort: target.ThoughtLevel})
		})
	}
	return textBackendFunc(func(context.Context, PromptInput) (string, error) {
		return "", ErrNotConfigured
	})
}

const acpPromptSeparator = "\n\n"
