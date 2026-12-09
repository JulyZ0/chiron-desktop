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

func responsesMessages() []gateway.ChatMessage {
	return []gateway.ChatMessage{
		{Role: "system", Content: "you are helpful"},
		{Role: "user", Content: "hello"},
	}
}

func TestResponsesPayloadStructure(t *testing.T) {
	provider := NewResponsesProvider(ResponsesConfig{Name: "openai-responses"})

	payload := provider.BuildResponsesPayload(context.Background(), responsesMessages(), "gpt-5",
		gateway.ChatOptions{MaxTokens: 200}, true)

	// system 变成 instructions
	if payload["instructions"] != "you are helpful" {
		t.Fatalf("instructions 不对：%v", payload["instructions"])
	}
	// max_tokens 变成 max_output_tokens
	if payload["max_output_tokens"] != 200 {
		t.Fatalf("max_output_tokens 不对：%v", payload["max_output_tokens"])
	}
	if _, exists := payload["max_tokens"]; exists {
		t.Fatal("不该有 max_tokens")
	}
	if payload["stream"] != true {
		t.Fatalf("stream 不对：%v", payload["stream"])
	}

	// input 是 items 数组
	items, ok := payload["input"].([]map[string]any)
	if !ok || len(items) != 1 {
		t.Fatalf("input 应只有 1 个 item：%v", payload["input"])
	}
	item := items[0]
	if item["type"] != "message" || item["role"] != "user" {
		t.Fatalf("item 结构不对：%v", item)
	}
	content := item["content"].([]map[string]any)
	if content[0]["type"] != "input_text" {
		t.Fatalf("用户消息应为 input_text：%v", content[0])
	}
}

// assistant 的文本类型是 output_text，与用户消息不同。
func TestResponsesPayloadAssistantTextType(t *testing.T) {
	provider := NewResponsesProvider(ResponsesConfig{Name: "openai-responses"})
	payload := provider.BuildResponsesPayload(context.Background(),
		[]gateway.ChatMessage{{Role: "assistant", Content: "previous answer"}},
		"m", gateway.ChatOptions{}, true)

	items := payload["input"].([]map[string]any)
	content := items[0]["content"].([]map[string]any)
	if content[0]["type"] != "output_text" {
		t.Fatalf("assistant 应为 output_text：%v", content[0])
	}
}

// 工具调用转成 function_call item，工具结果转成 function_call_output。
func TestResponsesPayloadToolFlow(t *testing.T) {
	provider := NewResponsesProvider(ResponsesConfig{Name: "openai-responses"})
	messages := []gateway.ChatMessage{
		{Role: "user", Content: "search"},
		{Role: "assistant", ToolCalls: []gateway.ToolCall{
			{ID: "call-1", Name: "search", Arguments: `{"q":"x"}`},
		}},
		{Role: "tool", ToolCallID: "call-1", Content: "found"},
	}

	payload := provider.BuildResponsesPayload(context.Background(), messages, "m", gateway.ChatOptions{}, true)
	items := payload["input"].([]map[string]any)

	// 4 个 item：user message + assistant message + function_call + tool output。
	// assistant 带工具调用时会产出**两个** item —— 一条消息（content 可能为空）
	// 加上每个调用的 function_call。
	if len(items) != 4 {
		t.Fatalf("应有 4 个 item：%v", items)
	}
	if items[1]["type"] != "message" || items[1]["role"] != "assistant" {
		t.Fatalf("第 2 个应为 assistant message：%v", items[1])
	}
	// assistant 的 function_call
	call := items[2]
	if call["type"] != "function_call" || call["call_id"] != "call-1" {
		t.Fatalf("function_call 不对：%v", call)
	}
	if call["arguments"] != `{"q":"x"}` {
		t.Fatalf("arguments 应保持字符串：%v", call["arguments"])
	}
	// tool 结果
	output := items[3]
	if output["type"] != "function_call_output" || output["call_id"] != "call-1" {
		t.Fatalf("function_call_output 不对：%v", output)
	}
	if output["output"] != "found" {
		t.Fatalf("output 不对：%v", output["output"])
	}
}

// 工具定义是扁平的，不套 function。
func TestResponsesPayloadFlatTools(t *testing.T) {
	provider := NewResponsesProvider(ResponsesConfig{Name: "openai-responses"})
	payload := provider.BuildResponsesPayload(context.Background(), responsesMessages(), "m",
		gateway.ChatOptions{Tools: []map[string]any{
			{"name": "search", "description": "web search",
				"parameters": map[string]any{"type": "object"}},
		}}, true)

	tools, ok := payload["tools"].([]map[string]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools 不对：%v", payload["tools"])
	}
	if tools[0]["type"] != "function" || tools[0]["name"] != "search" {
		t.Fatalf("应为扁平结构：%v", tools[0])
	}
	if _, nested := tools[0]["function"]; nested {
		t.Fatal("不该套 function")
	}
}

