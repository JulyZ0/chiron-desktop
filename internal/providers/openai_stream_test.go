package providers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// sseServer 按给定的行序列返回 SSE 流。
func sseServer(t *testing.T, lines []string, checkBody func(map[string]any)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if checkBody != nil {
			var body map[string]any
			_ = jsonNewDecoder(r.Body).Decode(&body)
			checkBody(body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, line := range lines {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
}

func drainProvider(ch <-chan gateway.ChatResponse) []gateway.ChatResponse {
	var out []gateway.ChatResponse
	for chunk := range ch {
		out = append(out, chunk)
	}
	return out
}

func TestStreamContent(t *testing.T) {
	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"content":"Hello"},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{"content":" world"},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`,
		``,
		`data: [DONE]`,
	}, nil)
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{
		Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, err := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	chunks := drainProvider(stream)
	if len(chunks) != 3 {
		t.Fatalf("应收到 3 块，实际 %d", len(chunks))
	}
	if chunks[0].Content != "Hello" || chunks[1].Content != " world" {
		t.Fatalf("内容顺序不对：%+v", chunks)
	}
	// 最后一块带 finish_reason 与用量
	last := chunks[2]
	if last.FinishReason != "stop" {
		t.Fatalf("finish_reason 不对：%q", last.FinishReason)
	}
	if last.InputTokens != 10 || last.OutputTokens != 2 {
		t.Fatalf("用量不对：%+v", last)
	}
}

func TestStreamReasoningContent(t *testing.T) {
	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"reasoning_content":"thinking..."}}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
	}, nil)
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "deepseek", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, _ := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})

	chunks := drainProvider(stream)
	foundReasoning := false
	for _, chunk := range chunks {
		if chunk.ReasoningContent == "thinking..." {
			foundReasoning = true
		}
	}
	if !foundReasoning {
		t.Fatalf("应下发 reasoning_content：%+v", chunks)
	}
}

// 工具调用的 arguments 是分片下发的，必须按 index 累积。
func TestStreamAccumulatesToolCalls(t *testing.T) {
	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","function":{"name":"search","arguments":""}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"hello\"}"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
	}, nil)
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, _ := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	last := chunks[len(chunks)-1]
	if len(last.ToolCalls) != 1 {
		t.Fatalf("应有 1 个工具调用：%+v", last.ToolCalls)
	}
	if last.ToolCalls[0].Arguments != `{"q":"hello"}` {
		t.Fatalf("arguments 应被拼接完整，实际 %q", last.ToolCalls[0].Arguments)
	}
	// 有工具调用时 finish_reason 应被覆盖
	if last.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason 应为 tool_calls，实际 %q", last.FinishReason)
	}
}

// 多工具调用要按 index 分开累积。
func TestStreamMultipleToolCalls(t *testing.T) {
	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"a","arguments":"{}"}},{"index":1,"id":"c2","function":{"name":"b","arguments":"{}"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
	}, nil)
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, _ := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)
	last := chunks[len(chunks)-1]

	if len(last.ToolCalls) != 2 {
		t.Fatalf("应有 2 个工具调用：%+v", last.ToolCalls)
	}
	if last.ToolCalls[0].ID != "c1" || last.ToolCalls[1].ID != "c2" {
		t.Fatalf("index 顺序不对：%+v", last.ToolCalls)
	}
}

// 只有 usage 没有 choices 的独立块也要被读到。
func TestStreamUsageOnlyChunk(t *testing.T) {
	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"content":"x"}}]}`,
		``,
		`data: {"usage":{"prompt_tokens":100,"completion_tokens":20}}`,
		``,
		`data: [DONE]`,
	}, nil)
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, _ := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	// 没有 finish_reason 时也要补一个汇总块，否则 token 统计会丢
	last := chunks[len(chunks)-1]
	if last.InputTokens != 100 || last.OutputTokens != 20 {
		t.Fatalf("应补汇总块带用量：%+v", last)
	}
}

