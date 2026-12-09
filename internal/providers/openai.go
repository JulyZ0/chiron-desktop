package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
)

// OpenAIConfig 是构造 OpenAI 兼容 provider 所需的配置。
type OpenAIConfig struct {
	// Name 是这个 provider 的逻辑名（如 "deepseek" / "opencode-go"）。
	Name string
	// BaseURL 不含末尾斜杠，路径由本包拼接。
	BaseURL string
	// APIKey 是静态密钥。配了 KeyRing 时作为兜底。
	APIKey string
	// UserAgent 会随每个请求发送。
	UserAgent string
	// Timeout 是单次请求超时，0 用默认值。
	Timeout time.Duration
	// HTTPClient 可注入，测试用。
	HTTPClient *http.Client
}

// DefaultHTTPTimeout 是默认请求超时。
//
// 120 秒：长回答 + 慢上游的组合需要这个量级；再长的话连接会先被中间代理掐掉。
const DefaultHTTPTimeout = 120 * time.Second

// KeyResolver 是密钥轮换的抽象。
//
// 对应 openai.py 的 _resolve_client / _report_failure。这里用接口而不是
// 直接依赖 gateway.KeyRing，避免 providers 与 gateway 的密钥池实现耦合。
type KeyResolver interface {
	// Resolve 返回一个可用密钥及其标识。池子空时应返回错误。
	Resolve(ctx context.Context) (key string, id string, err error)
	// ReportFailure 报告某密钥失败。
	ReportFailure(ctx context.Context, id string) error
}

// OpenAIProvider 实现 OpenAI 兼容的 chat/completions 协议。
//
// 对应 openai.py:38 的 OpenAIProvider。27 个预设里有 24 个走这条路径，
// 差异只在 base_url 与少量参数。
type OpenAIProvider struct {
	config OpenAIConfig
	keys   KeyResolver
	client *http.Client

	// clientCache 按密钥缓存 HTTP 客户端，上限 ClientCacheMax。
	mu          sync.Mutex
	clientCache map[string]*http.Client
}

// ClientCacheMax 是按密钥缓存的客户端上限。对应 openai.py 里的 8。
//
// 8：足够覆盖常见轮换规模，又不会因为密钥池很大而攒下几百个连接池。
const ClientCacheMax = 8

// NewOpenAIProvider 返回 OpenAI 兼容 provider。
func NewOpenAIProvider(config OpenAIConfig) *OpenAIProvider {
	if config.Name == "" {
		config.Name = "openai"
	}
	config.BaseURL = trimEndpoint(config.BaseURL)
	if config.Timeout <= 0 {
		config.Timeout = DefaultHTTPTimeout
	}
	client := config.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: config.Timeout}
	}
	return &OpenAIProvider{
		config:      config,
		client:      client,
		clientCache: map[string]*http.Client{},
	}
}

// WithKeyResolver 挂上密钥轮换。
func (p *OpenAIProvider) WithKeyResolver(resolver KeyResolver) *OpenAIProvider {
	p.keys = resolver
	return p
}

// Name 返回 provider 名。对应 name 属性。
func (p *OpenAIProvider) Name() string { return p.config.Name }

// SupportsResponseFormat 表示支持 JSON schema 约束输出。
func (p *OpenAIProvider) SupportsResponseFormat() bool { return true }

