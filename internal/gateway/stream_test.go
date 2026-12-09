package gateway

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// streamingProvider 按预设序列发出块。
type streamingProvider struct {
	name   string
	calls  atomic.Int32
	chunks []ChatResponse
	err    error
	delay  time.Duration
	// hang 为真时第一块之后一直阻塞到 ctx 取消。
	hang bool
	// hangCh 用于在测试里放行。
	hangCh chan struct{}
}

func (p *streamingProvider) Name() string                 { return p.name }
func (p *streamingProvider) SupportsResponseFormat() bool { return false }
func (p *streamingProvider) Chat(context.Context, []ChatMessage, string, ChatOptions) (ChatResponse, error) {
	return ChatResponse{}, errors.New("not implemented")
}
func (p *streamingProvider) ChatStream(_ context.Context, _ []ChatMessage, _ string, _ ChatOptions) (<-chan ChatResponse, error) {
	p.calls.Add(1)
	if p.err != nil {
		return nil, p.err
	}
	out := make(chan ChatResponse)
	go func() {
		defer close(out)
		for _, chunk := range p.chunks {
			if p.delay > 0 {
				time.Sleep(p.delay)
			}
			out <- chunk
			if p.hang && p.hangCh != nil {
				<-p.hangCh
			}
		}
	}()
	return out, nil
}
func (p *streamingProvider) Embed(context.Context, string, string) (EmbeddingResponse, error) {
	return EmbeddingResponse{}, errors.New("not implemented")
}
func (p *streamingProvider) Close() error { return nil }

func drainStream(ch <-chan ChatResponse) []ChatResponse {
	var out []ChatResponse
	for chunk := range ch {
		out = append(out, chunk)
	}
	return out
}

func TestStreamForwardsChunks(t *testing.T) {
	provider := &streamingProvider{
		name: "p",
		chunks: []ChatResponse{
			{Content: "Hello"},
			{Content: " world"},
			{Content: "!", FinishReason: "stop", InputTokens: 10, OutputTokens: 3},
		},
	}
	orch := newOrchestratorForStream(provider)

	chunks := drainStream(orch.ChatStream(context.Background(), simpleReq("m")))
	if len(chunks) != 3 {
		t.Fatalf("应收到 3 块，实际 %d", len(chunks))
	}
	if chunks[0].Content != "Hello" || chunks[2].Content != "!" {
		t.Fatalf("内容顺序不对：%+v", chunks)
	}
	for i, chunk := range chunks {
		if chunk.Provider != "p" || chunk.Model != "m" {
			t.Fatalf("第 %d 块应回填 provider/model：%+v", i, chunk)
		}
	}
}

func newOrchestratorForStream(provider LLMProvider) *Orchestrator {
	return &Orchestrator{
		Selector: NewSelector(map[string]LLMProvider{provider.Name(): provider}, nil),
	}
}

// 上游建流失败时返回错误块。
func TestStreamProviderError(t *testing.T) {
	provider := &streamingProvider{name: "p", err: wrapErr(500, "", "upstream down")}
	orch := newOrchestratorForStream(provider)

	chunks := drainStream(orch.ChatStream(context.Background(), simpleReq("m")))
	if len(chunks) != 1 {
		t.Fatalf("应只有 1 块错误，实际 %d", len(chunks))
	}
	if !IsErrorResponse(chunks[0]) {
		t.Fatal("应为错误响应")
	}
	if !strings.Contains(chunks[0].Message, "upstream down") {
		t.Fatalf("消息应含原因：%q", chunks[0].Message)
	}
	if got := orch.breakerFor("p").FailureCount(); got != 1 {
		t.Fatalf("5xx 应计入熔断，实际 %d", got)
	}
}

// 确定性错误不计入熔断。
func TestStreamDeterministicErrorNotCounted(t *testing.T) {
	provider := &streamingProvider{name: "p", err: wrapErr(400, "", "bad request")}
	orch := newOrchestratorForStream(provider)

	_ = drainStream(orch.ChatStream(context.Background(), simpleReq("m")))
	if got := orch.breakerFor("p").FailureCount(); got != 0 {
		t.Fatalf("400 不该计入熔断，实际 %d", got)
	}
}

