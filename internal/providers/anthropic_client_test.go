package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

func TestAnthropicBuildRequest(t *testing.T) {
	provider := NewAnthropicProvider(AnthropicConfig{Name: "anthropic", BaseURL: "https://api.anthropic.com"})

	messages := []gateway.ChatMessage{
		{Role: "system", Content: "you are helpful"},
		{Role: "user", Content: "hi"},
	}
	body := provider.BuildAnthropicRequest(context.Background(), messages, "claude-3", gateway.ChatOptions{
		MaxTokens:   100,
		Temperature: 0.5,
	})

	// system 是单独字段，不在 messages 里
	if body["system"] != "you are helpful" {
		t.Fatalf("system 不对：%v", body["system"])
	}
	converted := body["messages"].([]map[string]any)
	if len(converted) != 1 {
		t.Fatalf("messages 应只剩 1 条：%v", converted)
	}
	if body["max_tokens"] != 100 {
		t.Fatalf("max_tokens 不对：%v", body["max_tokens"])
	}
	if body["temperature"] != 0.5 {
		t.Fatalf("temperature 不对：%v", body["temperature"])
	}
}

// max_tokens 是必填，未指定时有默认值。
func TestAnthropicBuildRequestDefaultMaxTokens(t *testing.T) {
	provider := NewAnthropicProvider(AnthropicConfig{Name: "anthropic"})
	body := provider.BuildAnthropicRequest(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})

	if body["max_tokens"] != AnthropicMaxOutputTokens {
		t.Fatalf("应为默认值 %d，实际 %v", AnthropicMaxOutputTokens, body["max_tokens"])
	}
}

// 空 system 不发这个字段。
func TestAnthropicBuildRequestOmitsEmptySystem(t *testing.T) {
	provider := NewAnthropicProvider(AnthropicConfig{Name: "anthropic"})
	body := provider.BuildAnthropicRequest(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})

	if _, exists := body["system"]; exists {
		t.Fatalf("空 system 不该出现在请求体：%v", body["system"])
	}
}

// Anthropic 没有 response_format。
func TestAnthropicDoesNotSupportResponseFormat(t *testing.T) {
	provider := NewAnthropicProvider(AnthropicConfig{Name: "anthropic"})
	if provider.SupportsResponseFormat() {
		t.Fatal("Anthropic 不支持 response_format")
	}
}

func TestAnthropicChatRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("路径不对：%q", r.URL.Path)
		}
		// Anthropic 用 x-api-key 而不是 Bearer
		if r.Header.Get("x-api-key") != "test-key" {
			t.Errorf("x-api-key 不对：%q", r.Header.Get("x-api-key"))
		}
		if r.Header.Get("anthropic-version") != AnthropicDefaultVersion {
			t.Errorf("版本头不对：%q", r.Header.Get("anthropic-version"))
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("不该用 Authorization：%q", r.Header.Get("Authorization"))
		}

		response := map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": "Hello "},
				{"type": "text", "text": "world"},
			},
			"stop_reason": "end_turn",
			"usage": map[string]any{
				"input_tokens":  10,
				"output_tokens": 5,
			},
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "test-key", HTTPClient: server.Client(),
	})

	response, err := provider.Chat(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "claude-3", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// 多个 text 块要拼接
	if response.Content != "Hello world" {
		t.Fatalf("内容应拼接，实际 %q", response.Content)
	}
	if response.InputTokens != 10 || response.OutputTokens != 5 {
		t.Fatalf("token 不对：%+v", response)
	}
}

func TestAnthropicChatToolUse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		response := map[string]any{
			"content": []map[string]any{{
				"type":  "tool_use",
				"id":    "toolu-1",
				"name":  "search",
				"input": map[string]any{"q": "hello"},
			}},
			"stop_reason": "tool_use",
			"usage":       map[string]any{"input_tokens": 10, "output_tokens": 5},
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	response, err := provider.Chat(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(response.ToolCalls) != 1 {
		t.Fatalf("应有 1 个工具调用：%+v", response.ToolCalls)
	}
	if response.ToolCalls[0].ID != "toolu-1" || response.ToolCalls[0].Name != "search" {
		t.Fatalf("工具字段不对：%+v", response.ToolCalls[0])
	}
	// input 对象要序列化成 JSON 字符串
	if !strings.Contains(response.ToolCalls[0].Arguments, `"q":"hello"`) {
		t.Fatalf("arguments 应为 JSON 字符串，实际 %q", response.ToolCalls[0].Arguments)
	}
	if response.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason 应为 tool_calls，实际 %q", response.FinishReason)
	}
}

// max_tokens 用完要报 length 而不是 stop。
func TestAnthropicChatMaxTokensFinishReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"trunc"}],"stop_reason":"max_tokens","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	response, err := provider.Chat(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if response.FinishReason != "length" {
		t.Fatalf("应为 length，实际 %q", response.FinishReason)
	}
}