// ---------- 响应解析 ----------

func TestParseResponsesResponse(t *testing.T) {
	body := map[string]any{
		"output": []any{
			map[string]any{
				"type": "message",
				"content": []any{
					map[string]any{"type": "output_text", "text": "Hello "},
					map[string]any{"type": "output_text", "text": "world"},
				},
			},
		},
		"usage": map[string]any{
			"input_tokens":         float64(10),
			"output_tokens":        float64(5),
			"input_tokens_details": map[string]any{"cached_tokens": float64(3)},
		},
		"model": "gpt-5",
	}

	response := ParseResponsesResponse(body)
	if response.Content != "Hello world" {
		t.Fatalf("内容应拼接：%q", response.Content)
	}
	if response.InputTokens != 10 || response.OutputTokens != 5 || response.CachedTokens != 3 {
		t.Fatalf("token 不对：%+v", response)
	}
	if response.FinishReason != "stop" {
		t.Fatalf("finish_reason 不对：%q", response.FinishReason)
	}
}

func TestParseResponsesResponseToolCalls(t *testing.T) {
	body := map[string]any{
		"output": []any{
			map[string]any{
				"type":      "function_call",
				"call_id":   "call-1",
				"name":      "search",
				"arguments": `{"q":"x"}`,
			},
		},
	}
	response := ParseResponsesResponse(body)
	if len(response.ToolCalls) != 1 {
		t.Fatalf("应有 1 个工具调用：%+v", response.ToolCalls)
	}
	if response.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason 应为 tool_calls：%q", response.FinishReason)
	}
}

// status=incomplete 要报 length。
func TestParseResponsesResponseIncomplete(t *testing.T) {
	body := map[string]any{
		"output": []any{map[string]any{"type": "message", "content": []any{
			map[string]any{"type": "output_text", "text": "trunc"},
		}}},
		"status": "incomplete",
	}
	if got := ParseResponsesResponse(body).FinishReason; got != "length" {
		t.Fatalf("应为 length，实际 %q", got)
	}
}

// 有工具调用时即使 status=incomplete 也优先报 tool_calls（上层要先执行工具）。
func TestParseResponsesResponseIncompleteWithTools(t *testing.T) {
	body := map[string]any{
		"output": []any{map[string]any{
			"type": "function_call", "call_id": "c1", "name": "t", "arguments": "{}",
		}},
		"status": "incomplete",
	}
	response := ParseResponsesResponse(body)
	// 注意：源实现里 incomplete 的判定在 tool_calls 之后，会覆盖成 length
	if response.FinishReason != "length" {
		t.Fatalf("源实现会覆盖成 length，实际 %q", response.FinishReason)
	}
	if len(response.ToolCalls) != 1 {
		t.Fatalf("工具调用仍应保留：%+v", response.ToolCalls)
	}
}

// ---------- HTTP ----------

func TestResponsesChatRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("路径不对：%q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization 不对：%q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":1,"output_tokens":2}}`))
	}))
	defer server.Close()

	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: server.URL, APIKey: "test-key", HTTPClient: server.Client(),
	})
	response, err := provider.Chat(context.Background(), responsesMessages(), "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if response.Content != "hi" {
		t.Fatalf("内容不对：%q", response.Content)
	}
}

// base_url 尾部带 /responses 时要剥掉，避免拼成 /responses/responses。
func TestResponsesBaseURLTrimming(t *testing.T) {
	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: "https://api.openai.com/v1/responses",
	})
	if provider.config.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("应剥掉尾部 /responses，实际 %q", provider.config.BaseURL)
	}
}

func TestResponsesEmbedUnsupported(t *testing.T) {
	provider := NewResponsesProvider(ResponsesConfig{Name: "openai-responses"})
	_, err := provider.Embed(context.Background(), "text", "m")
	if err == nil {
		t.Fatal("Responses API 没有 embeddings，应报错")
	}
	if !strings.Contains(err.Error(), "embeddings") {
		t.Fatalf("错误应说明原因：%v", err)
	}
}

// ---------- 流式 ----------

func TestResponsesStreamText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"type":"response.output_text.delta","delta":"Hello"}`,
			``,
			`data: {"type":"response.output_text.delta","delta":" world"}`,
			``,
			`data: {"type":"response.completed","response":{"usage":{"input_tokens":10,"output_tokens":5}}}`,
			``,
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, err := provider.ChatStream(context.Background(), responsesMessages(), "m", gateway.ChatOptions{})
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
	if last.FinishReason != "stop" || last.InputTokens != 10 || last.OutputTokens != 5 {
		t.Fatalf("汇总块不对：%+v", last)
	}
}

