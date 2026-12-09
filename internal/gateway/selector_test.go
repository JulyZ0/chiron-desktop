package gateway

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"testing"
)

// stubProvider 是只为选路测试存在的 provider 桩。
type stubProvider struct{ name string }

func (s stubProvider) Name() string                 { return s.name }
func (s stubProvider) SupportsResponseFormat() bool { return false }
func (s stubProvider) Chat(context.Context, []ChatMessage, string, ChatOptions) (ChatResponse, error) {
	return ChatResponse{}, errors.New("not implemented")
}
func (s stubProvider) ChatStream(context.Context, []ChatMessage, string, ChatOptions) (<-chan ChatResponse, error) {
	return nil, errors.New("not implemented")
}
func (s stubProvider) Embed(context.Context, string, string) (EmbeddingResponse, error) {
	return EmbeddingResponse{}, errors.New("not implemented")
}
func (s stubProvider) Close() error { return nil }

func makeProviders(names ...string) map[string]LLMProvider {
	out := make(map[string]LLMProvider, len(names))
	for _, name := range names {
		out[name] = stubProvider{name: name}
	}
	return out
}

// 固定随机源，让加权选择可复现。
func seededSelector(providers map[string]LLMProvider, catalog ProviderCatalog) *Selector {
	selector := NewSelector(providers, catalog)
	selector.Rand = rand.New(rand.NewSource(42))
	return selector
}

func TestRoutingDefaults(t *testing.T) {
	// 与 router.py 的 DEFAULT_COST / DEFAULT_QUALITY 一致
	if DefaultCost["deepseek"] != 0.2 {
		t.Fatalf("deepseek 成本应为 0.2，实际 %v", DefaultCost["deepseek"])
	}
	if DefaultCost["openai"] != 5.0 {
		t.Fatalf("openai 成本应为 5.0，实际 %v", DefaultCost["openai"])
	}
	if DefaultQuality["anthropic"] != 0.95 {
		t.Fatalf("anthropic 质量应为 0.95，实际 %v", DefaultQuality["anthropic"])
	}
	if DefaultQuality["deepseek"] != 0.80 {
		t.Fatalf("deepseek 质量应为 0.80，实际 %v", DefaultQuality["deepseek"])
	}
}

func TestProviderCostAndQualityFallback(t *testing.T) {
	selector := NewSelector(makeProviders("openai", "unknown"), ProviderCatalog{
		"openai": {"cost": 2.5, "quality": 0.7},
	})

	// catalog 里有就用 catalog 的
	if got := selector.ProviderCost("openai"); got != 2.5 {
		t.Fatalf("应读 catalog 的 cost，实际 %v", got)
	}
	if got := selector.ProviderQuality("openai"); got != 0.7 {
		t.Fatalf("应读 catalog 的 quality，实际 %v", got)
	}
	// 没有时用默认
	if got := selector.ProviderCost("unknown"); got != 5.0 {
		t.Fatalf("未知 provider 成本应为 5.0，实际 %v", got)
	}
	if got := selector.ProviderQuality("unknown"); got != 0.5 {
		t.Fatalf("未知 provider 质量应为 0.5，实际 %v", got)
	}
}

func TestFindCandidatesByPrefix(t *testing.T) {
	catalog := ProviderCatalog{
		"anthropic": {"model_prefixes": []any{"claude"}},
		"openai":    {"model_prefixes": []any{"gpt", "o1"}},
	}
	selector := NewSelector(makeProviders("anthropic", "openai"), catalog)

	got := selector.FindCandidates("claude-3-opus")
	if len(got) != 1 || got[0].Name() != "anthropic" {
		t.Fatalf("应匹配到 anthropic，实际 %v", names(got))
	}

	got = selector.FindCandidates("gpt-4o")
	if len(got) != 1 || got[0].Name() != "openai" {
		t.Fatalf("应匹配到 openai，实际 %v", names(got))
	}
}

func TestFindCandidatesFallbackMapping(t *testing.T) {
	// 没有 catalog 前缀配置时走内置映射
	selector := NewSelector(makeProviders("anthropic", "openai", "deepseek"), nil)

	cases := map[string]string{
		"claude-3-haiku": "anthropic",
		"deepseek-chat":  "deepseek",
		"gpt-4o-mini":    "openai",
		"o1-preview":     "openai",
		"text-embedding": "openai",
	}
	for model, want := range cases {
		got := selector.FindCandidates(model)
		if len(got) == 0 {
			t.Errorf("%s 应有候选", model)
			continue
		}
		if got[0].Name() != want {
			t.Errorf("%s 应选 %s，实际 %s", model, want, got[0].Name())
		}
	}
}

