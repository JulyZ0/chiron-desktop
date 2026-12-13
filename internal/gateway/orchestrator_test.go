package gateway

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// countingProvider 记录被调用次数并返回预设结果。
type countingProvider struct {
	name     string
	calls    atomic.Int32
	response ChatResponse
	err      error
	delay    time.Duration
}

func (p *countingProvider) Name() string                 { return p.name }
func (p *countingProvider) SupportsResponseFormat() bool { return false }
func (p *countingProvider) Chat(context.Context, []ChatMessage, string, ChatOptions) (ChatResponse, error) {
	p.calls.Add(1)
	if p.delay > 0 {
		time.Sleep(p.delay)
	}
	if p.err != nil {
		return ChatResponse{}, p.err
	}
	return p.response, nil
}
func (p *countingProvider) ChatStream(context.Context, []ChatMessage, string, ChatOptions) (<-chan ChatResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) Embed(context.Context, string, string) (EmbeddingResponse, error) {
	return EmbeddingResponse{}, errors.New("not implemented")
}
func (p *countingProvider) Close() error { return nil }

func newOrchestrator(provider LLMProvider) *Orchestrator {
	providers := map[string]LLMProvider{provider.Name(): provider}
	selector := NewSelector(providers, nil)
	return &Orchestrator{Selector: selector}
}

func simpleReq(model string) ChatRequest {
	return ChatRequest{
		Messages: []any{map[string]any{"role": "user", "content": "hello"}},
		Model:    model,
	}
}

func TestOrchestratorSuccess(t *testing.T) {
	provider := &countingProvider{
		name:     "p",
		response: ChatResponse{Content: "hi", FinishReason: "stop", InputTokens: 10, OutputTokens: 5},
	}
	orch := newOrchestrator(provider)

	response := orch.Chat(context.Background(), simpleReq("m"))
	if IsErrorResponse(response) {
		t.Fatalf("不该失败：%s", response.Message)
	}
	if response.Content != "hi" {
		t.Fatalf("内容不对：%q", response.Content)
	}
	if response.Provider != "p" || response.Model != "m" {
		t.Fatalf("应回填 provider/model：%+v", response)
	}
	if provider.calls.Load() != 1 {
		t.Fatalf("应调用一次，实际 %d", provider.calls.Load())
	}
}

// 没有 provider 接受该模型时返回错误响应，不抛异常。
func TestOrchestratorNoProvider(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	response := orch.Chat(context.Background(), simpleReq("unknown-model"))
	if !IsErrorResponse(response) {
		t.Fatal("应返回错误响应")
	}
	if response.Provider != "none" {
		t.Fatalf("provider 应为 none，实际 %q", response.Provider)
	}
	if !strings.Contains(response.Message, "unknown-model") {
		t.Fatalf("消息应提到模型：%q", response.Message)
	}
}

// 消息类型不支持时返回错误响应。
func TestOrchestratorBadMessages(t *testing.T) {
	orch := newOrchestrator(&countingProvider{name: "p"})
	response := orch.Chat(context.Background(), ChatRequest{
		Messages: []any{42},
		Model:    "m",
	})
	if !IsErrorResponse(response) {
		t.Fatal("应返回错误响应")
	}
}

// 上游失败的响应里带上原因，且计入熔断失败。
func TestOrchestratorProviderError(t *testing.T) {
	provider := &countingProvider{name: "p", err: wrapErr(500, "", "upstream down")}
	orch := newOrchestrator(provider)

	response := orch.Chat(context.Background(), simpleReq("m"))
	if !IsErrorResponse(response) {
		t.Fatal("应返回错误响应")
	}
	if !strings.Contains(response.Message, "upstream down") {
		t.Fatalf("消息应含原因：%q", response.Message)
	}
	if got := orch.Selector.Breakers["p"].FailureCount(); got != 1 {
		t.Fatalf("5xx 应计入熔断失败，实际 %d", got)
	}
}