// BuildRequest 构造 chat/completions 的请求体。
//
// 对应 _build_kwargs。三处容易漏：
//  1. `tools` 传进来的可能是裸 function 定义（没有 type 包装），
//     这里统一补成 `{"type":"function","function":{...}}`
//  2. `max_tokens` 为 0 时**不发**这个字段：发 0 会被某些上游解释成
//     「最多 0 个 token」，直接返回空
//  3. opencode 系列要带 `x-opencode-session` 头，否则会话会被拆散
func (p *OpenAIProvider) BuildRequest(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
	traceID string,
) map[string]any {
	rawMessages := make([]map[string]any, len(messages))
	for i, message := range messages {
		rawMessages[i] = message.ToDict()
	}

	body := map[string]any{
		"model":       model,
		"messages":    rawMessages,
		"temperature": opts.EffectiveTemperature(),
	}
	if opts.MaxTokens > 0 {
		body["max_tokens"] = opts.MaxTokens
	}
	if len(opts.ResponseFormat) > 0 {
		body["response_format"] = opts.ResponseFormat
	}

	// 推理参数：按 provider/模型族的契约决定挂在哪。
	for key, value := range ResolveReasoningParams(LLMEffort(ctx), p.config.Name, model) {
		body[key] = value
	}

	if len(opts.Tools) > 0 {
		converted := make([]map[string]any, 0, len(opts.Tools))
		for _, tool := range opts.Tools {
			if kind, ok := tool["type"].(string); ok && kind == "function" {
				converted = append(converted, tool)
				continue
			}
			converted = append(converted, map[string]any{
				"type":     "function",
				"function": tool,
			})
		}
		body["tools"] = converted
		body["tool_choice"] = "auto"
	}

	if strings.HasPrefix(p.config.Name, "opencode") {
		body["extra_headers"] = map[string]any{
			"x-opencode-session": OpencodeSessionID(ctx, traceID),
		}
	}
	return body
}

// openAIAllowedParams 是 chat/completions 认识的参数。
//
// 对应 sdk_compat 的 drop_unsupported_params：不同兼容实现支持的参数集不同，
// 多发的会被拒。这里列的是 OpenAI 官方那套的超集，各 provider 若有缺失
// 由上层按需裁剪。
var openAIAllowedParams = []string{
	"model", "messages", "temperature", "max_tokens", "response_format",
	"tools", "tool_choice", "reasoning_effort", "reasoning", "thinking",
	"stream", "stream_options", "extra_headers", "stop", "top_p",
	"presence_penalty", "frequency_penalty", "seed", "n",
}

// Chat 执行一次非流式补全。
//
// 对应 openai.py:178 的 chat。
func (p *OpenAIProvider) Chat(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
) (gateway.ChatResponse, error) {
	body := p.BuildRequest(ctx, messages, model, opts, "")

	var payload openAIChatResponse
	if err := p.postJSON(ctx, "/chat/completions", body, &payload); err != nil {
		return gateway.ChatResponse{}, err
	}
	if len(payload.Choices) == 0 {
		return gateway.ChatResponse{}, errors.New("providers: 上游未返回 choices")
	}

	choice := payload.Choices[0]
	response := gateway.ChatResponse{
		Content:      choice.Message.Content,
		FinishReason: choice.FinishReason,
	}
	if response.FinishReason == "" {
		response.FinishReason = "stop"
	}

	for _, call := range choice.Message.ToolCalls {
		response.ToolCalls = append(response.ToolCalls, gateway.ToolCall{
			ID:        call.ID,
			Name:      call.Function.Name,
			Arguments: call.Function.Arguments,
		})
	}
	// 有工具调用时 finish_reason 以实际行为为准：上游可能仍报 "stop"，
	// 而调用方需要据此决定是否继续循环。
	if len(response.ToolCalls) > 0 {
		response.FinishReason = "tool_calls"
	}

	if payload.Usage != nil {
		response.InputTokens = payload.Usage.PromptTokens
		response.OutputTokens = payload.Usage.CompletionTokens
		response.CachedTokens = gateway.CachedTokensFromUsage(payload.Usage.AsMap())
	}
	return response, nil
}

// Embed 把文本向量化。
//
// 对应 openai.py:227 的 embed。
func (p *OpenAIProvider) Embed(ctx context.Context, text, model string) (gateway.EmbeddingResponse, error) {
	body := map[string]any{"model": model, "input": text}

	var payload openAIEmbeddingResponse
	if err := p.postJSON(ctx, "/embeddings", body, &payload); err != nil {
		return gateway.EmbeddingResponse{}, err
	}
	if len(payload.Data) == 0 {
		return gateway.EmbeddingResponse{}, errors.New("providers: 上游未返回 embedding")
	}

	response := gateway.EmbeddingResponse{Embedding: payload.Data[0].Embedding}
	if payload.Usage != nil {
		response.Tokens = payload.Usage.TotalTokens
	}
	return response, nil
}