// 不认识的模型在没有 openai 时退到「所有接受的 provider」。
func TestFindCandidatesUnknownModel(t *testing.T) {
	selector := NewSelector(makeProviders("anthropic", "deepseek"), nil)
	got := selector.FindCandidates("some-unknown-model")
	if len(got) != 2 {
		t.Fatalf("应返回全部兼容 provider，实际 %v", names(got))
	}
}

func TestWeightedSelectSingleProvider(t *testing.T) {
	selector := seededSelector(makeProviders("only"), nil)
	got := selector.WeightedSelect(selector.FindCandidates("m"))
	if got == nil || got.Name() != "only" {
		t.Fatalf("单 provider 应直接返回它，实际 %v", got)
	}
}

// 便宜且质量高的 provider 应该被选得更多。
func TestWeightedSelectFavorsCheaperBetter(t *testing.T) {
	selector := seededSelector(makeProviders("cheap", "expensive"), ProviderCatalog{
		"cheap":     {"cost": 0.2, "quality": 0.9},
		"expensive": {"cost": 10.0, "quality": 0.5},
	})
	selector.Latencies = map[string]float64{"cheap": 200, "expensive": 200}

	candidates := []LLMProvider{stubProvider{"cheap"}, stubProvider{"expensive"}}
	counts := map[string]int{}
	for i := 0; i < 200; i++ {
		counts[selector.WeightedSelect(candidates).Name()]++
	}
	if counts["cheap"] <= counts["expensive"] {
		t.Fatalf("便宜且好的应被选更多：cheap=%d expensive=%d", counts["cheap"], counts["expensive"])
	}
}

// 延迟也会影响分数。
func TestWeightedSelectConsidersLatency(t *testing.T) {
	selector := seededSelector(makeProviders("fast", "slow"), ProviderCatalog{
		"fast": {"cost": 1.0, "quality": 0.5},
		"slow": {"cost": 1.0, "quality": 0.5},
	})
	selector.Latencies = map[string]float64{"fast": 50, "slow": 5000}

	candidates := []LLMProvider{stubProvider{"fast"}, stubProvider{"slow"}}
	counts := map[string]int{}
	for i := 0; i < 200; i++ {
		counts[selector.WeightedSelect(candidates).Name()]++
	}
	if counts["fast"] <= counts["slow"] {
		t.Fatalf("快的应被选更多：fast=%d slow=%d", counts["fast"], counts["slow"])
	}
}

func TestWeightedSelectEmpty(t *testing.T) {
	selector := seededSelector(makeProviders(), nil)
	if got := selector.WeightedSelect(nil); got != nil {
		t.Fatalf("空候选应返回 nil，实际 %v", got)
	}
}

// ---------- Select ----------

func TestSelectByHint(t *testing.T) {
	selector := seededSelector(makeProviders("openai", "anthropic"), nil)
	got := selector.Select("gpt-4o", "anthropic", 0, false, nil)
	if got == nil || got.Name() != "anthropic" {
		t.Fatalf("应遵守 hint，实际 %v", got)
	}
}

// hint 的 provider 不支持该模型时改选兼容的。
func TestSelectHintIncompatible(t *testing.T) {
	// 用 model_allowlist 表达「不接受」：model_prefixes 只影响候选发现，
	// 真正的兼容判定走 model_compat 的 allowlist / deny。
	catalog := ProviderCatalog{
		"anthropic": {"model_allowlist": []any{"claude"}},
		"openai":    {"model_allowlist": []any{"gpt"}},
	}
	selector := seededSelector(makeProviders("openai", "anthropic"), catalog)
	got := selector.Select("gpt-4o", "anthropic", 0, false, nil)
	if got == nil {
		t.Fatal("应回退到兼容的 provider")
	}
	if got.Name() == "anthropic" {
		t.Fatal("不该用不支持该模型的 hint")
	}
}

// hint 的 provider 已熔断时回退。
func TestSelectHintCircuitOpen(t *testing.T) {
	catalog := ProviderCatalog{
		"a": {"model_prefixes": []any{"m"}},
		"b": {"model_prefixes": []any{"m"}},
	}
	selector := seededSelector(makeProviders("a", "b"), catalog)

	for i := 0; i < FailThreshold; i++ {
		selector.Breakers["a"].RecordFailure()
	}
	got := selector.Select("m", "a", 0, false, nil)
	if got == nil || got.Name() == "a" {
		t.Fatalf("熔断的 hint 应被跳过，实际 %v", names([]LLMProvider{got}))
	}
}