func TestStreamNoProvider(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	chunks := drainStream(orch.ChatStream(context.Background(), simpleReq("unknown")))
	if len(chunks) != 1 || !IsErrorResponse(chunks[0]) {
		t.Fatalf("应返回单个错误块：%+v", chunks)
	}
	if chunks[0].Provider != "none" {
		t.Fatalf("provider 应为 none：%q", chunks[0].Provider)
	}
}

func TestStreamRateLimited(t *testing.T) {
	provider := &streamingProvider{name: "p"}
	orch := newOrchestratorForStream(provider)
	orch.ModelRateReason = func(int64) string { return "user" }

	chunks := drainStream(orch.ChatStream(context.Background(), simpleReq("m")))
	if len(chunks) != 1 || chunks[0].ErrorCode != "rate_limited" {
		t.Fatalf("应被限流：%+v", chunks)
	}
	if provider.calls.Load() != 0 {
		t.Fatal("限流后不该调用上游")
	}
}

// 正常结束后按累积用量结算预算。
func TestStreamCommitsBudget(t *testing.T) {
	provider := &streamingProvider{
		name: "p",
		chunks: []ChatResponse{
			{Content: "a", InputTokens: 100},
			{Content: "b", OutputTokens: 50, FinishReason: "stop"},
		},
	}
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 10000)

	orch := newOrchestratorForStream(provider)
	orch.Budget = budget

	req := simpleReq("m")
	req.TenantID = 7
	req.MaxTokens = 1000

	_ = drainStream(orch.ChatStream(ctx, req))

	used, _ := budget.GetUsage(ctx, 7)
	if used != 150 {
		t.Fatalf("应结算 150，实际 %d", used)
	}
	if got := ReservedTotal(ctx, budget, 7); got != 0 {
		t.Fatalf("预扣应已释放，实际 %d", got)
	}
}