// 确定性客户端错误不计入熔断：无效请求不该把 provider 判成故障。
func TestOrchestratorDeterministicErrorNotCounted(t *testing.T) {
	provider := &countingProvider{name: "p", err: wrapErr(400, "", "bad request")}
	orch := newOrchestrator(provider)

	response := orch.Chat(context.Background(), simpleReq("m"))
	if !IsErrorResponse(response) {
		t.Fatal("应返回错误响应")
	}
	if got := orch.Selector.Breakers["p"].FailureCount(); got != 0 {
		t.Fatalf("400 不该计入熔断失败，实际 %d", got)
	}
}

// 成功要清零熔断计数。
func TestOrchestratorSuccessResetsBreaker(t *testing.T) {
	provider := &countingProvider{name: "p", response: ChatResponse{Content: "ok"}}
	orch := newOrchestrator(provider)

	orch.Selector.Breakers["p"].RecordFailure()
	orch.Selector.Breakers["p"].RecordFailure()
	if got := orch.Selector.Breakers["p"].FailureCount(); got != 2 {
		t.Fatalf("前置条件不对：%d", got)
	}

	_ = orch.Chat(context.Background(), simpleReq("m"))
	if got := orch.Selector.Breakers["p"].FailureCount(); got != 0 {
		t.Fatalf("成功后应清零，实际 %d", got)
	}
}

// 限流检查在调用前拦截。
func TestOrchestratorRateLimited(t *testing.T) {
	provider := &countingProvider{name: "p", response: ChatResponse{Content: "ok"}}
	orch := newOrchestrator(provider)
	orch.ModelRateReason = func(int64) string { return "tenant" }

	response := orch.Chat(context.Background(), simpleReq("m"))
	if !IsErrorResponse(response) {
		t.Fatal("应被限流")
	}
	if response.ErrorCode != "rate_limited" {
		t.Fatalf("错误码不对：%q", response.ErrorCode)
	}
	if provider.calls.Load() != 0 {
		t.Fatal("限流后不该调用上游")
	}
}

// 预算不足时拦截，且不调用上游。
func TestOrchestratorBudgetExhausted(t *testing.T) {
	provider := &countingProvider{name: "p", response: ChatResponse{Content: "ok"}}
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	_ = budget.SetLimit(context.Background(), 7, 100)

	orch := newOrchestrator(provider)
	orch.Budget = budget

	req := simpleReq("m")
	req.TenantID = 7
	req.MaxTokens = 5000 // 远超 limit

	response := orch.Chat(context.Background(), req)
	if !IsErrorResponse(response) {
		t.Fatal("预算不足应拦截")
	}
	if !strings.Contains(response.Message, "budget exhausted") {
		t.Fatalf("消息应说明预算耗尽：%q", response.Message)
	}
	if provider.calls.Load() != 0 {
		t.Fatal("预算不足时不该调用上游")
	}
}

// 成功后要结算预算。
func TestOrchestratorCommitsBudget(t *testing.T) {
	provider := &countingProvider{
		name:     "p",
		response: ChatResponse{Content: "ok", InputTokens: 100, OutputTokens: 50},
	}
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 10000)

	orch := newOrchestrator(provider)
	orch.Budget = budget

	req := simpleReq("m")
	req.TenantID = 7
	req.MaxTokens = 1000

	if response := orch.Chat(ctx, req); IsErrorResponse(response) {
		t.Fatalf("不该失败：%s", response.Message)
	}

	used, _ := budget.GetUsage(ctx, 7)
	if used != 150 {
		t.Fatalf("应结算 150，实际 %d", used)
	}
	if got := ReservedTotal(ctx, budget, 7); got != 0 {
		t.Fatalf("预扣应已释放，实际 %d", got)
	}
}

