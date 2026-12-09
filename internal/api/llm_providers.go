package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	llmProviderCategoryGlobal     = "international"
	llmProviderCategoryChina      = "china"
	llmProviderCategoryAggregator = "aggregator"
	llmProviderCategorySelfHosted = "self_hosted"
)

const (
	llmProviderKindOpenAI    = "openai"
	llmProviderKindAnthropic = "anthropic"
)

type llmProviderPreset struct {
	ID             string   `json:"id"`
	Label          string   `json:"label"`
	Vendor         string   `json:"vendor"`
	Category       string   `json:"category"`
	Kind           string   `json:"kind"`
	BaseURL        string   `json:"base_url"`
	APIKeyEnv      string   `json:"api_key_env"`
	APIKeyPrefix   string   `json:"api_key_prefix"`
	ModelPrefixes  []string `json:"model_prefixes"`
	DocsURL        string   `json:"docs_url"`
	Cost           float64  `json:"cost"`
	Quality        float64  `json:"quality"`
	RequiresKey    bool     `json:"requires_key"`
	ModelDiscovery bool     `json:"model_discovery"`
}

var llmProviderCatalog = []llmProviderPreset{
	{
		ID: "openai", Label: "OpenAI", Vendor: "OpenAI", Category: llmProviderCategoryGlobal,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.openai.com/v1",
		APIKeyEnv: "OPENAI_API_KEY", APIKeyPrefix: "sk-",
		ModelPrefixes: []string{"gpt", "o1", "o3", "o4", "davinci", "text-embedding"},
		DocsURL:       "https://platform.openai.com/docs/api-reference",
		Cost:          5.0, Quality: 0.90, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "anthropic", Label: "Anthropic Claude", Vendor: "Anthropic", Category: llmProviderCategoryGlobal,
		Kind: llmProviderKindAnthropic, BaseURL: "https://api.anthropic.com",
		APIKeyEnv: "ANTHROPIC_API_KEY", APIKeyPrefix: "sk-ant-",
		ModelPrefixes: []string{"claude"},
		DocsURL:       "https://docs.anthropic.com/en/api/messages",
		Cost:          3.0, Quality: 0.95, RequiresKey: true, ModelDiscovery: false,
	},
	{
		ID: "google", Label: "Google Gemini", Vendor: "Google", Category: llmProviderCategoryGlobal,
		Kind: llmProviderKindOpenAI, BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		APIKeyEnv: "GEMINI_API_KEY", APIKeyPrefix: "AIza",
		ModelPrefixes: []string{"gemini", "gemma"},
		DocsURL:       "https://ai.google.dev/gemini-api/docs/openai",
		Cost:          1.5, Quality: 0.90, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "xai", Label: "xAI Grok", Vendor: "xAI", Category: llmProviderCategoryGlobal,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.x.ai/v1",
		APIKeyEnv: "XAI_API_KEY", APIKeyPrefix: "xai-",
		ModelPrefixes: []string{"grok"},
		DocsURL:       "https://docs.x.ai/docs/api-reference",
		Cost:          3.0, Quality: 0.88, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "groq", Label: "Groq", Vendor: "Groq", Category: llmProviderCategoryGlobal,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.groq.com/openai/v1",
		APIKeyEnv: "GROQ_API_KEY", APIKeyPrefix: "gsk_",
		ModelPrefixes: []string{"llama", "mixtral", "gemma", "whisper"},
		DocsURL:       "https://console.groq.com/docs/openai",
		Cost:          0.6, Quality: 0.82, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "mistral", Label: "Mistral AI", Vendor: "Mistral AI", Category: llmProviderCategoryGlobal,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.mistral.ai/v1",
		APIKeyEnv:     "MISTRAL_API_KEY",
		ModelPrefixes: []string{"mistral", "codestral", "ministral", "pixtral"},
		DocsURL:       "https://docs.mistral.ai/api/",
		Cost:          1.0, Quality: 0.84, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "together", Label: "Together AI", Vendor: "Together", Category: llmProviderCategoryGlobal,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.together.xyz/v1",
		APIKeyEnv:     "TOGETHER_API_KEY",
		ModelPrefixes: []string{},
		DocsURL:       "https://docs.together.ai/reference",
		Cost:          0.9, Quality: 0.82, RequiresKey: true, ModelDiscovery: true,
	},

	{
		ID: "deepseek", Label: "DeepSeek", Vendor: "深度求索", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.deepseek.com",
		APIKeyEnv: "DEEPSEEK_API_KEY", APIKeyPrefix: "sk-",
		ModelPrefixes: []string{"deepseek"},
		DocsURL:       "https://api-docs.deepseek.com/zh-cn/",
		Cost:          0.2, Quality: 0.80, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "moonshot", Label: "月之暗面 Kimi", Vendor: "Moonshot AI", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.moonshot.cn/v1",
		APIKeyEnv: "MOONSHOT_API_KEY", APIKeyPrefix: "sk-",
		ModelPrefixes: []string{"moonshot", "kimi"},
		DocsURL:       "https://platform.moonshot.cn/docs/api/chat",
		Cost:          1.2, Quality: 0.85, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "zhipu", Label: "智谱 GLM", Vendor: "智谱 AI", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4",
		APIKeyEnv:     "ZHIPU_API_KEY",
		ModelPrefixes: []string{"glm", "chatglm"},
		DocsURL:       "https://open.bigmodel.cn/dev/api",
		Cost:          0.6, Quality: 0.82, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "dashscope", Label: "阿里云通义千问", Vendor: "阿里云", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
		APIKeyEnv: "DASHSCOPE_API_KEY", APIKeyPrefix: "sk-",
		ModelPrefixes: []string{"qwen", "qwq", "tongyi"},
		DocsURL:       "https://help.aliyun.com/zh/model-studio/developer-reference/compatibility-of-openai-with-dashscope",
		Cost:          0.8, Quality: 0.84, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "minimax", Label: "MiniMax", Vendor: "MiniMax", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.minimax.chat/v1",
		APIKeyEnv:     "MINIMAX_API_KEY",
		ModelPrefixes: []string{"minimax", "abab"},
		DocsURL:       "https://platform.minimaxi.com/document/guides/chat-model/V2",
		Cost:          1.0, Quality: 0.80, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "baichuan", Label: "百川智能", Vendor: "百川智能", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.baichuan-ai.com/v1",
		APIKeyEnv:     "BAICHUAN_API_KEY",
		ModelPrefixes: []string{"baichuan"},
		DocsURL:       "https://platform.baichuan-ai.com/docs/api",
		Cost:          0.6, Quality: 0.78, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "hunyuan", Label: "腾讯混元", Vendor: "腾讯云", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.hunyuan.cloud.tencent.com/v1",
		APIKeyEnv:     "HUNYUAN_API_KEY",
		ModelPrefixes: []string{"hunyuan"},
		DocsURL:       "https://cloud.tencent.com/document/product/1729/111007",
		Cost:          0.7, Quality: 0.80, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "stepfun", Label: "阶跃星辰 Step", Vendor: "阶跃星辰", Category: llmProviderCategoryChina,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.stepfun.com/v1",
		APIKeyEnv:     "STEPFUN_API_KEY",
		ModelPrefixes: []string{"step"},
		DocsURL:       "https://platform.stepfun.com/docs/overview/concept",
		Cost:          0.8, Quality: 0.80, RequiresKey: true, ModelDiscovery: true,
	},

	{
		ID: "openrouter", Label: "OpenRouter", Vendor: "OpenRouter", Category: llmProviderCategoryAggregator,
		Kind: llmProviderKindOpenAI, BaseURL: "https://openrouter.ai/api/v1",
		APIKeyEnv: "OPENROUTER_API_KEY", APIKeyPrefix: "sk-or-",
		ModelPrefixes: []string{"openrouter/"},
		DocsURL:       "https://openrouter.ai/docs/api-reference/overview",
		Cost:          5.0, Quality: 0.85, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "siliconflow", Label: "硅基流动 SiliconFlow", Vendor: "SiliconFlow", Category: llmProviderCategoryAggregator,
		Kind: llmProviderKindOpenAI, BaseURL: "https://api.siliconflow.cn/v1",
		APIKeyEnv: "SILICONFLOW_API_KEY", APIKeyPrefix: "sk-",
		ModelPrefixes: []string{"Qwen/", "deepseek-ai/", "THUDM/", "Pro/"},
		DocsURL:       "https://docs.siliconflow.cn/reference/chat-completions-1",
		Cost:          0.5, Quality: 0.80, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "oneapi", Label: "One API / New API 自建网关", Vendor: "自建网关", Category: llmProviderCategoryAggregator,
		Kind: llmProviderKindOpenAI, BaseURL: "",
		APIKeyEnv: "ONEAPI_API_KEY", APIKeyPrefix: "sk-",
		ModelPrefixes: []string{},
		DocsURL:       "https://github.com/songquanpeng/one-api",
		Cost:          5.0, Quality: 0.80, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "opencode", Label: "OpenCode Zen", Vendor: "OpenCode", Category: llmProviderCategoryAggregator,
		Kind: llmProviderKindOpenAI, BaseURL: "https://opencode.ai/zen/v1",
		APIKeyEnv: "OPENCODE_API_KEY", APIKeyPrefix: "",
		ModelPrefixes: []string{},
		DocsURL:       "https://opencode.ai/docs/zen/",
		Cost:          2.0, Quality: 0.88, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "opencode-anthropic", Label: "OpenCode Zen（Anthropic 协议）", Vendor: "OpenCode", Category: llmProviderCategoryAggregator,
		Kind: llmProviderKindAnthropic, BaseURL: "https://opencode.ai/zen",
		APIKeyEnv: "OPENCODE_API_KEY", APIKeyPrefix: "",
		ModelPrefixes: []string{},
		DocsURL:       "https://opencode.ai/docs/zen/",
		Cost:          2.0, Quality: 0.88, RequiresKey: true, ModelDiscovery: false,
	},
	{
		ID: "opencode-go", Label: "OpenCode Go（订阅）", Vendor: "OpenCode", Category: llmProviderCategoryAggregator,
		Kind: llmProviderKindOpenAI, BaseURL: "https://opencode.ai/zen/go/v1",
		APIKeyEnv: "OPENCODE_GO_API_KEY", APIKeyPrefix: "",
		ModelPrefixes: []string{},
		DocsURL:       "https://opencode.ai/docs/go/",
		Cost:          0.4, Quality: 0.85, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "opencode-go-anthropic", Label: "OpenCode Go（Anthropic 协议）", Vendor: "OpenCode", Category: llmProviderCategoryAggregator,
		Kind: llmProviderKindAnthropic, BaseURL: "https://opencode.ai/zen/go",
		APIKeyEnv: "OPENCODE_GO_API_KEY", APIKeyPrefix: "",
		ModelPrefixes: []string{},
		DocsURL:       "https://opencode.ai/docs/go/",
		Cost:          0.4, Quality: 0.85, RequiresKey: true, ModelDiscovery: false,
	},

	{
		ID: "ollama", Label: "Ollama（本地）", Vendor: "Ollama", Category: llmProviderCategorySelfHosted,
		Kind: llmProviderKindOpenAI, BaseURL: "http://localhost:11434/v1",
		APIKeyEnv:     "OLLAMA_API_KEY",
		ModelPrefixes: []string{},
		DocsURL:       "https://github.com/ollama/ollama/blob/main/docs/openai.md",
		Cost:          0.0, Quality: 0.60, RequiresKey: false, ModelDiscovery: true,
	},
	{
		ID: "vllm", Label: "vLLM（自托管）", Vendor: "vLLM", Category: llmProviderCategorySelfHosted,
		Kind: llmProviderKindOpenAI, BaseURL: "http://localhost:8000/v1",
		APIKeyEnv:     "VLLM_API_KEY",
		ModelPrefixes: []string{},
		DocsURL:       "https://docs.vllm.ai/en/latest/serving/openai_compatible_server.html",
		Cost:          0.0, Quality: 0.62, RequiresKey: false, ModelDiscovery: true,
	},
	{
		ID: "lmstudio", Label: "LM Studio（本地）", Vendor: "LM Studio", Category: llmProviderCategorySelfHosted,
		Kind: llmProviderKindOpenAI, BaseURL: "http://localhost:1234/v1",
		APIKeyEnv:     "LMSTUDIO_API_KEY",
		ModelPrefixes: []string{},
		DocsURL:       "https://lmstudio.ai/docs/app/api",
		Cost:          0.0, Quality: 0.58, RequiresKey: false, ModelDiscovery: true,
	},

	{
		ID: "custom", Label: "自定义（OpenAI 兼容）", Vendor: "自定义", Category: llmProviderCategorySelfHosted,
		Kind: llmProviderKindOpenAI, BaseURL: "",
		APIKeyEnv:     "CUSTOM_API_KEY",
		ModelPrefixes: []string{},
		DocsURL:       "",
		Cost:          5.0, Quality: 0.80, RequiresKey: true, ModelDiscovery: true,
	},
	{
		ID: "custom-anthropic", Label: "自定义（Anthropic 协议）", Vendor: "自定义", Category: llmProviderCategorySelfHosted,
		Kind: llmProviderKindAnthropic, BaseURL: "",
		APIKeyEnv:     "CUSTOM_ANTHROPIC_API_KEY",
		ModelPrefixes: []string{},
		DocsURL:       "",
		Cost:          3.0, Quality: 0.85, RequiresKey: true, ModelDiscovery: false,
	},
}