// **消费者中途断开时必须释放预扣**：请求没完成，不该计费。
// 不释放的话，每次用户点「停止生成」都占一笔额度。
func TestStreamConsumerAbortReleasesBudget(t *testing.T) {
	provider := &streamingProvider{
		name:   "p",
		chunks: []ChatResponse{{Content: "partial"}, {Content: "more"}},
		delay:  50 * time.Millisecond,
	}
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx, cancel := context.WithCancel(context.Background())
	_ = budget.SetLimit(ctx, 7, 10000)

	orch := newOrchestratorForStream(provider)
	orch.Budget = budget

	req := simpleReq("m")
	req.TenantID = 7
	req.MaxTokens = 1000

	stream := orch.ChatStream(ctx, req)
	// 读一块就取消
	<-stream
	cancel()
	// 排空，等 goroutine 走完 defer
	for range stream {
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ReservedTotal(context.Background(), budget, 7) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := ReservedTotal(context.Background(), budget, 7); got != 0 {
		t.Fatalf("消费者断开后预扣应释放，实际 %d", got)
	}
	used, _ := budget.GetUsage(context.Background(), 7)
	if used != 0 {
		t.Fatalf("中断的请求不该计费，实际 %d", used)
	}
}

// 预算不足时拦截，不调用上游。
func TestStreamBudgetExhausted(t *testing.T) {
	provider := &streamingProvider{name: "p", chunks: []ChatResponse{{Content: "x"}}}
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	_ = budget.SetLimit(context.Background(), 7, 100)

	orch := newOrchestratorForStream(provider)
	orch.Budget = budget

	req := simpleReq("m")
	req.TenantID = 7
	req.MaxTokens = 5000

	chunks := drainStream(orch.ChatStream(context.Background(), req))
	if len(chunks) != 1 || !IsErrorResponse(chunks[0]) {
		t.Fatalf("应被拦截：%+v", chunks)
	}
	if !strings.Contains(chunks[0].Message, "budget exceeded") {
		t.Fatalf("消息应说明预算：%q", chunks[0].Message)
	}
	if provider.calls.Load() != 0 {
		t.Fatal("预算不足时不该调用上游")
	}
}

// 流式结果也要进缓存。
func TestStreamStoresCache(t *testing.T) {
	provider := &streamingProvider{
		name: "p",
		chunks: []ChatResponse{
			{Content: "streamed answer", FinishReason: "stop", InputTokens: 10, OutputTokens: 5},
		},
	}
	orch := newOrchestratorForStream(provider)
	orch.Cache = NewSemanticCache(nil, nil, nil, time.Hour, time.Hour)
	orch.CacheIdentity = func(int64, *bool) (int64, string, bool) { return 7, "u", false }

	req := ChatRequest{
		Messages:     []any{map[string]any{"role": "user", "content": "a question worth caching"}},
		Model:        "m",
		TenantID:     7,
		PolicyDigest: "policy",
	}

	_ = drainStream(orch.ChatStream(context.Background(), req))
	if provider.calls.Load() != 1 {
		t.Fatalf("应调用一次，实际 %d", provider.calls.Load())
	}

	// 第二次应命中缓存
	chunks := drainStream(orch.ChatStream(context.Background(), req))
	if len(chunks) != 1 || chunks[0].Content != "streamed answer" {
		t.Fatalf("应命中缓存：%+v", chunks)
	}
	if provider.calls.Load() != 1 {
		t.Fatalf("命中后不该再调用，实际 %d", provider.calls.Load())
	}
}

// 空内容的流不该写缓存：否则下次请求拿到空回答。
func TestStreamEmptyContentNotCached(t *testing.T) {
	provider := &streamingProvider{
		name:   "p",
		chunks: []ChatResponse{{FinishReason: "stop"}},
	}
	orch := newOrchestratorForStream(provider)
	orch.Cache = NewSemanticCache(nil, nil, nil, time.Hour, time.Hour)
	orch.CacheIdentity = func(int64, *bool) (int64, string, bool) { return 7, "u", false }

	req := ChatRequest{
		Messages: []any{map[string]any{"role": "user", "content": "a question worth caching"}},
		Model:    "m",
		TenantID: 7,
	}

	_ = drainStream(orch.ChatStream(context.Background(), req))
	_ = drainStream(orch.ChatStream(context.Background(), req))

	if provider.calls.Load() != 2 {
		t.Fatalf("空内容不该缓存，应调用两次，实际 %d", provider.calls.Load())
	}
}

// 流式也要累积 tool_calls。
func TestStreamAccumulatesToolCalls(t *testing.T) {
	provider := &streamingProvider{
		name: "p",
		chunks: []ChatResponse{
			{ToolCalls: []ToolCall{{ID: "1", Name: "search", Arguments: "{}"}}},
			{FinishReason: "tool_calls"},
		},
	}
	orch := newOrchestratorForStream(provider)

	chunks := drainStream(orch.ChatStream(context.Background(), simpleReq("m")))
	if len(chunks) != 2 {
		t.Fatalf("应收到 2 块，实际 %d", len(chunks))
	}
	if len(chunks[0].ToolCalls) != 1 {
		t.Fatal("tool_calls 应原样下发")
	}
}

// 延迟平滑在流式路径也要生效。
func TestStreamLatencySmoothing(t *testing.T) {
	provider := &streamingProvider{
		name:   "p",
		chunks: []ChatResponse{{Content: "x", FinishReason: "stop"}},
		delay:  10 * time.Millisecond,
	}
	orch := newOrchestratorForStream(provider)
	orch.Selector.Latencies = map[string]float64{"p": 500}

	_ = drainStream(orch.ChatStream(context.Background(), simpleReq("m")))

	smoothed := orch.Selector.Latencies["p"]
	if smoothed >= 500 {
		t.Fatalf("平滑值应低于初始的 500，实际 %v", smoothed)
	}
	if smoothed < 10 {
		t.Fatalf("平滑值不该低于本次实测延迟，实际 %v", smoothed)
	}
}

// 成功要清零熔断计数。
func TestStreamSuccessResetsBreaker(t *testing.T) {
	provider := &streamingProvider{name: "p", chunks: []ChatResponse{{Content: "x"}}}
	orch := newOrchestratorForStream(provider)
	orch.breakerFor("p").RecordFailure()

	_ = drainStream(orch.ChatStream(context.Background(), simpleReq("m")))
	if got := orch.breakerFor("p").FailureCount(); got != 0 {
		t.Fatalf("成功后应清零，实际 %d", got)
	}
}
