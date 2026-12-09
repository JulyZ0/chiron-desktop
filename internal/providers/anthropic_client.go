package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// AnthropicDefaultVersion 是 API 版本头。
//
// Anthropic 用 `anthropic-version` 头做版本协商，不带会被拒。
// 2023-06-01 是当前稳定的版本标识。
const AnthropicDefaultVersion = "2023-06-01"

// AnthropicConfig 是构造 Anthropic provider 所需的配置。
type AnthropicConfig struct {
	Name       string
	BaseURL    string
	APIKey     string
	Version    string
	UserAgent  string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// AnthropicProvider 实现 Anthropic Messages API。
//
// 对应 anthropic.py:115 的 AnthropicProvider。
type AnthropicProvider struct {
	config AnthropicConfig
	keys   KeyResolver
	client *http.Client
}

// NewAnthropicProvider 返回 Anthropic provider。
func NewAnthropicProvider(config AnthropicConfig) *AnthropicProvider {
	if config.Name == "" {
		config.Name = "anthropic"
	}
	config.BaseURL = trimEndpoint(config.BaseURL)
	if config.Version == "" {
		config.Version = AnthropicDefaultVersion
	}
	if config.Timeout <= 0 {
		config.Timeout = DefaultHTTPTimeout
	}
	client := config.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: config.Timeout}
	}
	return &AnthropicProvider{config: config, client: client}
}

// WithKeyResolver 挂上密钥轮换。
func (p *AnthropicProvider) WithKeyResolver(resolver KeyResolver) *AnthropicProvider {
	p.keys = resolver
	return p
}

// Name 返回 provider 名。
func (p *AnthropicProvider) Name() string { return p.config.Name }

// SupportsResponseFormat 返回 false。
//
// Anthropic Messages API 没有 response_format 参数。要约束输出只能用
// 工具调用或提示词，所以这里必须如实返回 false——上层据此丢弃该参数
// 而不是发过去被拒。
func (p *AnthropicProvider) SupportsResponseFormat() bool { return false }

// BuildAnthropicRequest 构造 /v1/messages 的请求体。
func (p *AnthropicProvider) BuildAnthropicRequest(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
) map[string]any {
	system, converted := ConvertAnthropicMessages(messages)

	body := map[string]any{
		"model":       model,
		"messages":    converted,
		"temperature": opts.EffectiveTemperature(),
	}
	ApplyAnthropicMaxTokens(body, opts.MaxTokens)

	if system != "" {
		// 空 system 不发：Anthropic 对空字符串的处理与省略不一致。
		if text, ok := system.(string); !ok || text != "" {
			body["system"] = system
		}
	}
	if len(opts.Tools) > 0 {
		body["tools"] = ConvertAnthropicTools(opts.Tools)
	}
	return body
}

// Chat 执行一次非流式补全。
//
// 对应 anthropic.py:227。
func (p *AnthropicProvider) Chat(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
) (gateway.ChatResponse, error) {
	body := p.BuildAnthropicRequest(ctx, messages, model, opts)

	var payload anthropicMessageResponse
	if err := p.postJSON(ctx, "/v1/messages", body, &payload); err != nil {
		return gateway.ChatResponse{}, err
	}

	var content strings.Builder
	var toolCalls []gateway.ToolCall
	for _, block := range payload.Content {
		switch block.Type {
		case "text":
			content.WriteString(block.Text)
		case "tool_use":
			toolCalls = append(toolCalls, gateway.ToolCall{
				ID:        block.ID,
				Name:      block.Name,
				Arguments: block.InputAsString(),
			})
		}
	}

	finishReason := "stop"
	if len(toolCalls) > 0 {
		finishReason = "tool_calls"
	}
	// max_tokens 用完要报 length 而不是 stop：调用方据此知道回答被截断了，
	// 可以续写或提示用户。当成 stop 会让"回答突然断了"没有任何线索可循。
	if payload.StopReason == "max_tokens" {
		finishReason = "length"
	}

	inputTokens, cachedTokens := AnthropicUsage(payload.Usage.asMap())
	response := gateway.ChatResponse{
		Content:          content.String(),
		ToolCalls:        toolCalls,
		FinishReason:     finishReason,
		InputTokens:      inputTokens,
		CachedTokens:     cachedTokens,
		CacheWriteTokens: AnthropicCacheWrite(payload.Usage.asMap()),
	}
	if payload.Usage != nil {
		response.OutputTokens = payload.Usage.OutputTokens
	}
	return response, nil
}