// 上游失败时要释放预扣，不能让它占着额度等 24 小时 TTL。
func TestOrchestratorReleasesBudgetOnFailure(t *testing.T) {
	provider := &countingProvider{name: "p", err: wrapErr(500, "", "boom")}
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 10000)

	orch := newOrchestrator(provider)
	orch.Budget = budget

	req := simpleReq("m")
	req.TenantID = 7
	req.MaxTokens = 1000

	_ = orch.Chat(ctx, req)

	if got := ReservedTotal(ctx, budget, 7); got != 0 {
		t.Fatalf("失败后预扣应释放，实际 %d", got)
	}
	used, _ := budget.GetUsage(ctx, 7)
	if used != 0 {
		t.Fatalf("失败不该产生用量，实际 %d", used)
	}
}

// 缓存命中时不再调用上游。
func TestOrchestratorCacheHit(t *testing.T) {
	provider := &countingProvider{
		name:     "p",
		response: ChatResponse{Content: "cached answer", FinishReason: "stop"},
	}
	orch := newOrchestrator(provider)
	orch.Cache = NewSemanticCache(nil, nil, nil, time.Hour, time.Hour)
	orch.CacheIdentity = func(tenantID int64, _ *bool) (int64, string, bool) {
		return 7, "u-1", false
	}

	req := ChatRequest{
		Messages:     []any{map[string]any{"role": "user", "content": "a question worth caching"}},
		Model:        "m",
		TenantID:     7,
		PolicyDigest: "policy-abc",
	}

	first := orch.Chat(context.Background(), req)
	if IsErrorResponse(first) {
		t.Fatalf("首次不该失败：%s", first.Message)
	}
	if provider.calls.Load() != 1 {
		t.Fatalf("首次应调用一次，实际 %d", provider.calls.Load())
	}

	second := orch.Chat(context.Background(), req)
	if second.Content != "cached answer" {
		t.Fatalf("应命中缓存，实际 %q", second.Content)
	}
	if provider.calls.Load() != 1 {
		t.Fatalf("缓存命中后不该再调用，实际 %d", provider.calls.Load())
	}
}

// private=true 时不走缓存。
func TestOrchestratorPrivateSkipsCache(t *testing.T) {
	provider := &countingProvider{name: "p", response: ChatResponse{Content: "x"}}
	orch := newOrchestrator(provider)
	orch.Cache = NewSemanticCache(nil, nil, nil, time.Hour, time.Hour)
	orch.CacheIdentity = func(_ int64, private *bool) (int64, string, bool) {
		if private != nil {
			return 7, "u", *private
		}
		return 7, "u", true
	}

	req := ChatRequest{
		Messages: []any{map[string]any{"role": "user", "content": "a question"}},
		Model:    "m",
		TenantID: 7,
	}
	_ = orch.Chat(context.Background(), req)
	_ = orch.Chat(context.Background(), req)

	if provider.calls.Load() != 2 {
		t.Fatalf("private 时每次都该调用上游，实际 %d", provider.calls.Load())
	}
}

// 带 tools 的请求不走缓存。
func TestOrchestratorToolsSkipCache(t *testing.T) {
	provider := &countingProvider{name: "p", response: ChatResponse{Content: "x"}}
	orch := newOrchestrator(provider)
	orch.Cache = NewSemanticCache(nil, nil, nil, time.Hour, time.Hour)
	orch.CacheIdentity = func(int64, *bool) (int64, string, bool) { return 7, "u", false }

	req := ChatRequest{
		Messages: []any{map[string]any{"role": "user", "content": "a question worth caching"}},
		Model:    "m",
		TenantID: 7,
		Tools:    []map[string]any{{"name": "search"}},
	}
	_ = orch.Chat(context.Background(), req)
	_ = orch.Chat(context.Background(), req)

	if provider.calls.Load() != 2 {
		t.Fatalf("带 tools 时每次都该调用上游，实际 %d", provider.calls.Load())
	}
}