// Close 释放连接池。对应 openai.py:243 的 close。
func (p *OpenAIProvider) Close() error {
	p.mu.Lock()
	cached := make([]*http.Client, 0, len(p.clientCache))
	for _, client := range p.clientCache {
		cached = append(cached, client)
	}
	p.clientCache = map[string]*http.Client{}
	p.mu.Unlock()

	for _, client := range cached {
		client.CloseIdleConnections()
	}
	p.client.CloseIdleConnections()
	return nil
}

// postJSON 发送一个 JSON 请求并把响应体解到 out。
func (p *OpenAIProvider) postJSON(ctx context.Context, path string, body map[string]any, out any) error {
	key, err := p.currentKey(ctx)
	if err != nil {
		return err
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("providers: 序列化请求: %w", err)
	}

	url := p.config.BaseURL + path
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("providers: 构造请求: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)
	if p.config.UserAgent != "" {
		request.Header.Set("User-Agent", p.config.UserAgent)
	}
	// opencode 系列的会话头放在请求头里（BuildRequest 放 body 是给显式调用方看的）。
	if strings.HasPrefix(p.config.Name, "opencode") {
		request.Header.Set("x-opencode-session", OpencodeSessionID(ctx, ""))
	}

	response, err := p.clientFor(key).Do(request)
	if err != nil {
		return gateway.NewError("上游请求失败", 0, "", err)
	}
	defer func() { _ = response.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if readErr != nil {
		return gateway.NewError("读取上游响应失败", response.StatusCode, "", readErr)
	}

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return gateway.NewError(
			"上游返回错误状态",
			response.StatusCode,
			"",
			errors.New(truncate(string(raw), 500)),
		)
	}

	if err := json.Unmarshal(raw, out); err != nil {
		return gateway.NewError("解析上游响应失败", response.StatusCode, "",
			errors.New(truncate(string(raw), 300)))
	}
	return nil
}

// currentKey 取当前要用的密钥。
func (p *OpenAIProvider) currentKey(ctx context.Context) (string, error) {
	if p.keys == nil {
		if p.config.APIKey == "" {
			return "", errors.New("providers: 未配置 API key")
		}
		return p.config.APIKey, nil
	}
	key, _, err := p.keys.Resolve(ctx)
	if err != nil {
		return "", err
	}
	if key == "" {
		return "", errors.New("providers: 密钥池返回空密钥")
	}
	return key, nil
}

// clientFor 返回该密钥专属的 HTTP 客户端。
//
// 每个密钥单独一个客户端：不同密钥可能指向不同的上游节点，
// 共用连接池会让 TLS 会话复用失效。
func (p *OpenAIProvider) clientFor(key string) *http.Client {
	p.mu.Lock()
	defer p.mu.Unlock()

	if client, ok := p.clientCache[key]; ok {
		return client
	}
	if len(p.clientCache) >= ClientCacheMax {
		// 淘汰最早的一个。
		for oldest := range p.clientCache {
			delete(p.clientCache, oldest)
			break
		}
	}
	client := &http.Client{Timeout: p.config.Timeout}
	p.clientCache[key] = client
	return client
}

// ---------- 响应结构 ----------

type openAIChatResponse struct {
	Choices []struct {
		Message struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage"`
}

// openAIUsage 是 token 用量。保留原始 map 供 CachedTokensFromUsage 探测
// 各家的缓存字段（它们的名字不统一）。
type openAIUsage struct {
	PromptTokens     int            `json:"prompt_tokens"`
	CompletionTokens int            `json:"completion_tokens"`
	TotalTokens      int            `json:"total_tokens"`
	Raw              map[string]any `json:"-"`
}

// UnmarshalJSON 在解析标准字段的同时保留原始对象。
func (u *openAIUsage) UnmarshalJSON(data []byte) error {
	type alias openAIUsage
	var parsed alias
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	*u = openAIUsage(parsed)

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err == nil {
		u.Raw = raw
	}
	return nil
}

// AsMap 返回原始 usage 对象。
func (u *openAIUsage) AsMap() map[string]any {
	if u == nil {
		return nil
	}
	return u.Raw
}

type openAIEmbeddingResponse struct {
	Data []struct {
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
	Usage *struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"usage"`
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return textlimit.Bytes(text, limit) + "…"
}
