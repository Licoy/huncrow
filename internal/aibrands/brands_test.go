package aibrands

import (
	"testing"

	"github.com/Licoy/huncrow/internal/agents"
)

func TestEveryPresetHasBrand(t *testing.T) {
	for _, p := range agents.Presets() {
		if Agent(p.ID) == nil {
			t.Errorf("preset %q has no brand", p.ID)
		}
	}
	if Agent("my-agent") != nil {
		t.Error("custom agent got a brand")
	}
}

func TestModel(t *testing.T) {
	cases := []struct{ value, name, want string }{
		{"gpt-6.2-sol", "", "openai"},
		{"openai/o3-mini", "", "openai"},
		{"default", "Claude Opus 5.5", "claude"},
		{"sonnet[1m]", "Sonnet (1M context)", "claude"},
		{"gemini-4-neon", "Gemini 4 Neon", "gemini"},
		{"x", "Gemini 4 Neon", "gemini"},
		{"Qwen3-Coder", "", "qwen"},
		{"glm-5", "", "chatglm"},
		{"orchestrator-neon", "Orchestrator (Neon)", ""},
		{"opencode", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		got := ""
		if icon := Model(c.value, c.name); icon != nil {
			got = icon.Name
		}
		if got != c.want {
			t.Errorf("Model(%q, %q) = %q, want %q", c.value, c.name, got, c.want)
		}
	}
}

func TestArtworkDecodes(t *testing.T) {
	if len(brands) == 0 {
		t.Fatal("no brands embedded")
	}
	for name, icon := range brands {
		for _, dark := range []bool{false, true} {
			if b := icon.For(dark); b == nil {
				t.Errorf("%s (dark=%t) did not decode", name, dark)
			}
		}
	}
}

func TestProvider(t *testing.T) {
	cases := []struct {
		baseURL, name, want string
	}{
		{"https://api.openai.com/v1", "", "openai"},
		{"https://api.anthropic.com/v1", "My Proxy", "anthropic"},
		{"https://api.deepseek.com/v1", "", "deepseek"},
		{"https://openrouter.ai/api/v1", "", "openrouter"},
		{"https://my-resource.openai.azure.com/openai/v1", "", "azure"},
		{"https://api.siliconflow.cn/v1", "", "siliconcloud"},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", "", "qwen"},
		{"https://ark.cn-beijing.volces.com/api/v3", "", "volcengine"},
		{"http://localhost:11434/v1", "", "ollama"},
		{"http://127.0.0.1:11434/v1", "Local Server", "ollama"},
		{"https://relay.example.com/v1", "My DeepSeek Relay", "deepseek"},
		{"https://relay.example.com/v1", "硅基流动", "siliconcloud"},
		{"https://relay.example.com/v1", "智谱开放平台", "zhipu"},
		{"https://relay.example.com/v1", "Local Ollama", "ollama"},
		{"https://relay.example.com/v1", "Format Service", ""},
		{"https://relay.example.com/v1", "Custom Gateway", ""},
		{"", "", ""},
	}
	for _, tc := range cases {
		got := ""
		if icon := Provider(tc.baseURL, tc.name); icon != nil {
			got = icon.Name
		}
		if got != tc.want {
			t.Errorf("Provider(%q, %q) = %q, want %q", tc.baseURL, tc.name, got, tc.want)
		}
	}
}