func TestSelectTenantRoute(t *testing.T) {
	catalog := ProviderCatalog{
		"a": {"model_prefixes": []any{"m"}},
		"b": {"model_prefixes": []any{"m"}},
	}
	selector := seededSelector(makeProviders("a", "b"), catalog)
	selector.TenantRoutes = func(model string, tenantID int64) string {
		if tenantID == 7 {
			return "b"
		}
		return ""
	}

	got := selector.Select("m", "a", 7, false, nil)
	if got == nil || got.Name() != "b" {
		t.Fatalf("租户绑定优先于 hint，实际 %v", nameOrEmpty(got))
	}

	// 其他租户不受影响
	got = selector.Select("m", "a", 8, false, nil)
	if got == nil || got.Name() != "a" {
		t.Fatalf("其他租户应走 hint，实际 %v", nameOrEmpty(got))
	}
}

// 全部熔断且 refresh 也没救时返回 nil。
func TestSelectAllCircuitOpen(t *testing.T) {
	catalog := ProviderCatalog{
		"a": {"model_prefixes": []any{"m"}},
		"b": {"model_prefixes": []any{"m"}},
	}
	selector := seededSelector(makeProviders("a", "b"), catalog)
	for _, name := range []string{"a", "b"} {
		for i := 0; i < FailThreshold; i++ {
			selector.Breakers[name].RecordFailure()
		}
	}

	if got := selector.Select("m", "", 0, false, nil); got != nil {
		t.Fatalf("全熔断应返回 nil，实际 %v", got.Name())
	}
}

// 候选为空时 refresh 成功应重新选一次。
func TestSelectRefreshesOnEmpty(t *testing.T) {
	selector := seededSelector(makeProviders(), nil)
	refreshed := false

	got := selector.Select("m", "", 0, false, func() bool {
		if refreshed {
			return false
		}
		refreshed = true
		// refresh 后多了一个 provider
		selector.Providers = makeProviders("late")
		selector.Breakers = map[string]*CircuitBreaker{"late": NewCircuitBreaker("late", "chat", nil)}
		return true
	})

	if !refreshed {
		t.Fatal("应调用 refresh")
	}
	if got == nil || got.Name() != "late" {
		t.Fatalf("refresh 后应选到新 provider，实际 %v", nameOrEmpty(got))
	}
}

// embed 路径用独立的 provider 集合与熔断器。
func TestSelectEmbedUsesSeparateMaps(t *testing.T) {
	selector := seededSelector(makeProviders("chat-only"), nil)
	selector.EmbedProviders = makeProviders("embed-only")
	selector.EmbedBreakers = map[string]*CircuitBreaker{
		"embed-only": NewCircuitBreaker("embed-only", "embed", nil),
	}

	got := selector.Select("m", "", 0, true, nil)
	if got == nil || got.Name() != "embed-only" {
		t.Fatalf("embed 路径应用独立集合，实际 %v", nameOrEmpty(got))
	}
}

// ---------- normalize messages ----------

func TestNormalizeMessages(t *testing.T) {
	raw := []any{
		ChatMessage{Role: "system", Content: "sys"},
		map[string]any{"role": "user", "content": "hi"},
		map[string]any{"content": "no role"}, // role 缺失 → user
		map[string]any{"role": "tool", "tool_call_id": "call-1"},
		map[string]any{"role": "user", "cache_breakpoint": true},
	}
	got, err := NormalizeMessages(raw)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(got) != 5 {
		t.Fatalf("应有 5 条，实际 %d", len(got))
	}
	if got[0].Role != "system" {
		t.Fatalf("ChatMessage 应原样保留：%q", got[0].Role)
	}
	if got[2].Role != "user" {
		t.Fatalf("role 缺失应默认 user，实际 %q", got[2].Role)
	}
	if got[3].ToolCallID != "call-1" {
		t.Fatalf("tool_call_id 丢失：%q", got[3].ToolCallID)
	}
	if !got[4].CacheBreakpoint {
		t.Fatal("cache_breakpoint 丢失")
	}
}

// 不支持的类型必须报错：静默跳过会让模型看到残缺上下文。
func TestNormalizeMessagesRejectsUnknown(t *testing.T) {
	_, err := NormalizeMessages([]any{42})
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("错误信息应说明类型不支持：%v", err)
	}
}

func names(list []LLMProvider) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		if item != nil {
			out = append(out, item.Name())
		}
	}
	return out
}

func nameOrEmpty(provider LLMProvider) string {
	if provider == nil {
		return ""
	}
	return provider.Name()
}