// 延迟要按指数平滑累积，不能直接覆盖。
func TestOrchestratorLatencySmoothing(t *testing.T) {
	provider := &countingProvider{
		name:     "p",
		response: ChatResponse{Content: "ok"},
		delay:    10 * time.Millisecond,
	}
	orch := newOrchestrator(provider)
	orch.Selector.Latencies = map[string]float64{"p": 500}

	var observed float64
	orch.OnUsage = func(_ string, _ string, _ int64, _ ChatResponse, latency time.Duration) {
		observed = float64(latency.Milliseconds())
	}

	_ = orch.Chat(context.Background(), simpleReq("m"))
	if observed < 5 {
		t.Fatalf("应观察到延迟，实际 %v ms", observed)
	}
	// 平滑后的值应介于新旧之间
	smoothed := orch.Selector.Latencies["p"]
	if smoothed >= 500 || smoothed <= observed {
		t.Fatalf("平滑值应在两者之间：old=500 new=%.1f smoothed=%.1f", observed, smoothed)
	}
}

func TestOrchestratorErrorResponseHelper(t *testing.T) {
	response := errorResponse("m", "p", "boom")
	if response.FinishReason != "error" {
		t.Fatal("finish_reason 应为 error")
	}
	if !IsErrorResponse(response) {
		t.Fatal("IsErrorResponse 应识别")
	}
	if IsErrorResponse(ChatResponse{FinishReason: "stop"}) {
		t.Fatal("非错误不该被识别")
	}
}

func TestNoProviderMessageMentionsFamily(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{"openai": &countingProvider{name: "openai"}}, nil)}
	message := orch.noProviderMessage("claude-3-opus")
	if !strings.Contains(message, "claude-3-opus") {
		t.Fatalf("应提到模型：%s", message)
	}
	if !strings.Contains(message, "anthropic") {
		t.Fatalf("应提到需要的 provider：%s", message)
	}
}

// 首选 provider 失败后应换到同模型的其它候选，而不是整轮失败。
func TestOrchestratorChatFallsBackToNextProvider(t *testing.T) {
	bad := &countingProvider{name: "bad", err: wrapErr(500, "", "boom")}
	good := &countingProvider{name: "good", response: ChatResponse{Content: "ok", FinishReason: "stop"}}
	selector := NewSelector(map[string]LLMProvider{"bad": bad, "good": good}, nil)
	orch := &Orchestrator{Selector: selector}

	req := simpleReq("m")
	req.ProviderHint = "bad"
	response := orch.Chat(context.Background(), req)
	if IsErrorResponse(response) {
		t.Fatalf("应当换到 good：%s", response.Message)
	}
	if response.Provider != "good" {
		t.Fatalf("应由 good 回答，实际 %q", response.Provider)
	}
	if bad.calls.Load() != 1 || good.calls.Load() != 1 {
		t.Fatalf("调用次数不对：bad=%d good=%d", bad.calls.Load(), good.calls.Load())
	}
}

// 400 这类请求本身的错误换 provider 也没用，不应打其它候选。
func TestOrchestratorChatStopsOnDeterministicError(t *testing.T) {
	bad := &countingProvider{name: "bad", err: wrapErr(400, "", "bad request")}
	good := &countingProvider{name: "good", response: ChatResponse{Content: "ok", FinishReason: "stop"}}
	selector := NewSelector(map[string]LLMProvider{"bad": bad, "good": good}, nil)
	orch := &Orchestrator{Selector: selector}

	req := simpleReq("m")
	req.ProviderHint = "bad"
	response := orch.Chat(context.Background(), req)
	if !IsErrorResponse(response) {
		t.Fatalf("400 不应换候选：%+v", response)
	}
	if good.calls.Load() != 0 {
		t.Fatalf("确定性错误后不应再调用其它 provider，实际 %d", good.calls.Load())
	}
}

// 同模型所有 provider 都失败时，Chat 要能拿到同系列降级模型。
func TestOrchestratorSelectsSeriesFallback(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	if got := orch.selectFallbackModel("gpt-4", ""); got != "gpt-4o-mini" {
		t.Fatalf("gpt-4 应降级到 gpt-4o-mini，实际 %q", got)
	}
}