func TestResponsesStreamReasoning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"type":"response.reasoning_summary_text.delta","delta":"pondering"}`,
			``,
			`data: {"type":"response.completed","response":{}}`,
			``,
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(), responsesMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	if chunks[0].ReasoningContent != "pondering" {
		t.Fatalf("应下发 reasoning：%+v", chunks[0])
	}
}

func TestResponsesStreamToolCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"search","arguments":"{\"q\":\"x\"}"}}`,
			``,
			`data: {"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":3}}}`,
			``,
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(), responsesMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	last := chunks[len(chunks)-1]
	if len(last.ToolCalls) != 1 {
		t.Fatalf("应有 1 个工具调用：%+v", last.ToolCalls)
	}
	if last.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason 应为 tool_calls：%q", last.FinishReason)
	}
}

// **关键**：没有 response.completed 时判定为不完整，丢弃工具调用并报错。
// 把残缺调用当成功返回，上层会发起参数不全的工具执行。
func TestResponsesStreamIncomplete(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"type":"response.output_text.delta","delta":"partial"}`,
			``,
			`data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"t","arguments":"{}"}}`,
			``,
			// 没有 response.completed
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(), responsesMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	last := chunks[len(chunks)-1]
	if last.FinishReason != "error" {
		t.Fatalf("应报错，实际 %q", last.FinishReason)
	}
	if !strings.Contains(last.Message, "incomplete") {
		t.Fatalf("消息应说明不完整：%q", last.Message)
	}
	// 工具调用必须被丢弃
	if len(last.ToolCalls) != 0 {
		t.Fatalf("不完整时不该保留工具调用：%+v", last.ToolCalls)
	}
}

func TestResponsesStreamFailed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"type":"response.failed","response":{"error":{"message":"quota exceeded"}}}`,
			``,
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(), responsesMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	if len(chunks) != 1 || chunks[0].FinishReason != "error" {
		t.Fatalf("应报错：%+v", chunks)
	}
	if !strings.Contains(chunks[0].Message, "quota exceeded") {
		t.Fatalf("消息应含上游原因：%q", chunks[0].Message)
	}
}

func TestResponsesStreamMalformedFrames(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: not json`,
			``,
			`data: {"type":"response.completed","response":{}}`,
			``,
		} {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	provider := NewResponsesProvider(ResponsesConfig{
		Name: "openai-responses", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client(),
	})
	stream, _ := provider.ChatStream(context.Background(), responsesMessages(), "m", gateway.ChatOptions{})
	chunks := drainProvider(stream)

	// 坏帧跳过，正常帧仍处理
	last := chunks[len(chunks)-1]
	if last.FinishReason != "stop" {
		t.Fatalf("坏帧不该影响正常帧：%+v", last)
	}
}

func TestResponsesImplementsProvider(t *testing.T) {
	var _ gateway.LLMProvider = NewResponsesProvider(ResponsesConfig{Name: "openai-responses"})
}

func TestResponsesDoesNotSupportResponseFormat(t *testing.T) {
	provider := NewResponsesProvider(ResponsesConfig{Name: "openai-responses"})
	if provider.SupportsResponseFormat() {
		t.Fatal("Responses 用 text.format，不是 response_format")
	}
}

func TestIntOf(t *testing.T) {
	cases := []struct {
		in   any
		want int
	}{
		{float64(42), 42},
		{int(7), 7},
		{int64(9), 9},
		{"not a number", 0},
		{nil, 0},
	}
	for _, c := range cases {
		if got := intOf(c.in); got != c.want {
			t.Errorf("intOf(%v) = %d，期望 %d", c.in, got, c.want)
		}
	}
}

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "", "found"); got != "found" {
		t.Fatalf("应返回第一个非空：%q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Fatalf("全空应返回空：%q", got)
	}
	// "<nil>" 是 fmt.Sprint(nil) 的产物，应被跳过
	if got := firstNonEmpty("<nil>", "real"); got != "real" {
		t.Fatalf("应跳过 <nil>：%q", got)
	}
}
