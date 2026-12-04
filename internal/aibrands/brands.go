// Package aibrands embeds LobeHub's original AI brand artwork (see NOTICE)
// for agents and models, drawn as native bitmaps without tinting.
package aibrands

import (
	"embed"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/settings"
)

// files is the selected artwork, scaled to 64px (see NOTICE).
//
//go:embed png/light/*.png png/dark/*.png
var files embed.FS

// Icon is one brand's artwork for each theme, decoded on first use. It is
// safe for concurrent use.
type Icon struct {
	Name        string
	light, dark func() *ui.Bitmap
}

// Light is the artwork for the light theme.
func (i *Icon) Light() *ui.Bitmap { return i.light() }

// Dark is the artwork for the dark theme.
func (i *Icon) Dark() *ui.Bitmap { return i.dark() }

// For returns the artwork for the light or dark theme.
func (i *Icon) For(dark bool) *ui.Bitmap {
	if dark {
		return i.dark()
	}
	return i.light()
}

var brands = loadBrands()

func loadBrands() map[string]*Icon {
	entries, err := files.ReadDir("png/light")
	if err != nil {
		panic(err)
	}
	all := make(map[string]*Icon, len(entries))
	for _, entry := range entries {
		name := strings.TrimSuffix(strings.TrimSuffix(entry.Name(), ".png"), "-color")
		all[name] = &Icon{Name: name, light: lazy("light", entry.Name()), dark: lazy("dark", entry.Name())}
	}
	return all
}

func lazy(theme, name string) func() *ui.Bitmap {
	return sync.OnceValue(func() *ui.Bitmap {
		path := "png/" + theme + "/" + name
		data, err := files.ReadFile(path)
		if err != nil {
			panic(err)
		}
		bitmap, err := ui.DecodeBitmap(data)
		if err != nil {
			panic(fmt.Errorf("AI brand %s: %w", path, err))
		}
		return bitmap
	})
}

// agentBrands maps the agent presets (internal/agents) to their brand.
var agentBrands = map[string]string{
	settings.AIAgentClaudeCode:  "claudecode",
	settings.AIAgentCodex:       "codex",
	settings.AIAgentAntigravity: "antigravity",
	settings.AIAgentOpenCode:    "opencode",
	settings.AIAgentGemini:      "geminicli",
	settings.AIAgentQwenCode:    "qwen",
	settings.AIAgentCopilot:     "githubcopilot",
	settings.AIAgentKimi:        "kimi",
}

// Agent is the brand of an agent preset, or nil for a custom agent.
func Agent(id string) *Icon {
	return brands[agentBrands[id]]
}

// modelFamilies maps leading words of model IDs and display names to brands.
var modelFamilies = []struct{ brand, prefixes string }{
	{"openai", "gpt|chatgpt|o1|o3|o4|o5|codex"},
	{"claude", "claude|opus|sonnet|haiku|fable"},
	{"gemini", "gemini"}, {"gemma", "gemma"},
	{"deepseek", "deepseek"}, {"qwen", "qwen|qwq|qvq"}, {"grok", "grok"},
	{"meta", "llama|meta-llama"}, {"mistral", "mistral|mixtral|codestral|magistral|devstral|ministral|pixtral"},
	{"kimi", "kimi|moonshot"}, {"chatglm", "glm|chatglm"}, {"minimax", "minimax"},
	{"doubao", "doubao"}, {"cohere", "command-r|command-a"}, {"perplexity", "sonar"},
}

// Model is the brand of a model from its ACP value or display name, or nil
// when neither names a known family. Organization prefixes ("openai/gpt-5")
// are ignored.
func Model(value, name string) *Icon {
	for _, s := range []string{value, name} {
		s = strings.ToLower(strings.TrimSpace(s))
		s = s[strings.LastIndex(s, "/")+1:]
		for _, family := range modelFamilies {
			for _, prefix := range strings.Split(family.prefixes, "|") {
				if hasWordPrefix(s, prefix) {
					return brands[family.brand]
				}
			}
		}
	}
	return nil
}

// hasWordPrefix reports whether s starts with prefix followed by the end or
// a non-letter, so "o3-mini" matches "o3" but "opencode" does not match "o".
func hasWordPrefix(s, prefix string) bool {
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	rest := s[len(prefix):]
	return rest == "" || !(rest[0] >= 'a' && rest[0] <= 'z')
}

