package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// healthProvider 可控地返回成功或失败。
type healthProvider struct {
	name        string
	supportsFmt bool
	chatErr     error
	embedErr    error
	lastModel   string
	lastMaxTok  int
	lastTemp    float64
	closed      bool
}

func (p *healthProvider) Name() string                 { return p.name }
func (p *healthProvider) SupportsResponseFormat() bool { return p.supportsFmt }
func (p *healthProvider) Chat(_ context.Context, _ []ChatMessage, model string, opts ChatOptions) (ChatResponse, error) {
	p.lastModel = model
	p.lastMaxTok = opts.MaxTokens
	p.lastTemp = opts.Temperature
	if p.chatErr != nil {
		return ChatResponse{}, p.chatErr
	}
	return ChatResponse{Content: "pong", FinishReason: "stop"}, nil
}
func (p *healthProvider) ChatStream(context.Context, []ChatMessage, string, ChatOptions) (<-chan ChatResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *healthProvider) Embed(_ context.Context, _ string, _ string) (EmbeddingResponse, error) {
	if p.embedErr != nil {
		return EmbeddingResponse{}, p.embedErr
	}
	return EmbeddingResponse{Embedding: []float64{0.1, 0.2}, Tokens: 2}, nil
}
func (p *healthProvider) Close() error {
	p.closed = true
	return nil
}

func TestProbeModelsCoverKnownProviders(t *testing.T) {
	// 这些是内置探活模型，缺了会让对应 provider 的探活被跳过
	for _, name := range []string{"openai", "anthropic", "deepseek", "google", "xai"} {
		if ProbeModels[name] == "" {
			t.Errorf("%s 应有内置探活模型", name)
		}
	}
	// 用小模型：探活每分钟都跑，用大模型会白烧钱
	if ProbeModels["openai"] != "gpt-3.5-turbo" {
		t.Fatalf("openai 探活模型应为小模型，实际 %q", ProbeModels["openai"])
	}
}

func TestProbeModelFromCatalogOverridesDefault(t *testing.T) {
	provider := &healthProvider{name: "openai"}
	selector := NewSelector(map[string]LLMProvider{"openai": provider}, ProviderCatalog{
		"openai": {"probe_model": "custom-probe"},
	})
	orch := &Orchestrator{Selector: selector}

	if got := orch.ProbeModel("openai"); got != "custom-probe" {
		t.Fatalf("catalog 应覆盖默认，实际 %q", got)
	}
}

func TestProbeModelEmptyForUnknown(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	if got := orch.ProbeModel("mystery"); got != "" {
		t.Fatalf("未知 provider 应返回空串，实际 %q", got)
	}
}

// 没有探活模型的 provider 报 ok + skipped：瞎探反而会触发它们的计费或告警。
func TestHealthCheckSkipsProviderWithoutProbeModel(t *testing.T) {
	provider := &healthProvider{name: "custom"}
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{"custom": provider}, nil)}

	result := orch.HealthCheck(context.Background())
	entry, ok := result["custom"]
	if !ok {
		t.Fatal("应包含该 provider")
	}
	if entry.Status != "ok" || entry.Probe != "skipped" {
		t.Fatalf("应为 ok/skipped，实际 %+v", entry)
	}
	if provider.lastModel != "" {
		t.Fatal("跳过的 provider 不该被调用")
	}
}

func TestHealthCheckProbesKnownProvider(t *testing.T) {
	provider := &healthProvider{name: "openai"}
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{"openai": provider}, nil)}

	result := orch.HealthCheck(context.Background())
	if result["openai"].Status != "ok" {
		t.Fatalf("应探活成功：%+v", result["openai"])
	}
	// 探活只验证「能通」，用最小请求
	if provider.lastMaxTok != 1 {
		t.Fatalf("max_tokens 应为 1，实际 %d", provider.lastMaxTok)
	}
	if provider.lastTemp > 0.01 {
		t.Fatalf("temperature 应接近 0，实际 %v", provider.lastTemp)
	}
	if provider.lastModel != ProbeModels["openai"] {
		t.Fatalf("应使用探活模型，实际 %q", provider.lastModel)
	}
}

func TestHealthCheckRecordsFailure(t *testing.T) {
	provider := &healthProvider{name: "openai", chatErr: errors.New("connection refused")}
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{"openai": provider}, nil)}

	result := orch.HealthCheck(context.Background())
	entry := result["openai"]
	if entry.Status != "error" {
		t.Fatalf("应为 error，实际 %+v", entry)
	}
	if !strings.Contains(entry.Message, "connection refused") {
		t.Fatalf("消息应含原因：%q", entry.Message)
	}
	if got := orch.Selector.Breakers["openai"].FailureCount(); got != 1 {
		t.Fatalf("探活失败应计入熔断，实际 %d", got)
	}
}

