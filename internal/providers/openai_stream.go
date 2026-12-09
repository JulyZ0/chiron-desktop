package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// withoutStreamUsage 记录「哪些 (provider, model) 不支持 stream_options」。
//
// 对应 openai.py:27 的 _WITHOUT_STREAM_USAGE。进程级记忆：
// 探明一次之后，同一个组合后续不再尝试，省掉每次多一个失败的请求。
var (
	withoutStreamUsageMu sync.RWMutex
	withoutStreamUsage   = map[string]struct{}{}
)

func streamUsageKey(provider, model string) string { return provider + "\x00" + model }

// StreamUsageKnown 判断某组合是否已知不支持 stream_options（供测试与诊断）。
func StreamUsageKnown(provider, model string) bool {
	withoutStreamUsageMu.RLock()
	defer withoutStreamUsageMu.RUnlock()
	_, known := withoutStreamUsage[streamUsageKey(provider, model)]
	return known
}

// ResetStreamUsageCache 清空记忆。测试用；生产上没必要——探明一次就该一直记住。
func ResetStreamUsageCache() {
	withoutStreamUsageMu.Lock()
	withoutStreamUsage = map[string]struct{}{}
	withoutStreamUsageMu.Unlock()
}

func markWithoutStreamUsage(provider, model string) {
	withoutStreamUsageMu.Lock()
	withoutStreamUsage[streamUsageKey(provider, model)] = struct{}{}
	withoutStreamUsageMu.Unlock()
}

// ChatStream 执行流式补全。
//
// 对应 openai.py:74 的 chat_stream。返回的 channel 关闭即结束；
// 所有错误也通过 channel 里的 ChatResponse 传递（finish_reason="error"），
// 与 gateway.Orchestrator 的约定一致。
func (p *OpenAIProvider) ChatStream(
	ctx context.Context,
	messages []gateway.ChatMessage,
	model string,
	opts gateway.ChatOptions,
) (<-chan gateway.ChatResponse, error) {
	body := p.BuildRequest(ctx, messages, model, opts, "")
	body["stream"] = true

	// 只有未知的组合才尝试要 usage。已知不支持的直接跳过，
	// 省掉一次必然 400 的往返。
	wantUsage := !StreamUsageKnown(p.config.Name, model)
	if wantUsage {
		body["stream_options"] = map[string]any{"include_usage": true}
	}

	response, err := p.openStream(ctx, body)
	if err != nil {
		// 诊断降级：400/422 且错误里提到 stream_options/include_usage，
		// 说明这个上游不认这个字段。记下来并去掉重试一次。
		if wantUsage && isStreamOptionsRejection(err) {
			markWithoutStreamUsage(p.config.Name, model)
			delete(body, "stream_options")
			response, err = p.openStream(ctx, body)
			if err != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	out := make(chan gateway.ChatResponse, 16)
	go func() {
		defer close(out)
		defer func() { _ = response.Body.Close() }()
		p.pumpStream(ctx, response.Body, out, p.config.Name, model)
	}()
	return out, nil
}

// isStreamOptionsRejection 判断错误是否为「上游不认 stream_options」。
//
// 对应 _blames_stream_options。必须同时满足状态码与文本两个条件：
// 只看状态码会把别的 400（比如模型名写错）误判成这个，然后丢掉 usage 重试，
// 结果还是失败，但错误信息变成了另一个 400，排查起来更绕。
func isStreamOptionsRejection(err error) bool {
	status := gateway.StatusOf(err)
	if status != 400 && status != 422 {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "stream_options") || strings.Contains(text, "include_usage")
}

// openStream 发起流式请求并返回未读完的响应。
func (p *OpenAIProvider) openStream(ctx context.Context, body map[string]any) (*http.Response, error) {
	key, err := p.currentKey(ctx)
	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("providers: 序列化请求: %w", err)
	}

	url := p.config.BaseURL + "/chat/completions"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(encoded)))
	if err != nil {
		return nil, fmt.Errorf("providers: 构造请求: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("Authorization", "Bearer "+key)
	if p.config.UserAgent != "" {
		request.Header.Set("User-Agent", p.config.UserAgent)
	}
	if strings.HasPrefix(p.config.Name, "opencode") {
		request.Header.Set("x-opencode-session", OpencodeSessionID(ctx, ""))
	}

	response, err := p.clientFor(key).Do(request)
	if err != nil {
		return nil, gateway.NewError("上游流式请求失败", 0, "", err)
	}

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		_ = response.Body.Close()
		return nil, gateway.NewError("上游返回错误状态", response.StatusCode, "",
			errors.New(truncate(string(raw), 500)))
	}
	return response, nil
}

