package gateway

import (
	"context"
)

// ToolCall 是模型请求调用一个工具。对应 provider.py:33。
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToDict 转成 OpenAI 兼容的工具调用结构。
//
// 对应 ToolCall.to_dict。`type: "function"` 是协议要求的固定值——
// 目前所有 provider 只支持函数型工具，但字段不能省。
func (t ToolCall) ToDict() map[string]any {
	return map[string]any{
		"id":   t.ID,
		"type": "function",
		"function": map[string]any{
			"name":      t.Name,
			"arguments": t.Arguments,
		},
	}
}

// ChatMessage 是一条对话消息。对应 provider.py:10。
//
// Content 用 any 是因为它既可以是纯文本，也可以是多模态内容块列表
// （图片、音频等）。类型判断交给序列化与上层。
type ChatMessage struct {
	Role string `json:"role"`
	// Content 是 string 或 []map[string]any（多模态块）。
	Content any `json:"content,omitempty"`
	// ToolCallID 在 role=tool 时指向被回应的调用。
	ToolCallID string `json:"tool_call_id,omitempty"`
	// ToolCalls 在 role=assistant 且要发起调用时非空。
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// CacheBreakpoint 标记 Anthropic 的 prompt cache 断点。
	CacheBreakpoint bool `json:"cache_breakpoint,omitempty"`
}

// ToDict 转成 OpenAI 兼容的消息结构。
//
// 对应 ChatMessage.to_dict。一处细节：带 tool_calls 时，如果 content 为空要
// 显式发 null 而不是空串。部分 provider 对 `content: ""` + tool_calls 的组合
// 会报错，只认 `content: null`。
func (m ChatMessage) ToDict() map[string]any {
	out := map[string]any{"role": m.Role}

	if len(m.ToolCalls) > 0 {
		if m.Content == nil || m.Content == "" {
			out["content"] = nil
		} else {
			out["content"] = m.Content
		}
		calls := make([]map[string]any, len(m.ToolCalls))
		for i, call := range m.ToolCalls {
			calls[i] = call.ToDict()
		}
		out["tool_calls"] = calls
	} else {
		out["content"] = m.Content
	}

	if m.ToolCallID != "" {
		out["tool_call_id"] = m.ToolCallID
	}
	return out
}

// Text 返回纯文本内容；内容不是字符串时返回空串。
func (m ChatMessage) Text() string {
	if text, ok := m.Content.(string); ok {
		return text
	}
	return ""
}

// ChatResponse 是一次对话补全的结果。对应 provider.py:45。
type ChatResponse struct {
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content"`
	ToolCalls        []ToolCall `json:"tool_calls"`
	FinishReason     string     `json:"finish_reason"`
	Message          string     `json:"message"`
	ErrorCode        string     `json:"error_code"`

	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CachedTokens     int `json:"cached_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`

	Provider  string  `json:"provider"`
	Model     string  `json:"model"`
	LatencyMS float64 `json:"latency_ms"`
}

// TotalTokens 返回输入加输出的总量。
func (r ChatResponse) TotalTokens() int {
	return r.InputTokens + r.OutputTokens
}

// HasToolCalls 表示结果里是否包含工具调用。
func (r ChatResponse) HasToolCalls() bool {
	return len(r.ToolCalls) > 0
}

// EmbeddingResponse 是一次向量化结果。对应 provider.py:78。
type EmbeddingResponse struct {
	Embedding []float64 `json:"embedding"`
	Tokens    int       `json:"tokens"`
}

// CachedTokensFromUsage 从 provider 的 usage 结构里提取「命中缓存的 token 数」。
//
// 对应 cached_tokens_from_usage。三家 provider 放着同一个数字的字段名都不一样：
//   - OpenAI：prompt_tokens_details.cached_tokens
//   - DeepSeek / Moonshot：prompt_cache_hit_tokens
//   - Anthropic：cache_read_input_tokens
//
// 传进来的通常是 map[string]any（解析后的 JSON）。取不到时返回 0。
func CachedTokensFromUsage(usage map[string]any) int {
	if usage == nil {
		return 0
	}

	// OpenAI：嵌套一层
	if details, ok := usage["prompt_tokens_details"].(map[string]any); ok {
		if value, ok := positiveInt(details["cached_tokens"]); ok {
			return value
		}
	}
	if value, ok := positiveInt(usage["prompt_cache_hit_tokens"]); ok {
		return value
	}
	if value, ok := positiveInt(usage["cache_read_input_tokens"]); ok {
		return value
	}
	return 0
}

// positiveInt 只接受正整数值。
//
// 对应源实现的 `isinstance(value, int) and value > 0`：0 与负数都当作「没有」，
// 让下一个候选字段有机会被读到。
func positiveInt(raw any) (int, bool) {
	switch typed := raw.(type) {
	case int:
		if typed > 0 {
			return typed, true
		}
	case int64:
		if typed > 0 {
			return int(typed), true
		}
	case float64:
		if typed > 0 {
			return int(typed), true
		}
	}
	return 0, false
}

// LLMProvider 是对话模型提供方的统一接口。对应 provider.py:84。
//
// Go 里用接口而不是抽象类——Go 没有继承，接口足够。
type LLMProvider interface {
	// Name 是 provider 的标识（如 "openai"）。
	Name() string
	// SupportsResponseFormat 表示是否支持 JSON schema 约束输出。
	SupportsResponseFormat() bool
	// Chat 执行一次非流式补全。
	//
	// 必须接受 ctx：上游调用可能挂住几十秒，没有 ctx 就无法取消或设超时，
	// 一次故障会拖垮整个请求队列。
	Chat(ctx context.Context, messages []ChatMessage, model string, opts ChatOptions) (ChatResponse, error)
	// ChatStream 执行流式补全，逐个返回增量。
	ChatStream(ctx context.Context, messages []ChatMessage, model string, opts ChatOptions) (<-chan ChatResponse, error)
	// Embed 把文本向量化。
	Embed(ctx context.Context, text, model string) (EmbeddingResponse, error)
	// Close 释放连接池等资源。
	Close() error
}

// ChatOptions 是补全的可选参数。
//
// 对应 chat/chat_stream 的关键字参数。零值即默认：
// MaxTokens=0 表示不限制，Temperature=0 时用 DefaultTemperature。
type ChatOptions struct {
	MaxTokens      int
	Temperature    float64
	Tools          []map[string]any
	ResponseFormat map[string]any
}

// DefaultTemperature 是未指定温度时的默认值。对应 provider.py 的 0.7。
const DefaultTemperature = 0.7

// EffectiveTemperature 返回实际使用的温度。
//
// 用 0 表示「未指定」而不是「完全确定性」：多数 provider 的 temperature=0
// 是合法值但不常用，把它当作未指定更符合调用方的直觉。
func (o ChatOptions) EffectiveTemperature() float64 {
	if o.Temperature == 0 {
		return DefaultTemperature
	}
	return o.Temperature
}
