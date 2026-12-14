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

	endpoints "github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// Responses API 的事件类型。对应 responses.py:15-20。
const (
	EventOutputTextDelta    = "response.output_text.delta"
	EventReasoningTextDelta = "response.reasoning_summary_text.delta"
	EventOutputItemDone     = "response.output_item.done"
	EventResponseCompleted  = "response.completed"
	EventResponseFailed     = "response.failed"
)

// ResponsesConfig 是构造 Responses provider 所需的配置。
type ResponsesConfig struct {
	Name       string
	BaseURL    string
	APIKey     string
	UserAgent  string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// ResponsesProvider 实现 OpenAI 的 Responses API。
//
// 对应 responses.py:23。它与 chat/completions 的载荷结构完全不同：
// 输入是 items 数组、system 叫 instructions、max_tokens 叫 max_output_tokens、
// 工具定义是扁平的。
type ResponsesProvider struct {
	config ResponsesConfig
	keys   KeyResolver
	client *http.Client
}

// NewResponsesProvider 返回 Responses provider。
func NewResponsesProvider(config ResponsesConfig) *ResponsesProvider {
	if config.Name == "" {
		config.Name = "openai-responses"
	}
	base := trimEndpoint(config.BaseURL)
	if base == "" {
		base = endpoints.OpenAIAPI
	}
	// 调用方可能把完整端点传进来，去掉尾部路径，后面统一拼 /responses。
	base = strings.TrimSuffix(base, "/responses")
	config.BaseURL = base
	if config.Timeout <= 0 {
		config.Timeout = DefaultHTTPTimeout
	}
	client := config.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: config.Timeout}
	}
	return &ResponsesProvider{config: config, client: client}
}

// WithKeyResolver 挂上密钥轮换。
func (p *ResponsesProvider) WithKeyResolver(resolver KeyResolver) *ResponsesProvider {
	p.keys = resolver
	return p
}

// Name 返回 provider 名。
func (p *ResponsesProvider) Name() string { return p.config.Name }

// SupportsResponseFormat 返回 false。
//
// Responses API 用 `text.format` 而不是 `response_format`，且形状不同。
// 如实返回 false 让上层丢弃该参数，而不是发一个它不认识的字段过去。
func (p *ResponsesProvider) SupportsResponseFormat() bool { return false }

// BuildResponsesPayload 构造 /responses 的请求体。
//
// 对应 build_payload。四处结构差异：
//  1. system 消息合并成 `instructions` 字符串
//  2. messages 变成 `input` 的 items 数组，每项带 type
//  3. 工具定义是扁平的（type/name/description/parameters），不套 function
//  4. max_tokens 叫 max_output_tokens
func (p *ResponsesProvider) BuildResponsesPayload(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
	stream bool,
) map[string]any {
	var instructions []string
	items := make([]map[string]any, 0, len(messages))

	for _, message := range messages {
		text := message.Text()

		switch {
		case message.Role == "system":
			if strings.TrimSpace(text) != "" {
				instructions = append(instructions, text)
			}

		case message.Role == "tool":
			items = append(items, map[string]any{
				"type":    "function_call_output",
				"call_id": message.ToolCallID,
				"output":  text,
			})

		case message.Role == "assistant" && len(message.ToolCalls) > 0:
			var content []map[string]any
			if text != "" {
				content = []map[string]any{{"type": "output_text", "text": text}}
			}
			items = append(items, map[string]any{
				"type":    "message",
				"role":    "assistant",
				"content": content,
			})
			for _, call := range message.ToolCalls {
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   call.ID,
					"name":      call.Name,
					"arguments": call.Arguments,
				})
			}

		default:
			// assistant 的文本是 output_text，其他角色是 input_text。
			textType := "input_text"
			if message.Role == "assistant" {
				textType = "output_text"
			}
			items = append(items, map[string]any{
				"type":    "message",
				"role":    message.Role,
				"content": []map[string]any{{"type": textType, "text": text}},
			})
		}
	}

	payload := map[string]any{
		"model":  model,
		"input":  items,
		"stream": stream,
	}
	if opts.MaxTokens > 0 {
		payload["max_output_tokens"] = opts.MaxTokens
	}
	if len(instructions) > 0 {
		payload["instructions"] = strings.Join(instructions, "\n\n")
	}
	if len(opts.Tools) > 0 {
		converted := make([]map[string]any, 0, len(opts.Tools))
		for _, tool := range opts.Tools {
			def := tool
			if inner, ok := tool["function"].(map[string]any); ok {
				def = inner
			}
			converted = append(converted, map[string]any{
				"type":        "function",
				"name":        fmt.Sprint(def["name"]),
				"description": fmt.Sprint(def["description"]),
				"parameters":  SchemaToInputSchema(def["parameters"], fmt.Sprint(def["name"])),
			})
		}
		payload["tools"] = converted
	}

	for key, value := range ResolveReasoningParams(LLMEffort(ctx), p.config.Name, model) {
		payload[key] = value
	}
	return payload
}