// pumpStream 解析 SSE 并逐块下发。
//
// 累积的内容与工具调用在结束时汇总成一个带 finish_reason 与 usage 的块——
// 上层（gateway.Orchestrator 的流式路径）靠它判断是否继续、缓存与计费。
func (p *OpenAIProvider) pumpStream(
	ctx context.Context,
	reader io.Reader,
	out chan<- gateway.ChatResponse,
	providerName, model string,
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
		toolCalls     []gateway.ToolCall
		inputTokens   int
		outputTokens  int
		cachedTokens  int
		usageReported bool
	)

	scanner := bufio.NewScanner(reader)
	// 单行可能很长（一个完整的 delta 对象），默认 64KB 不够。
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			// 空行是事件分隔，冒号开头是注释（心跳）。都跳过。
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}

		var chunk openAIStreamChunk
		if json.Unmarshal([]byte(payload), &chunk) != nil {
			// 单块解析失败跳过而不是中止：SSE 里偶发的空行/心跳不该打断整条流。
			continue
		}

		// 只有 usage、没有 choices 的块（stream_options 的效果）
		if len(chunk.Choices) == 0 {
			if chunk.Usage != nil {
				inputTokens = chunk.Usage.PromptTokens
				outputTokens = chunk.Usage.CompletionTokens
				cachedTokens = gateway.CachedTokensFromUsage(chunk.Usage.AsMap())
			}
			continue
		}

		choice := chunk.Choices[0]

		if choice.Delta.ReasoningContent != "" {
			if !emit(gateway.ChatResponse{ReasoningContent: choice.Delta.ReasoningContent}) {
				return
			}
		}
		if choice.Delta.Content != "" {
			if !emit(gateway.ChatResponse{Content: choice.Delta.Content}) {
				return
			}
		}

		// 工具调用按 index 累积：arguments 是分片下发的。
		for _, delta := range choice.Delta.ToolCalls {
			for len(toolCalls) <= delta.Index {
				toolCalls = append(toolCalls, gateway.ToolCall{})
			}
			slot := &toolCalls[delta.Index]
			if delta.ID != "" {
				slot.ID = delta.ID
			}
			if delta.Function.Name != "" {
				slot.Name = delta.Function.Name
			}
			if delta.Function.Arguments != "" {
				slot.Arguments += delta.Function.Arguments
			}
		}

		if choice.FinishReason != "" {
			if chunk.Usage != nil {
				inputTokens = chunk.Usage.PromptTokens
				outputTokens = chunk.Usage.CompletionTokens
				cachedTokens = gateway.CachedTokensFromUsage(chunk.Usage.AsMap())
			}

			// 只保留有 ID 的调用：残缺的调用发出去会让上层构造出无效请求。
			var complete []gateway.ToolCall
			for _, call := range toolCalls {
				if call.ID != "" {
					complete = append(complete, call)
				}
			}

			finishReason := choice.FinishReason
			if len(complete) > 0 {
				finishReason = "tool_calls"
			}
			if !emit(gateway.ChatResponse{
				ToolCalls:    complete,
				FinishReason: finishReason,
				InputTokens:  inputTokens,
				OutputTokens: outputTokens,
				CachedTokens: cachedTokens,
			}) {
				return
			}
			usageReported = inputTokens > 0 || outputTokens > 0
		}
	}

	// 有些上游把 usage 放在最后一个独立块里、finish_reason 那步还没到。
	// 这种情况下补一个汇总块，否则 token 统计会丢。
	if !usageReported && (inputTokens > 0 || outputTokens > 0) {
		emit(gateway.ChatResponse{
			InputTokens:  inputTokens,
			OutputTokens: outputTokens,
			CachedTokens: cachedTokens,
			FinishReason: "stop",
		})
	}
}

// openAIStreamChunk 是 SSE 的一个数据块。
type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage"`
}