// 空行、注释（心跳）应被跳过，不打断流。
func TestStreamSkipsNoise(t *testing.T) {
	server := sseServer(t, []string{
		`: heartbeat`,
		``,
		`data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
	}, nil)
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, _ := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	if len(chunks) != 2 {
		t.Fatalf("应为 1 块内容 + 1 块汇总，实际 %d：%+v", len(chunks), chunks)
	}
	if chunks[0].Content != "ok" {
		t.Fatalf("内容不对：%+v", chunks[0])
	}
}

// 未知组合会带上 stream_options。
func TestStreamRequestsUsage(t *testing.T) {
	ResetStreamUsageCache()
	var sawStreamOptions bool

	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
	}, func(body map[string]any) {
		_, sawStreamOptions = body["stream_options"]
	})
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, err := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	drainProvider(stream)

	if !sawStreamOptions {
		t.Fatal("未知组合应请求 usage")
	}
}

// **降级重试**：400 且提到 stream_options 时，去掉该字段重试一次并记下组合。
func TestStreamDowngradesOnStreamOptionsRejection(t *testing.T) {
	ResetStreamUsageCache()

	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var body map[string]any
		_ = jsonNewDecoder(r.Body).Decode(&body)

		if _, hasOptions := body["stream_options"]; hasOptions {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"unsupported parameter: stream_options.include_usage"}`))
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "custom", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, err := provider.ChatStream(context.Background(), chatMessages(), "model-x", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("降级后应成功：%v", err)
	}
	chunks := drainProvider(stream)

	if attempts != 2 {
		t.Fatalf("应重试一次（共 2 次），实际 %d", attempts)
	}
	if len(chunks) == 0 || chunks[0].Content != "ok" {
		t.Fatalf("应拿到内容：%+v", chunks)
	}
	// 组合应被记下
	if !StreamUsageKnown("custom", "model-x") {
		t.Fatal("应记下该组合不支持 stream_options")
	}
}

// 记下之后不再尝试。
func TestStreamSkipsKnownRejection(t *testing.T) {
	ResetStreamUsageCache()
	markWithoutStreamUsage("custom", "model-y")

	var sawStreamOptions bool
	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
	}, func(body map[string]any) {
		_, sawStreamOptions = body["stream_options"]
	})
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "custom", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	stream, _ := provider.ChatStream(context.Background(), chatMessages(), "model-y", gateway.ChatOptions{})
	drainProvider(stream)

	if sawStreamOptions {
		t.Fatal("已知组合不该再请求 usage")
	}
}

// 别的 400（不涉及 stream_options）不该触发降级：
// 那样会把「模型名写错」误判成「不支持 usage」，重试一次还是失败，
// 但错误信息变成了另一个 400。
func TestStreamDoesNotDowngradeOnOtherErrors(t *testing.T) {
	ResetStreamUsageCache()

	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"model not found"}`))
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "custom", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	if _, err := provider.ChatStream(context.Background(), chatMessages(), "bad-model", gateway.ChatOptions{}); err == nil {
		t.Fatal("应失败")
	}
	if attempts != 1 {
		t.Fatalf("不该重试，实际请求 %d 次", attempts)
	}
}

func TestStreamHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "bad", HTTPClient: server.Client()})
	_, err := provider.ChatStream(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	if err == nil {
		t.Fatal("应报错")
	}
	if gateway.StatusOf(err) != 401 {
		t.Fatalf("应带 401，实际 %d", gateway.StatusOf(err))
	}
	if !strings.Contains(err.Error(), "invalid api key") {
		t.Fatalf("错误应含上游原因：%v", err)
	}
}

// 上下文取消应让流提前结束。
func TestStreamContextCancel(t *testing.T) {
	server := sseServer(t, []string{
		`data: {"choices":[{"delta":{"content":"a"}}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"b"}}]}`,
		``,
		`data: [DONE]`,
	}, nil)
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	ctx, cancel := context.WithCancel(context.Background())
	stream, _ := provider.ChatStream(ctx, chatMessages(), "m", gateway.ChatOptions{})
	cancel()
	drainProvider(stream) // 不该挂住
}

func TestIsStreamOptionsRejection(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{gateway.NewError("x", 400, "", errText("unsupported: stream_options")), true},
		{gateway.NewError("x", 422, "", errText("include_usage not allowed")), true},
		{gateway.NewError("x", 400, "", errText("model not found")), false},
		{gateway.NewError("x", 500, "", errText("stream_options error")), false},
		{errText("stream_options"), false}, // 无状态码
	}
	for _, c := range cases {
		if got := isStreamOptionsRejection(c.err); got != c.want {
			t.Errorf("isStreamOptionsRejection(%v) = %v，期望 %v", c.err, got, c.want)
		}
	}
}

type errText string

func (e errText) Error() string { return string(e) }
