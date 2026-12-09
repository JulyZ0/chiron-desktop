package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

func chatMessages() []gateway.ChatMessage {
	return []gateway.ChatMessage{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "hello"},
	}
}

func TestBuildRequestBasics(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: "https://api.openai.com/v1"})

	body := provider.BuildRequest(context.Background(), chatMessages(), "gpt-4o", gateway.ChatOptions{
		MaxTokens:   100,
		Temperature: 0.3,
	}, "")

	if body["model"] != "gpt-4o" {
		t.Fatalf("model 不对：%v", body["model"])
	}
	if body["max_tokens"] != 100 {
		t.Fatalf("max_tokens 不对：%v", body["max_tokens"])
	}
	if body["temperature"] != 0.3 {
		t.Fatalf("temperature 不对：%v", body["temperature"])
	}

	messages, ok := body["messages"].([]map[string]any)
	if !ok || len(messages) != 2 {
		t.Fatalf("messages 不对：%v", body["messages"])
	}
	if messages[0]["role"] != "system" {
		t.Fatalf("role 丢失：%v", messages[0])
	}
}

// max_tokens=0 时**不发**这个字段：发 0 会被某些上游当成「最多 0 个 token」。
func TestBuildRequestOmitsZeroMaxTokens(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai"})
	body := provider.BuildRequest(context.Background(), chatMessages(), "m", gateway.ChatOptions{}, "")

	if _, exists := body["max_tokens"]; exists {
		t.Fatalf("max_tokens=0 不该出现在请求体：%v", body["max_tokens"])
	}
}

// 温度未指定时用默认值 0.7。
func TestBuildRequestDefaultTemperature(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai"})
	body := provider.BuildRequest(context.Background(), chatMessages(), "m", gateway.ChatOptions{}, "")
	if body["temperature"] != gateway.DefaultTemperature {
		t.Fatalf("应用默认温度，实际 %v", body["temperature"])
	}
}

// 裸 function 定义要补上 type 包装。
func TestBuildRequestConvertsTools(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai"})

	// 裸定义
	body := provider.BuildRequest(context.Background(), chatMessages(), "m", gateway.ChatOptions{
		Tools: []map[string]any{{"name": "search", "description": "web search"}},
	}, "")
	tools, ok := body["tools"].([]map[string]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools 不对：%v", body["tools"])
	}
	if tools[0]["type"] != "function" {
		t.Fatalf("应补 type，实际 %v", tools[0])
	}
	if _, ok := tools[0]["function"].(map[string]any); !ok {
		t.Fatalf("应包成 function 对象：%v", tools[0])
	}
	if body["tool_choice"] != "auto" {
		t.Fatalf("tool_choice 应为 auto，实际 %v", body["tool_choice"])
	}

	// 已包装的不该重复包装
	body = provider.BuildRequest(context.Background(), chatMessages(), "m", gateway.ChatOptions{
		Tools: []map[string]any{{"type": "function", "function": map[string]any{"name": "x"}}},
	}, "")
	tools = body["tools"].([]map[string]any)
	if _, hasFunction := tools[0]["function"].(map[string]any)["function"]; hasFunction {
		t.Fatal("不该重复包装")
	}
}

func TestBuildRequestReasoningParams(t *testing.T) {
	ctx := WithLLMEffort(context.Background(), "high")

	// OpenAI：顶层
	openai := NewOpenAIProvider(OpenAIConfig{Name: "openai"})
	body := openai.BuildRequest(ctx, chatMessages(), "gpt-4o", gateway.ChatOptions{}, "")
	if body["reasoning_effort"] != "high" {
		t.Fatalf("OpenAI 应有顶层 reasoning_effort：%v", body)
	}

	// Anthropic：嵌套 thinking
	anthropic := NewOpenAIProvider(OpenAIConfig{Name: "anthropic"})
	body = anthropic.BuildRequest(ctx, chatMessages(), "claude-3", gateway.ChatOptions{}, "")
	thinking, ok := body["thinking"].(map[string]any)
	if !ok || thinking["type"] != "enabled" {
		t.Fatalf("Anthropic 应有嵌套 thinking：%v", body)
	}

	// DeepSeek：不加任何参数
	deepseek := NewOpenAIProvider(OpenAIConfig{Name: "deepseek"})
	body = deepseek.BuildRequest(ctx, chatMessages(), "deepseek-chat", gateway.ChatOptions{}, "")
	if _, exists := body["reasoning_effort"]; exists {
		t.Fatalf("DeepSeek 不该有 reasoning 参数：%v", body)
	}
}