// Embed 返回错误：Anthropic 没有向量化 API。
//
// 对应 anthropic.py:299。如实报错而不是返回空向量：
// 空向量进了语义缓存会让所有请求互相碰撞。
func (p *AnthropicProvider) Embed(context.Context, string, string) (gateway.EmbeddingResponse, error) {
	return gateway.EmbeddingResponse{}, errors.New("providers: Anthropic 不提供 embedding API")
}

// Close 释放连接池。
func (p *AnthropicProvider) Close() error {
	p.client.CloseIdleConnections()
	return nil
}

// ChatStream 执行流式补全。
//
// 对应 anthropic.py:132。Anthropic 的 SSE 与 OpenAI 不同：
// 每个事件有独立的 `event:` 行，类型包括 message_start /
// content_block_start / content_block_delta / message_delta / message_stop。
func (p *AnthropicProvider) ChatStream(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
) (<-chan gateway.ChatResponse, error) {
	body := p.BuildAnthropicRequest(ctx, messages, model, opts)
	body["stream"] = true

	response, err := p.openStream(ctx, body)
	if err != nil {
		return nil, err
	}

	out := make(chan gateway.ChatResponse, 16)
	go func() {
		defer close(out)
		defer func() { _ = response.Body.Close() }()
		p.pumpAnthropicStream(ctx, response.Body, out)
	}()
	return out, nil
}

// pumpAnthropicStream 解析 Anthropic 的 SSE 事件流。
//
// 与 OpenAI 的实现有一处实质差异：Anthropic 的工具参数是**独立块**，
// 通过 content_block_start（拿 id/name）+ content_block_delta
// （partial_json 分片）送达。源实现把 partial_json 直接 pass 掉了，
// 只能靠 SDK 的 get_final_message() 兜底。Go 侧没有那个兜底，
// 必须自己累积——顺便也就补上了源实现在纯半双工场景下的缺口。
func (p *AnthropicProvider) pumpAnthropicStream(
	ctx context.Context,
	reader io.Reader,
	out chan<- gateway.ChatResponse,
) {
	emit := func(chunk gateway.ChatResponse) bool {
		select {
		case out <- chunk:
			return true
		case <-ctx.Done():
			return false
		}
	}

	var (
		inputTokens  int
		outputTokens int
		stopReason   string

		// 按 content block 索引累积
		blockTypes  = map[int]string{}
		toolByIndex = map[int]*gateway.ToolCall{}
		toolOrder   []int
	)

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		// `event: xxx` 行的类型在 data 里也有，用 data 里的就够。
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}

		var event anthropicStreamEvent
		if json.Unmarshal([]byte(payload), &event) != nil {
			continue
		}

		switch event.Type {
		case "message_start":
			if event.Message != nil && event.Message.Usage != nil {
				inputTokens, _ = AnthropicUsage(event.Message.Usage.asMap())
			}

		case "content_block_start":
			blockTypes[event.Index] = event.ContentBlock.Type
			if event.ContentBlock.Type == "tool_use" {
				toolByIndex[event.Index] = &gateway.ToolCall{
					ID:   event.ContentBlock.ID,
					Name: event.ContentBlock.Name,
				}
				toolOrder = append(toolOrder, event.Index)
			}

		case "content_block_delta":
			switch event.Delta.Type {
			case "text_delta":
				if event.Delta.Text != "" {
					if !emit(gateway.ChatResponse{Content: event.Delta.Text}) {
						return
					}
				}
			case "input_json_delta":
				if call, ok := toolByIndex[event.Index]; ok {
					call.Arguments += event.Delta.PartialJSON
				}
			case "thinking_delta":
				if event.Delta.Thinking != "" {
					if !emit(gateway.ChatResponse{ReasoningContent: event.Delta.Thinking}) {
						return
					}
				}
			}

		case "message_delta":
			if event.Usage != nil {
				if value, ok := positiveInt(event.Usage.asMap()["output_tokens"]); ok {
					outputTokens = value
				}
			}
			if event.Delta.StopReason != "" {
				stopReason = event.Delta.StopReason
			}
		}
	}

	// 收尾：把累积的工具调用与用量汇总成最后一块。
	var toolCalls []gateway.ToolCall
	for _, index := range toolOrder {
		if call := toolByIndex[index]; call != nil && call.ID != "" {
			toolCalls = append(toolCalls, *call)
		}
	}

	finishReason := "stop"
	if len(toolCalls) > 0 {
		finishReason = "tool_calls"
	}
	if stopReason == "max_tokens" {
		finishReason = "length"
	}

	emit(gateway.ChatResponse{
		ToolCalls:    toolCalls,
		FinishReason: finishReason,
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
	})
}