// 探活成功要清零熔断。
func TestHealthCheckSuccessResetsBreaker(t *testing.T) {
	provider := &healthProvider{name: "openai"}
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{"openai": provider}, nil)}
	orch.Selector.Breakers["openai"].RecordFailure()

	_ = orch.HealthCheck(context.Background())
	if got := orch.Selector.Breakers["openai"].FailureCount(); got != 0 {
		t.Fatalf("探活成功应清零，实际 %d", got)
	}
}

// 两个熔断器都要重置：只重置一个的话运维以为修好了，另一条路还是不通。
func TestResetBreakerResetsBoth(t *testing.T) {
	provider := &healthProvider{name: "p"}
	selector := NewSelector(map[string]LLMProvider{"p": provider}, nil)
	selector.EmbedBreakers = map[string]*CircuitBreaker{"p": NewCircuitBreaker("p", "embed", nil)}
	orch := &Orchestrator{Selector: selector}

	for i := 0; i < FailThreshold; i++ {
		selector.Breakers["p"].RecordFailure()
		selector.EmbedBreakers["p"].RecordFailure()
	}

	if !orch.ResetBreaker("p") {
		t.Fatal("应返回 true")
	}
	if selector.Breakers["p"].State() != CircuitClosed {
		t.Fatalf("chat 熔断器应重置，实际 %s", selector.Breakers["p"].State())
	}
	if selector.EmbedBreakers["p"].State() != CircuitClosed {
		t.Fatalf("embed 熔断器应重置，实际 %s", selector.EmbedBreakers["p"].State())
	}
}

func TestResetBreakerUnknown(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	if orch.ResetBreaker("nope") {
		t.Fatal("未知 provider 应返回 false")
	}
}

// 不支持 response_format 时必须丢弃而不是报错：硬塞会让请求直接失败，
// 而实际上降级成纯文本就能返回结果。
func TestEffectiveResponseFormatDropped(t *testing.T) {
	provider := &healthProvider{name: "p", supportsFmt: false}
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{"p": provider}, nil)}

	format := map[string]any{"type": "json_object"}
	if got := orch.effectiveResponseFormat(provider, format); got != nil {
		t.Fatalf("不支持时应丢弃，实际 %v", got)
	}

	supported := &healthProvider{name: "q", supportsFmt: true}
	if got := orch.effectiveResponseFormat(supported, format); got == nil {
		t.Fatal("支持时应保留")
	}

	// 没传就返回 nil
	if got := orch.effectiveResponseFormat(provider, nil); got != nil {
		t.Fatalf("未传应返回 nil，实际 %v", got)
	}
}

func TestEmbedSuccess(t *testing.T) {
	provider := &healthProvider{name: "p"}
	selector := NewSelector(map[string]LLMProvider{"p": provider}, nil)
	selector.EmbedProviders = map[string]LLMProvider{"p": provider}
	selector.EmbedBreakers = map[string]*CircuitBreaker{"p": NewCircuitBreaker("p", "embed", nil)}
	orch := &Orchestrator{Selector: selector}

	got := orch.Embed(context.Background(), "text", "m", "")
	if len(got.Embedding) != 2 {
		t.Fatalf("应返回向量，实际 %+v", got)
	}
}

func TestEmbedFailure(t *testing.T) {
	provider := &healthProvider{name: "p", embedErr: errors.New("embed down")}
	selector := NewSelector(map[string]LLMProvider{"p": provider}, nil)
	selector.EmbedProviders = map[string]LLMProvider{"p": provider}
	selector.EmbedBreakers = map[string]*CircuitBreaker{"p": NewCircuitBreaker("p", "embed", nil)}
	orch := &Orchestrator{Selector: selector}

	got := orch.Embed(context.Background(), "text", "m", "")
	if len(got.Embedding) != 0 {
		t.Fatalf("失败应返回空，实际 %+v", got)
	}
	if selector.EmbedBreakers["p"].FailureCount() != 1 {
		t.Fatal("失败应计入 embed 熔断器")
	}
}

func TestStats(t *testing.T) {
	provider := &healthProvider{name: "p"}
	selector := NewSelector(map[string]LLMProvider{"p": provider}, nil)
	selector.Latencies["p"] = 123.456
	orch := &Orchestrator{Selector: selector}

	stats := orch.Stats()
	entry, ok := stats.Providers["p"]
	if !ok {
		t.Fatal("应包含 provider")
	}
	if entry.CircuitState != "closed" {
		t.Fatalf("初始应 closed，实际 %q", entry.CircuitState)
	}
	// 一位小数
	if entry.AvgLatencyMS != 123.5 {
		t.Fatalf("延迟应保留一位小数，实际 %v", entry.AvgLatencyMS)
	}
}