var providerHosts = []struct {
	brand   string
	domains []string
}{
	{"openai", []string{"openai.com"}},
	{"anthropic", []string{"anthropic.com"}},
	{"deepseek", []string{"deepseek.com"}},
	{"openrouter", []string{"openrouter.ai"}},
	{"azure", []string{"openai.azure.com", "services.ai.azure.com", "cognitiveservices.azure.com", "azure.com"}},
	{"google", []string{"generativelanguage.googleapis.com", "ai.google.dev", "googleapis.com", "google.com"}},
	{"groq", []string{"groq.com"}},
	{"grok", []string{"x.ai"}},
	{"mistral", []string{"mistral.ai"}},
	{"cohere", []string{"cohere.com", "cohere.ai"}},
	{"perplexity", []string{"perplexity.ai"}},
	{"together", []string{"together.xyz", "together.ai"}},
	{"siliconcloud", []string{"siliconflow.cn", "siliconflow.com"}},
	{"moonshot", []string{"moonshot.cn", "moonshot.ai"}},
	{"kimi", []string{"kimi.com"}},
	{"zhipu", []string{"bigmodel.cn", "zhipuai.cn", "z.ai"}},
	{"qwen", []string{"dashscope.aliyuncs.com", "dashscope-intl.aliyuncs.com"}},
	{"volcengine", []string{"volces.com", "volcengine.com"}},
	{"minimax", []string{"minimax.chat", "minimaxi.com", "minimax.io"}},
	{"ollama", []string{"ollama.com", "ollama.ai"}},
	{"githubcopilot", []string{"githubcopilot.com"}},
	{"meta", []string{"llama.com", "meta.ai"}},
	{"typesafeai", []string{"typesafeai.com"}},
	{"codebuddy", []string{"codebuddy.cn", "codebuddy.ai"}},
}

var providerNames = []struct {
	brand     string
	tokens    []string
	cjkTokens []string
}{
	{"openai", []string{"openai"}, nil},
	{"anthropic", []string{"anthropic"}, nil},
	{"claudecode", []string{"claudecode", "claude-code"}, nil},
	{"claude", []string{"claude"}, nil},
	{"deepseek", []string{"deepseek"}, nil},
	{"openrouter", []string{"openrouter"}, nil},
	{"ollama", []string{"ollama"}, nil},
	{"azure", []string{"azure"}, nil},
	{"groq", []string{"groq"}, nil},
	{"grok", []string{"grok", "xai", "x.ai"}, nil},
	{"gemini", []string{"gemini"}, nil},
	{"gemma", []string{"gemma"}, nil},
	{"google", []string{"google", "vertex"}, nil},
	{"mistral", []string{"mistral"}, nil},
	{"cohere", []string{"cohere"}, nil},
	{"perplexity", []string{"perplexity"}, nil},
	{"together", []string{"together"}, nil},
	{"siliconcloud", []string{"siliconcloud", "siliconflow"}, []string{"硅基"}},
	{"moonshot", []string{"moonshot"}, []string{"月之暗面"}},
	{"kimi", []string{"kimi"}, nil},
	{"zhipu", []string{"zhipu", "bigmodel"}, []string{"智谱", "智譜"}},
	{"chatglm", []string{"chatglm", "glm"}, nil},
	{"qwen", []string{"qwen", "dashscope"}, []string{"通义", "通義", "百炼", "百煉", "千问", "千問"}},
	{"volcengine", []string{"volcengine", "volces"}, []string{"火山"}},
	{"doubao", []string{"doubao"}, []string{"豆包"}},
	{"minimax", []string{"minimax"}, nil},
	{"meta", []string{"meta", "llama"}, nil},
	{"githubcopilot", []string{"copilot", "githubcopilot"}, nil},
	{"antigravity", []string{"antigravity"}, nil},
	{"opencode", []string{"opencode"}, nil},
	{"codex", []string{"codex"}, nil},
	{"codebuddy", []string{"codebuddy"}, nil},
	{"goose", []string{"goose"}, nil},
	{"typesafeai", []string{"typesafeai"}, nil},
}

// Provider returns the embedded LobeHub brand matching baseURL's host or the
// provider's display name, or nil when neither matches a known brand.
func Provider(baseURL, name string) *Icon {
	if raw := strings.TrimSpace(baseURL); raw != "" {
		u, err := url.Parse(raw)
		if (err != nil || u.Hostname() == "") && !strings.Contains(raw, "://") {
			u, err = url.Parse("https://" + raw)
		}
		if err == nil && u != nil {
			host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
			if (host == "localhost" || host == "127.0.0.1" || host == "::1") && u.Port() == "11434" {
				return brands["ollama"]
			}
			for _, entry := range providerHosts {
				for _, domain := range entry.domains {
					if host == domain || strings.HasSuffix(host, "."+domain) {
						return brands[entry.brand]
					}
				}
			}
		}
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return nil
	}
	for _, entry := range providerNames {
		for _, tok := range entry.tokens {
			if hasWordToken(lower, tok) {
				return brands[entry.brand]
			}
		}
		for _, cjk := range entry.cjkTokens {
			if strings.Contains(lower, cjk) {
				return brands[entry.brand]
			}
		}
	}
	return nil
}

// hasWordToken reports whether tok appears in s bounded by non-ASCII-alphanumeric
// characters (or string edges), preventing false matches like "meta" in "format".
func hasWordToken(s, tok string) bool {
	isAlnum := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
	}
	for start := 0; start <= len(s)-len(tok); {
		idx := strings.Index(s[start:], tok)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(tok)
		beforeOK := pos == 0 || !isAlnum(s[pos-1])
		afterOK := end == len(s) || !isAlnum(s[end])
		if beforeOK && afterOK {
			return true
		}
		start = pos + 1
	}
	return false
}