// postJSON 发送请求并解析响应。
func (p *AnthropicProvider) postJSON(ctx context.Context, path string, body map[string]any, out any) error {
	response, err := p.doRequest(ctx, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if readErr != nil {
		return gateway.NewError("读取上游响应失败", response.StatusCode, "", readErr)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return gateway.NewError("上游返回错误状态", response.StatusCode, "",
			errors.New(truncate(string(raw), 500)))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return gateway.NewError("解析上游响应失败", response.StatusCode, "",
			errors.New(truncate(string(raw), 300)))
	}
	return nil
}

// openStream 发起流式请求。
func (p *AnthropicProvider) openStream(ctx context.Context, body map[string]any) (*http.Response, error) {
	response, err := p.doRequest(ctx, "/v1/messages", body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		_ = response.Body.Close()
		return nil, gateway.NewError("上游返回错误状态", response.StatusCode, "",
			errors.New(truncate(string(raw), 500)))
	}
	return response, nil
}

// doRequest 发送一次 HTTP 请求。
func (p *AnthropicProvider) doRequest(ctx context.Context, path string, body map[string]any) (*http.Response, error) {
	key, err := p.currentKey(ctx)
	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("providers: 序列化请求: %w", err)
	}

	url := p.config.BaseURL + path
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("providers: 构造请求: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	// Anthropic 用 x-api-key 而不是 Authorization: Bearer。
	request.Header.Set("x-api-key", key)
	request.Header.Set("anthropic-version", p.config.Version)
	if p.config.UserAgent != "" {
		request.Header.Set("User-Agent", p.config.UserAgent)
	}
	if strings.HasPrefix(p.config.Name, "opencode") {
		request.Header.Set("x-opencode-session", OpencodeSessionID(ctx, ""))
	}

	response, err := p.client.Do(request)
	if err != nil {
		return nil, gateway.NewError("上游请求失败", 0, "", err)
	}
	return response, nil
}

func (p *AnthropicProvider) currentKey(ctx context.Context) (string, error) {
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

// ---------- 响应结构 ----------

type anthropicMessageResponse struct {
	Content    []anthropicContentBlock `json:"content"`
	StopReason string                  `json:"stop_reason"`
	Usage      *anthropicUsageObject   `json:"usage"`
}

// anthropicContentBlock 是响应里的一个内容块。
type anthropicContentBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// InputAsString 把 input 转成 JSON 字符串。
//
// Anthropic 给的是对象，而 gateway.ToolCall.Arguments 约定是字符串
// （OpenAI 协议的样子）。这里统一成字符串，让上层不必区分协议。
func (b anthropicContentBlock) InputAsString() string {
	if len(b.Input) == 0 {
		return "{}"
	}
	// 已经是字符串就原样返回
	var text string
	if json.Unmarshal(b.Input, &text) == nil {
		return text
	}
	return string(b.Input)
}

// anthropicUsageObject 保留原始 map 供三段求和。
type anthropicUsageObject struct {
	InputTokens  int            `json:"input_tokens"`
	OutputTokens int            `json:"output_tokens"`
	Raw          map[string]any `json:"-"`
}

func (u *anthropicUsageObject) UnmarshalJSON(data []byte) error {
	type alias anthropicUsageObject
	var parsed alias
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	*u = anthropicUsageObject(parsed)

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err == nil {
		u.Raw = raw
	}
	return nil
}

func (u *anthropicUsageObject) asMap() map[string]any {
	if u == nil {
		return nil
	}
	return u.Raw
}

// anthropicStreamEvent 是一个 SSE 事件。
type anthropicStreamEvent struct {
	Type         string                    `json:"type"`
	Index        int                       `json:"index"`
	Message      *anthropicMessageResponse `json:"message"`
	ContentBlock anthropicContentBlock     `json:"content_block"`
	Delta        struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsageObject `json:"usage"`
}