// 缓存写入要单独统计。
func TestAnthropicChatCacheTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"x"}],"stop_reason":"end_turn",
			"usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":100,"cache_read_input_tokens":200}}`))
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	response, _ := provider.Chat(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})

	// 总输入 = 10 + 100 + 200
	if response.InputTokens != 310 {
		t.Fatalf("总输入应为 310，实际 %d", response.InputTokens)
	}
	if response.CachedTokens != 200 {
		t.Fatalf("缓存命中应为 200，实际 %d", response.CachedTokens)
	}
	if response.CacheWriteTokens != 100 {
		t.Fatalf("缓存写入应为 100，实际 %d", response.CacheWriteTokens)
	}
}

func TestAnthropicEmbedUnsupported(t *testing.T) {
	provider := NewAnthropicProvider(AnthropicConfig{Name: "anthropic"})
	_, err := provider.Embed(context.Background(), "text", "m")
	if err == nil {
		t.Fatal("Anthropic 没有 embedding API，应报错")
	}
	if !strings.Contains(err.Error(), "embedding") {
		t.Fatalf("错误信息应说明原因：%v", err)
	}
}

func TestAnthropicChatHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","message":"too many requests"}}`))
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	_, err := provider.Chat(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})
	if err == nil {
		t.Fatal("应报错")
	}
	if gateway.StatusOf(err) != 429 {
		t.Fatalf("应带 429，实际 %d", gateway.StatusOf(err))
	}
	if !strings.Contains(err.Error(), "rate_limit_error") {
		t.Fatalf("错误应含上游原因：%v", err)
	}
}

// ---------- 流式 ----------

func anthropicSSE(lines []string) []string {
	return lines
}

func TestAnthropicStreamText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"usage":{"input_tokens":10}}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" world"}}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}
		for _, line := range events {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, err := provider.ChatStream(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	chunks := drainProvider(stream)
	if len(chunks) != 3 {
		t.Fatalf("应为 2 块内容 + 1 块汇总，实际 %d：%+v", len(chunks), chunks)
	}
	if chunks[0].Content != "Hello" || chunks[1].Content != " world" {
		t.Fatalf("内容顺序不对：%+v", chunks)
	}

	last := chunks[2]
	if last.FinishReason != "stop" {
		t.Fatalf("finish_reason 不对：%q", last.FinishReason)
	}
	if last.InputTokens != 10 || last.OutputTokens != 5 {
		t.Fatalf("用量不对：%+v", last)
	}
}

// 工具参数是独立块：content_block_start 拿 id/name，delta 的 partial_json 累积。
func TestAnthropicStreamToolUse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`data: {"type":"message_start","message":{"usage":{"input_tokens":10}}}`,
			``,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu-1","name":"search"}}`,
			``,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"q\":"}}`,
			``,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"hello\"}"}}`,
			``,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":8}}`,
			``,
		}
		for _, line := range events {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	last := chunks[len(chunks)-1]
	if len(last.ToolCalls) != 1 {
		t.Fatalf("应有 1 个工具调用：%+v", last.ToolCalls)
	}
	// partial_json 要被累积成完整 JSON
	if last.ToolCalls[0].Arguments != `{"q":"hello"}` {
		t.Fatalf("arguments 应被拼接，实际 %q", last.ToolCalls[0].Arguments)
	}
	if last.ToolCalls[0].ID != "toolu-1" {
		t.Fatalf("id 不对：%q", last.ToolCalls[0].ID)
	}
	if last.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason 应为 tool_calls，实际 %q", last.FinishReason)
	}
}

// thinking_delta 要作为 reasoning_content 下发。
func TestAnthropicStreamThinking(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"pondering..."}}`,
			``,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			``,
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	if chunks[0].ReasoningContent != "pondering..." {
		t.Fatalf("应下发 reasoning：%+v", chunks[0])
	}
}

func TestAnthropicStreamMaxTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
			``,
			`data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":100}}`,
			``,
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	last := chunks[len(chunks)-1]
	if last.FinishReason != "length" {
		t.Fatalf("应为 length，实际 %q", last.FinishReason)
	}
}

func TestAnthropicStreamHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid x-api-key"}`))
	}))
	defer server.Close()

	provider := NewAnthropicProvider(AnthropicConfig{
		Name: "anthropic", BaseURL: server.URL, APIKey: "bad", HTTPClient: server.Client(),
	})
	if _, err := provider.ChatStream(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "m", gateway.ChatOptions{}); err == nil {
		t.Fatal("应报错")
	}
}

func TestAnthropicInputAsString(t *testing.T) {
	// 对象转 JSON 字符串
	block := anthropicContentBlock{Input: json.RawMessage(`{"a":1}`)}
	if block.InputAsString() != `{"a":1}` {
		t.Fatalf("应序列化成 JSON：%q", block.InputAsString())
	}
	// 空 input
	block = anthropicContentBlock{}
	if block.InputAsString() != "{}" {
		t.Fatalf("空 input 应为 {}，实际 %q", block.InputAsString())
	}
	// 已是字符串
	block = anthropicContentBlock{Input: json.RawMessage(`"already"`)}
	if block.InputAsString() != "already" {
		t.Fatalf("字符串应原样返回：%q", block.InputAsString())
	}
}

// 编译期确认满足接口。
func TestAnthropicImplementsProvider(t *testing.T) {
	var _ gateway.LLMProvider = NewAnthropicProvider(AnthropicConfig{Name: "anthropic"})
}