// ---------- 路由表 ----------

func TestParseTenantID(t *testing.T) {
	cases := map[string]int64{
		"":      0,
		"7":     7,
		"  7  ": 0, // 空格不算数字
		"abc":   0,
		"12x":   0,
		"0":     0,
	}
	for raw, want := range cases {
		if got := parseTenantID(raw); got != want {
			t.Errorf("parseTenantID(%q) = %d，期望 %d", raw, got, want)
		}
	}
}

func TestSyncRoutesSkipsWithoutConfig(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	fetch := func(string, map[string]string, time.Duration) ([]byte, int, error) {
		t.Fatal("缺配置时不该发起请求")
		return nil, 0, nil
	}
	if got := orch.SyncRoutes(context.Background(), "", "", fetch); got != 0 {
		t.Fatalf("应返回 0，实际 %d", got)
	}
}

func TestSyncRoutesLoads(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	body := []byte(`{"routes":[
		{"tenant_id":"7","model_id":"gpt-4o","primary_provider":"openai","enabled":true},
		{"tenant_id":"7","model_id":"claude","primary_provider":"anthropic"},
		{"tenant_id":"","model_id":"x","primary_provider":"y"},
		{"tenant_id":"9","model_id":"gpt-4o","primary_provider":"azure","enabled":false}
	]}`)

	var capturedURL string
	var capturedHeaders map[string]string
	fetch := func(url string, headers map[string]string, _ time.Duration) ([]byte, int, error) {
		capturedURL = url
		capturedHeaders = headers
		return body, 200, nil
	}

	count := orch.SyncRoutes(context.Background(), "http://gw", "tok", fetch)
	if count != 4 {
		t.Fatalf("应加载 4 条，实际 %d", count)
	}
	if capturedURL != "http://gw/v1/internal/model-routes" {
		t.Fatalf("URL 不对：%q", capturedURL)
	}
	if capturedHeaders["X-Internal-Token"] != "tok" {
		t.Fatalf("应带内部令牌：%v", capturedHeaders)
	}
	// 空 tenant 被跳过
	if got := orch.RouteCount(); got != 3 {
		t.Fatalf("空 tenant 应被跳过，实际 %d 条", got)
	}
}

func TestSyncRoutesHTTPError(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	fetch := func(string, map[string]string, time.Duration) ([]byte, int, error) {
		return nil, 500, nil
	}
	if got := orch.SyncRoutes(context.Background(), "http://gw", "tok", fetch); got != 0 {
		t.Fatalf("非 200 应返回 0，实际 %d", got)
	}
}

func TestTenantProvider(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	orch.tenantRoutes = map[int64][]ModelRoute{
		7: {
			{ModelID: "gpt-4o", PrimaryProvider: "openai"},
			{ModelID: "claude", PrimaryProvider: "anthropic", Enabled: boolPtr(false)},
		},
	}

	if got := orch.TenantProvider("gpt-4o", 7); got != "openai" {
		t.Fatalf("应返回 openai，实际 %q", got)
	}
	// 禁用的路由不返回
	if got := orch.TenantProvider("claude", 7); got != "" {
		t.Fatalf("禁用路由应返回空，实际 %q", got)
	}
	// 未绑定的租户
	if got := orch.TenantProvider("gpt-4o", 8); got != "" {
		t.Fatalf("未绑定应返回空，实际 %q", got)
	}
	// tenant 0
	if got := orch.TenantProvider("gpt-4o", 0); got != "" {
		t.Fatalf("tenant 0 应返回空，实际 %q", got)
	}
}

func TestEnsureOrchestratorRouting(t *testing.T) {
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{}, nil)}
	orch.tenantRoutes = map[int64][]ModelRoute{
		7: {{ModelID: "m", PrimaryProvider: "bound"}},
	}
	orch.EnsureOrchestratorRouting()

	if orch.Selector.TenantRoutes == nil {
		t.Fatal("应接上查路由函数")
	}
	if got := orch.Selector.TenantRoutes("m", 7); got != "bound" {
		t.Fatalf("应返回 bound，实际 %q", got)
	}
}

func TestClose(t *testing.T) {
	provider := &healthProvider{name: "p"}
	orch := &Orchestrator{Selector: NewSelector(map[string]LLMProvider{"p": provider}, nil)}
	if err := orch.Close(); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !provider.closed {
		t.Fatal("应调用 provider 的 Close")
	}
}

func boolPtr(value bool) *bool { return &value }