func llmProviderPresets() []llmProviderPreset { return llmProviderCatalog }

func llmProviderPresetByID(id string) (llmProviderPreset, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, p := range llmProviderCatalog {
		if p.ID == id {
			return p, true
		}
	}
	return llmProviderPreset{}, false
}

func llmProviderBaseURLKey(id string) string { return id + "_base_url" }

func llmProviderDefaultBaseURL(id string) string {
	if p, ok := llmProviderPresetByID(id); ok {
		return p.BaseURL
	}
	return ""
}

func llmProviderSupportsModelDiscovery(id string) bool {
	if p, ok := llmProviderPresetByID(id); ok {
		return p.ModelDiscovery
	}
	return true
}

func llmProviderCatalogPayload() []llmProviderPreset { return llmProviderCatalog }

func llmSettingsString(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return ""
	}
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		raw = s
	}
	return strings.TrimSpace(raw)
}

func llmProviderBaseURLOverrides(ctx context.Context) map[string]string {
	out := map[string]string{}
	if db.Pool == nil {
		return out
	}
	keys := make([]string, 0, len(llmProviderCatalog))
	for _, p := range llmProviderCatalog {
		keys = append(keys, llmProviderBaseURLKey(p.ID))
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT key, value::text FROM system_settings WHERE category = 'python' AND key = ANY($1)`, keys)
	if err != nil {
		slog.Debug("provider base url overrides load failed", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key, raw string
		if rows.Scan(&key, &raw) != nil {
			continue
		}
		if v := strings.TrimRight(llmSettingsString(raw), "/"); v != "" {
			out[strings.TrimSuffix(key, "_base_url")] = v
		}
	}
	return out
}

func llmProviderKeyCounts(ctx context.Context) map[string]int {
	out := map[string]int{}
	if db.Pool == nil {
		return out
	}
	rows, err := db.Pool.Query(ctx, `SELECT provider, COUNT(*) FROM llm_provider_keys GROUP BY provider`)
	if err != nil {
		slog.Debug("provider key counts load failed", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var provider string
		var n int
		if rows.Scan(&provider, &n) != nil {
			continue
		}
		out[provider] = n
	}
	return out
}

func llmProviderEffectiveBaseURL(id, override string) string {
	if v := strings.TrimRight(strings.TrimSpace(override), "/"); v != "" {
		return v
	}
	return strings.TrimRight(llmProviderDefaultBaseURL(id), "/")
}

func validProviderBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}

func validLLMProviderName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

type llmProviderView struct {
	llmProviderPreset
	Configured       bool   `json:"configured"`
	KeyCount         int    `json:"key_count"`
	BaseURLOverride  string `json:"base_url_override"`
	EffectiveBaseURL string `json:"effective_base_url"`
}

func (h *AdminHandler) ListLLMProviders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	overrides := llmProviderBaseURLOverrides(ctx)
	keyCounts := llmProviderKeyCounts(ctx)

	items := make([]llmProviderView, 0, len(llmProviderCatalog))
	for _, p := range llmProviderCatalog {
		override := overrides[p.ID]
		items = append(items, llmProviderView{
			llmProviderPreset: p,
			Configured:        keyCounts[p.ID] > 0,
			KeyCount:          keyCounts[p.ID],
			BaseURLOverride:   override,
			EffectiveBaseURL:  llmProviderEffectiveBaseURL(p.ID, override),
		})
	}
	OK(w, map[string]interface{}{"providers": items})
}

func (h *AdminHandler) SetLLMProviderConfig(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	preset, found := llmProviderPresetByID(id)
	if !found {
		NotFound(w, "unknown provider: "+id)
		return
	}
	var body struct {
		BaseURL string `json:"base_url"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	base := strings.TrimSpace(body.BaseURL)
	if base != "" && !validProviderBaseURL(base) {
		BadRequest(w, "invalid base_url: must be an http(s) URL with a host")
		return
	}
	store := h.ensureSettingsStore()
	if store == nil {
		InternalError(w, "settings store unavailable")
		return
	}
	var userID string
	if claims := auth.GetClaims(r.Context()); claims != nil {
		userID = claims.ID
	}
	var value interface{}
	if base != "" {
		value = strings.TrimRight(base, "/")
	}
	config := map[string]interface{}{llmProviderBaseURLKey(id): value}
	if err := store.SaveConfig(r.Context(), "python", config, userID); err != nil {
		slog.Error("save provider base url failed", "provider", id, "error", err)
		InternalError(w, "failed to save provider config")
		return
	}
	OK(w, map[string]interface{}{
		"status":             "saved",
		"provider":           id,
		"kind":               preset.Kind,
		"base_url_override":  strings.TrimRight(base, "/"),
		"effective_base_url": llmProviderEffectiveBaseURL(id, base),
	})
}