// opencode 系列要带会话头，否则会话会被上游拆散。
func TestBuildRequestOpencodeSession(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "opencode-go"})
	ctx := WithLLMSessionID(context.Background(), "sess-42")

	body := provider.BuildRequest(ctx, chatMessages(), "m", gateway.ChatOptions{}, "")
	headers, ok := body["extra_headers"].(map[string]any)
	if !ok {
		t.Fatalf("opencode 应带 extra_headers：%v", body)
	}
	if headers["x-opencode-session"] != "sess-42" {
		t.Fatalf("会话头不对：%v", headers)
	}

	// 非 opencode 不带
	other := NewOpenAIProvider(OpenAIConfig{Name: "openai"})
	body = other.BuildRequest(ctx, chatMessages(), "m", gateway.ChatOptions{}, "")
	if _, exists := body["extra_headers"]; exists {
		t.Fatalf("非 opencode 不该带会话头：%v", body)
	}
}

// ---------- 真实 HTTP 往返 ----------

func TestChatRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("路径不对：%q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization 不对：%q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type 不对：%q", r.Header.Get("Content-Type"))
		}

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "gpt-4o" {
			t.Errorf("model 不对：%v", body["model"])
		}

		response := map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"content": "hi there"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     10,
				"completion_tokens": 5,
				"total_tokens":      15,
			},
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{
		Name:       "openai",
		BaseURL:    server.URL,
		APIKey:     "test-key",
		UserAgent:  "chiron-test",
		HTTPClient: server.Client(),
	})

	response, err := provider.Chat(context.Background(), chatMessages(), "gpt-4o", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if response.Content != "hi there" {
		t.Fatalf("内容不对：%q", response.Content)
	}
	if response.FinishReason != "stop" {
		t.Fatalf("finish_reason 不对：%q", response.FinishReason)
	}
	if response.InputTokens != 10 || response.OutputTokens != 5 {
		t.Fatalf("token 不对：%+v", response)
	}
}

func TestChatParsesToolCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		response := map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"content": "",
					"tool_calls": []map[string]any{{
						"id": "call-1",
						"function": map[string]any{
							"name":      "search",
							"arguments": `{"q":"x"}`,
						},
					}},
				},
				"finish_reason": "stop",
			}},
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	response, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(response.ToolCalls) != 1 {
		t.Fatalf("应有 1 个工具调用：%+v", response.ToolCalls)
	}
	if response.ToolCalls[0].ID != "call-1" || response.ToolCalls[0].Name != "search" {
		t.Fatalf("工具调用解析不对：%+v", response.ToolCalls[0])
	}
	// 有工具调用时 finish_reason 应以实际行为为准
	if response.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason 应为 tool_calls，实际 %q", response.FinishReason)
	}
}

// 缓存 token 从各家不同的字段名里提取。
func TestChatParsesCachedTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		response := map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"content": "x"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":           100,
				"completion_tokens":       10,
				"prompt_cache_hit_tokens": 60,
			},
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "deepseek", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	response, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if response.CachedTokens != 60 {
		t.Fatalf("应提取缓存 token 60，实际 %d", response.CachedTokens)
	}
}

func TestChatHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "bad", HTTPClient: server.Client()})
	_, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{})
	if err == nil {
		t.Fatal("应报错")
	}
	if gateway.StatusOf(err) != 401 {
		t.Fatalf("应带状态码 401，实际 %d", gateway.StatusOf(err))
	}
	// 错误里要带响应体：上游的真实原因几乎总在 body 里
	if !strings.Contains(err.Error(), "invalid api key") {
		t.Fatalf("错误应含上游原因：%v", err)
	}
}

func TestChatMalformedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	if _, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{}); err == nil {
		t.Fatal("应报错")
	}
}

func TestChatEmptyChoices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	if _, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{}); err == nil {
		t.Fatal("应报错")
	}
}

func TestChatMissingAPIKey(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: "http://unused"})
	if _, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{}); err == nil {
		t.Fatal("缺 key 应报错")
	}
}

func TestEmbedRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			t.Errorf("路径不对：%q", r.URL.Path)
		}
		response := map[string]any{
			"data":  []map[string]any{{"embedding": []float64{0.1, 0.2, 0.3}}},
			"usage": map[string]any{"total_tokens": 7},
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai", BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	response, err := provider.Embed(context.Background(), "hello", "text-embedding-3-small")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(response.Embedding) != 3 {
		t.Fatalf("向量长度不对：%d", len(response.Embedding))
	}
	if response.Tokens != 7 {
		t.Fatalf("token 数不对：%d", response.Tokens)
	}
}

// ---------- 密钥轮换 ----------

type stubResolver struct {
	key      string
	reported []string
	err      error
}

func (s *stubResolver) Resolve(context.Context) (string, string, error) {
	if s.err != nil {
		return "", "", s.err
	}
	return s.key, "id-" + s.key, nil
}

func (s *stubResolver) ReportFailure(_ context.Context, id string) error {
	s.reported = append(s.reported, id)
	return nil
}

func TestChatUsesKeyResolver(t *testing.T) {
	var seenAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	resolver := &stubResolver{key: "pool-key"}
	provider := NewOpenAIProvider(OpenAIConfig{
		Name: "openai", BaseURL: server.URL, HTTPClient: server.Client(),
	}).WithKeyResolver(resolver)

	if _, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{}); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if seenAuth != "Bearer pool-key" {
		t.Fatalf("应使用密钥池的 key，实际 %q", seenAuth)
	}
}

func TestChatKeyResolverError(t *testing.T) {
	resolver := &stubResolver{err: errors.New("no usable key")}
	provider := NewOpenAIProvider(OpenAIConfig{
		Name: "openai", BaseURL: "http://unused", HTTPClient: &http.Client{Timeout: time.Second},
	}).WithKeyResolver(resolver)

	if _, err := provider.Chat(context.Background(), chatMessages(), "m", gateway.ChatOptions{}); err == nil {
		t.Fatal("密钥池报错时应失败")
	}
}

func TestClientCacheBounded(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai"})

	for i := 0; i < ClientCacheMax+5; i++ {
		_ = provider.clientFor(string(rune('a' + i)))
	}

	provider.mu.Lock()
	size := len(provider.clientCache)
	provider.mu.Unlock()

	if size > ClientCacheMax {
		t.Fatalf("客户端缓存应不超过 %d，实际 %d", ClientCacheMax, size)
	}
}

func TestBaseURLTrimming(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{BaseURL: "https://api.example.com/v1///"})
	if provider.config.BaseURL != "https://api.example.com/v1" {
		t.Fatalf("应去掉尾部斜杠，实际 %q", provider.config.BaseURL)
	}
}

func TestSupportsResponseFormat(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai"})
	if !provider.SupportsResponseFormat() {
		t.Fatal("OpenAI 兼容协议支持 response_format")
	}
}

func TestCloseIdempotent(t *testing.T) {
	provider := NewOpenAIProvider(OpenAIConfig{Name: "openai"})
	if err := provider.Close(); err != nil {
		t.Fatalf("首次 Close 不该报错：%v", err)
	}
	if err := provider.Close(); err != nil {
		t.Fatalf("重复 Close 不该报错：%v", err)
	}
}