// Chat 执行一次非流式补全。
//
// 对应 responses.py:271。
func (p *ResponsesProvider) Chat(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
) (gateway.ChatResponse, error) {
	payload := p.BuildResponsesPayload(ctx, messages, model, opts, false)

	response, err := p.post(ctx, payload, false)
	if err != nil {
		return gateway.ChatResponse{}, err
	}
	defer func() { _ = response.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if readErr != nil {
		return gateway.ChatResponse{}, gateway.NewError("读取上游响应失败", response.StatusCode, "", readErr)
	}

	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return gateway.ChatResponse{}, gateway.NewError("解析上游响应失败", 0, "",
			errors.New(truncate(string(raw), 300)))
	}
	return ParseResponsesResponse(body), nil
}

// ParseResponsesResponse 把 /responses 的响应体转成统一格式。
//
// 对应 parse_response。两处细节：
//   - output 数组里混着 message 与 function_call 两种项
//   - status=incomplete 要报 length 而不是 stop
func ParseResponsesResponse(body map[string]any) gateway.ChatResponse {
	var textParts []string
	var toolCalls []gateway.ToolCall

	if output, ok := body["output"].([]any); ok {
		for _, rawItem := range output {
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			switch item["type"] {
			case "message":
				if content, ok := item["content"].([]any); ok {
					for _, rawPart := range content {
						part, ok := rawPart.(map[string]any)
						if !ok {
							continue
						}
						if part["type"] == "output_text" || part["type"] == "text" {
							textParts = append(textParts, fmt.Sprint(part["text"]))
						}
					}
				}
			case "function_call":
				toolCalls = append(toolCalls, gateway.ToolCall{
					ID:        firstNonEmpty(fmt.Sprint(item["call_id"]), fmt.Sprint(item["id"])),
					Name:      fmt.Sprint(item["name"]),
					Arguments: firstNonEmpty(fmt.Sprint(item["arguments"]), "{}"),
				})
			}
		}
	}

	response := gateway.ChatResponse{
		Content:   strings.Join(textParts, ""),
		ToolCalls: toolCalls,
		Model:     fmt.Sprint(body["model"]),
	}
	response.FinishReason = "stop"
	if len(toolCalls) > 0 {
		response.FinishReason = "tool_calls"
	}
	if body["status"] == "incomplete" {
		response.FinishReason = "length"
	}

	if usage, ok := body["usage"].(map[string]any); ok {
		response.InputTokens = intOf(usage["input_tokens"])
		response.OutputTokens = intOf(usage["output_tokens"])
		if details, ok := usage["input_tokens_details"].(map[string]any); ok {
			response.CachedTokens = intOf(details["cached_tokens"])
		}
	}
	return response
}

// ChatStream 执行流式补全。
//
// 对应 responses.py:147。
func (p *ResponsesProvider) ChatStream(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
) (<-chan gateway.ChatResponse, error) {
	payload := p.BuildResponsesPayload(ctx, messages, model, opts, true)

	response, err := p.post(ctx, payload, true)
	if err != nil {
		return nil, err
	}

	out := make(chan gateway.ChatResponse, 16)
	go func() {
		defer close(out)
		defer func() { _ = response.Body.Close() }()
		p.pumpResponsesStream(ctx, response.Body, out)
	}()
	return out, nil
}

// pumpResponsesStream 解析 Responses 的事件流。
//
// 对应 _parse_stream。核心是 `done` 标志：只有收到 response.completed
// 才算成功。流提前结束时**丢弃已累积的工具调用并报错**——
// 把残缺的调用当成功返回，上层会发起一个参数不全的工具执行。
func (p *ResponsesProvider) pumpResponsesStream(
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
		toolCalls    []gateway.ToolCall
		inputTokens  int
		outputTokens int
		cachedTokens int
		done         bool
		malformed    int
	)

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}

		var event map[string]any
		if json.Unmarshal([]byte(raw), &event) != nil {
			malformed++
			continue
		}

		switch fmt.Sprint(event["type"]) {
		case EventOutputTextDelta:
			if delta := fmt.Sprint(event["delta"]); delta != "" {
				if !emit(gateway.ChatResponse{Content: delta}) {
					return
				}
			}

		case EventReasoningTextDelta:
			if delta := fmt.Sprint(event["delta"]); delta != "" {
				if !emit(gateway.ChatResponse{ReasoningContent: delta}) {
					return
				}
			}

		case EventOutputItemDone:
			item, ok := event["item"].(map[string]any)
			if !ok || item["type"] != "function_call" {
				continue
			}
			toolCalls = append(toolCalls, gateway.ToolCall{
				ID:        firstNonEmpty(fmt.Sprint(item["call_id"]), fmt.Sprint(item["id"])),
				Name:      fmt.Sprint(item["name"]),
				Arguments: firstNonEmpty(fmt.Sprint(item["arguments"]), "{}"),
			})

		case EventResponseCompleted:
			if response, ok := event["response"].(map[string]any); ok {
				if usage, ok := response["usage"].(map[string]any); ok {
					inputTokens = intOf(usage["input_tokens"])
					outputTokens = intOf(usage["output_tokens"])
					if details, ok := usage["input_tokens_details"].(map[string]any); ok {
						cachedTokens = intOf(details["cached_tokens"])
					}
				}
			}
			done = true

		case EventResponseFailed:
			message := "responses failed"
			if response, ok := event["response"].(map[string]any); ok {
				if errObj, ok := response["error"].(map[string]any); ok {
					if text := fmt.Sprint(errObj["message"]); text != "" {
						message = "responses failed: " + text
					}
				}
			}
			emit(errorResponse(message))
			return
		}
	}

	if done {
		finish := "stop"
		if len(toolCalls) > 0 {
			finish = "tool_calls"
		}
		emit(gateway.ChatResponse{
			ToolCalls:    toolCalls,
			FinishReason: finish,
			InputTokens:  inputTokens,
			OutputTokens: outputTokens,
			CachedTokens: cachedTokens,
		})
		return
	}

	// 没收到完成事件：明确报错，不把半截结果当成功。
	detail := "stream ended without a terminal event"
	if len(toolCalls) > 0 {
		detail += fmt.Sprintf("; dropped %d tool call(s) from an incomplete attempt", len(toolCalls))
	}
	if malformed > 0 {
		detail += fmt.Sprintf("; %d malformed SSE frame(s)", malformed)
	}
	emit(errorResponse("responses stream incomplete: " + detail))
}

// Embed 返回错误：Responses API 没有向量化端点。
func (p *ResponsesProvider) Embed(context.Context, string, string) (gateway.EmbeddingResponse, error) {
	return gateway.EmbeddingResponse{}, errors.New(
		"providers: Responses API 没有 embeddings 端点；" +
			"请用 chat-completions provider 或专门的 embeddings provider")
}

// Close 释放连接池。
func (p *ResponsesProvider) Close() error {
	p.client.CloseIdleConnections()
	return nil
}

// post 发送请求。stream 为 true 时返回未读完的响应。
func (p *ResponsesProvider) post(ctx context.Context, payload map[string]any, stream bool) (*http.Response, error) {
	key, err := p.currentKey(ctx)
	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("providers: 序列化请求: %w", err)
	}

	url := p.config.BaseURL + "/responses"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("providers: 构造请求: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)
	if stream {
		request.Header.Set("Accept", "text/event-stream")
	}
	if p.config.UserAgent != "" {
		request.Header.Set("User-Agent", p.config.UserAgent)
	}

	response, err := p.client.Do(request)
	if err != nil {
		return nil, gateway.NewError("上游请求失败", 0, "", err)
	}

	if response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		_ = response.Body.Close()
		return nil, gateway.NewError("上游返回错误状态", response.StatusCode, "",
			errors.New(truncate(string(raw), 500)))
	}
	return response, nil
}

func (p *ResponsesProvider) currentKey(ctx context.Context) (string, error) {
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

func errorResponse(message string) gateway.ChatResponse {
	return gateway.ChatResponse{FinishReason: "error", Message: message}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" && value != "<nil>" {
			return value
		}
	}
	return ""
}

func intOf(raw any) int {
	switch typed := raw.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	default:
		return 0
	}
}
