package gateway

import (
	"fmt"
	"log/slog"
	"math/rand"
	"sort"
	"strings"
)

// DefaultCost 是各 provider 的默认成本权重。对应 router.py 的 DEFAULT_COST。
//
// 数字越大越贵。DeepSeek 0.2 对 OpenAI 5.0，差 25 倍——这个差异在选路时
// 会让便宜的 provider 拿到更高分。
var DefaultCost = map[string]float64{
	"anthropic": 3.0,
	"openai":    5.0,
	"deepseek":  0.2,
}

// DefaultQuality 是各 provider 的默认质量权重。对应 DEFAULT_QUALITY。
var DefaultQuality = map[string]float64{
	"anthropic": 0.95,
	"openai":    0.90,
	"deepseek":  0.80,
}

// RoutingWeights 是选路时三个因子的权重。对应 router.py 的 _weights。
type RoutingWeights struct {
	Cost    float64
	Latency float64
	Quality float64
}

// DefaultRoutingWeights 是默认权重。
//
// 三者之和不必为 1：分数最后只用相对大小做加权随机。
func DefaultRoutingWeights() RoutingWeights {
	return RoutingWeights{Cost: 0.3, Latency: 0.3, Quality: 0.4}
}

// ProviderCatalog 是 provider 的静态描述（来自 preset 配置）。
//
// 用 map[string]any 而不是强类型：来源是 JSON 配置，字段可能缺失或类型不符，
// 取值时逐个字段做类型检查更贴近源实现的行为。
type ProviderCatalog map[string]map[string]any

// TenantRouteLookup 按租户查指定模型的首选 provider，没有绑定返回空串。
//
// 对应 _get_tenant_provider。它本来要查库，Go 侧用函数注入。
type TenantRouteLookup func(model string, tenantID int64) string

// Selector 决定一次请求该走哪个 provider。
//
// 对应 router.py 的 _select 及其辅助方法。**只做决策，不做调用**——
// 把决策层单独切出来，就可以在没有真实 provider 的情况下完整测试。
type Selector struct {
	// Providers 是已注册的 provider，键为名字。
	Providers map[string]LLMProvider
	// EmbedProviders 是用于向量化的 provider 子集。为 nil 时与 Providers 相同。
	EmbedProviders map[string]LLMProvider
	// Catalog 是 provider 的静态配置（model_prefixes / cost / quality）。
	Catalog ProviderCatalog
	// Breakers 是 per-provider 熔断器。
	Breakers map[string]*CircuitBreaker
	// EmbedBreakers 是向量化路径的熔断器。为 nil 时与 Breakers 相同。
	EmbedBreakers map[string]*CircuitBreaker
	// Latencies 是最近的延迟（毫秒），缺省用 500。
	Latencies map[string]float64
	// Weights 是选路权重。
	Weights RoutingWeights
	// TenantRoutes 查租户绑定，可为 nil。
	TenantRoutes TenantRouteLookup
	// Rand 是随机源，测试时固定。
	Rand *rand.Rand
}

// NewSelector 返回带默认值的选址器。
func NewSelector(providers map[string]LLMProvider, catalog ProviderCatalog) *Selector {
	breakers := make(map[string]*CircuitBreaker, len(providers))
	for name := range providers {
		breakers[name] = NewCircuitBreaker(name, "chat", nil)
	}
	return &Selector{
		Providers: providers,
		Catalog:   catalog,
		Breakers:  breakers,
		Latencies: map[string]float64{},
		Weights:   DefaultRoutingWeights(),
	}
}

func (s *Selector) breakersFor(embed bool) map[string]*CircuitBreaker {
	if embed && s.EmbedBreakers != nil {
		return s.EmbedBreakers
	}
	return s.Breakers
}

func (s *Selector) providersFor(embed bool) map[string]LLMProvider {
	if embed && s.EmbedProviders != nil {
		return s.EmbedProviders
	}
	return s.Providers
}

// breakerFor 取熔断器；不存在时返回一个永远放行的临时实例。
//
// 不返回 nil 是为了让调用点不必到处判空。新建的实例阈值正常，
// 但它不会被记录进 map，所以实际上等价于「没有熔断保护」。
func (s *Selector) breakerFor(name string, embed bool) *CircuitBreaker {
	if breaker, ok := s.breakersFor(embed)[name]; ok {
		return breaker
	}
	return NewCircuitBreaker(name, "chat", nil)
}

// ProviderCost 返回 provider 的成本权重。对应 _provider_cost。
func (s *Selector) ProviderCost(name string) float64 {
	if preset, ok := s.Catalog[name]; ok {
		if value, ok := numeric(preset["cost"]); ok {
			return value
		}
	}
	if value, ok := DefaultCost[name]; ok {
		return value
	}
	return 5.0
}

// ProviderQuality 返回 provider 的质量权重。对应 _provider_quality。
func (s *Selector) ProviderQuality(name string) float64 {
	if preset, ok := s.Catalog[name]; ok {
		if value, ok := numeric(preset["quality"]); ok {
			return value
		}
	}
	if value, ok := DefaultQuality[name]; ok {
		return value
	}
	return 0.5
}

func numeric(raw any) (float64, bool) {
	switch typed := raw.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

// ProviderAccepts 判断 provider 是否接受这个模型。
//
// 对应 _provider_accepts：委托给 model_compat 的 allowlist / deny 判定。
func (s *Selector) ProviderAccepts(name, model string) bool {
	var preset map[string]any
	if raw, ok := s.Catalog[name]; ok {
		preset = raw
	}
	return ProviderSupportsModel(name, preset, model, nil)
}

// FindCandidates 找出可能接受该模型的 provider。
//
// 对应 _find_candidates。两层：
//  1. 按 catalog 的 model_prefixes 匹配（配置优先，扩容新 provider 不用改代码）
//  2. 兜底的内置映射（claude→anthropic 等），最后是「所有接受的 provider」
func (s *Selector) FindCandidates(model string) []LLMProvider {
	return s.FindCandidatesIn(model, s.Providers)
}

// FindCandidatesIn 在给定的 provider 集合里找候选。
//
// embed 路径要用自己的 provider 集合：向量化模型通常和对话模型由不同 provider 提供，
// 拿对话的候选去选 embed provider 会选到根本不支持 embedding 的那个。
func (s *Selector) FindCandidatesIn(model string, pool map[string]LLMProvider) []LLMProvider {
	modelLower := strings.ToLower(model)

	var matched []LLMProvider
	for name, preset := range s.Catalog {
		if _, ok := pool[name]; !ok {
			continue
		}
		prefixes, _ := preset["model_prefixes"].([]any)
		for _, raw := range prefixes {
			prefix := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
			if prefix == "" {
				continue
			}
			if strings.Contains(modelLower, prefix) && s.ProviderAccepts(name, model) {
				matched = append(matched, pool[name])
				break
			}
		}
	}
	if len(matched) > 0 {
		sortProviders(matched)
		return matched
	}

	pick := func(name string) []LLMProvider {
		if _, ok := pool[name]; ok && s.ProviderAccepts(name, model) {
			return []LLMProvider{pool[name]}
		}
		return nil
	}

	if strings.Contains(modelLower, "claude") {
		if picked := pick("anthropic"); picked != nil {
			return picked
		}
	}
	if strings.Contains(modelLower, "deepseek") {
		if picked := pick("deepseek"); picked != nil {
			return picked
		}
	}
	for _, needle := range []string{"gpt", "o1", "o3", "embedding"} {
		if strings.Contains(modelLower, needle) {
			if picked := pick("openai"); picked != nil {
				return picked
			}
			break
		}
	}
	// 最后兜底：注册了 openai 就用它（源实现如此，方便未识别模型走默认通道）
	if picked := pick("openai"); picked != nil {
		return picked
	}
	return s.CompatibleProvidersIn(model, pool)
}

// CompatibleProviders 返回所有接受该模型的 provider。
//
// 对应 _compatible_providers。
func (s *Selector) CompatibleProviders(model string) []LLMProvider {
	return s.CompatibleProvidersIn(model, s.Providers)
}

// CompatibleProvidersIn 在给定集合里找接受该模型的 provider。
func (s *Selector) CompatibleProvidersIn(model string, pool map[string]LLMProvider) []LLMProvider {
	var out []LLMProvider
	for name, provider := range pool {
		if s.ProviderAccepts(name, model) {
			out = append(out, provider)
		}
	}
	sortProviders(out)
	return out
}

func sortProviders(list []LLMProvider) {
	sort.Slice(list, func(i, j int) bool { return list[i].Name() < list[j].Name() })
}

// WeightedSelect 按成本/延迟/质量加权随机选一个。
//
// 对应 _weighted_select。分数公式：
//
//	score = w_cost/cost + w_latency*(1000/latency) + w_quality*quality
//
// 三项都做了倒数或归一，让「便宜/快/好」都朝高分方向。
// 随机而不是取最高分：多个 provider 之间要分摊流量，否则最便宜那个会被打满。
func (s *Selector) WeightedSelect(candidates []LLMProvider) LLMProvider {
	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) == 1 {
		return candidates[0]
	}

	scores := make([]float64, len(candidates))
	var total float64
	for i, provider := range candidates {
		name := provider.Name()
		cost := s.ProviderCost(name)
		if cost < 0.01 {
			cost = 0.01
		}
		latency := s.Latencies[name]
		if latency < 1.0 {
			latency = 500.0
		}
		if latency < 1.0 {
			latency = 1.0
		}
		quality := s.ProviderQuality(name)

		score := s.Weights.Cost*(1.0/cost) +
			s.Weights.Latency*(1000.0/latency) +
			s.Weights.Quality*quality
		scores[i] = score
		total += score
	}

	if total <= 0 {
		return candidates[s.randIntn(len(candidates))]
	}

	r := s.randFloat() * total
	var cumulative float64
	for i, score := range scores {
		cumulative += score
		if r <= cumulative {
			return candidates[i]
		}
	}
	return candidates[len(candidates)-1]
}

func (s *Selector) randFloat() float64 {
	if s.Rand != nil {
		return s.Rand.Float64()
	}
	return rand.Float64()
}

func (s *Selector) randIntn(n int) int {
	if s.Rand != nil {
		return s.Rand.Intn(n)
	}
	return rand.Intn(n)
}

// Select 选一个 provider，没有可用时返回 nil。
//
// 对应 _select。四条路径，优先级从高到低：
//  1. 租户绑定的 provider（支持该模型且熔断器放行）
//  2. 调用方 hint 指定的 provider
//  3. catalog 前缀匹配的候选
//  4. 兜底的内置映射
//
// 候选都过一遍熔断器；全开时不再尝试选别的，因为没有别的了。
// refresh 回调用于「候选为空」时拉一次最新 provider 列表再重试，
// 对应源实现的 refresh_providers。
func (s *Selector) Select(model, hint string, tenantID int64, embed bool, refresh func() bool) LLMProvider {
	providers := s.providersFor(embed)

	if tenantID != 0 && s.TenantRoutes != nil {
		if bound := s.TenantRoutes(model, tenantID); bound != "" {
			if _, ok := providers[bound]; ok {
				if !s.ProviderAccepts(bound, model) {
					slog.Warn("租户绑定的 provider 不支持该模型，回退",
						"provider", bound, "model", model)
				} else if s.breakerFor(bound, embed).Allow() {
					return providers[bound]
				} else {
					slog.Warn("租户绑定的 provider 已熔断，回退",
						"provider", bound, "tenant", tenantID, "model", model)
				}
			}
		}
	}

	if hint != "" {
		if _, ok := providers[hint]; ok {
			if !s.ProviderAccepts(hint, model) {
				slog.Warn("hint 的 provider 不支持该模型，改选兼容的",
					"provider", hint, "model", model)
			} else if s.breakerFor(hint, embed).Allow() {
				return providers[hint]
			} else {
				slog.Warn("hint 的 provider 已熔断，回退", "provider", hint)
			}
		}
	}

	candidates := s.FindCandidatesIn(model, providers)
	if len(candidates) == 0 {
		if refresh != nil && refresh() {
			return s.Select(model, hint, tenantID, embed, refresh)
		}
		candidates = s.CompatibleProvidersIn(model, providers)
		if len(candidates) == 0 {
			names := make([]string, 0, len(providers))
			for name := range providers {
				names = append(names, name)
			}
			sort.Strings(names)
			slog.Error("没有 provider 接受该模型", "model", model, "providers", strings.Join(names, ","))
			return nil
		}
	}

	available := make([]LLMProvider, 0, len(candidates))
	for _, provider := range candidates {
		if s.breakerFor(provider.Name(), embed).Allow() {
			available = append(available, provider)
		}
	}

	if len(available) == 0 {
		if refresh != nil && refresh() {
			return s.Select(model, hint, tenantID, embed, refresh)
		}
		kind := "chat"
		if embed {
			kind = "embed"
		}
		slog.Error("候选 provider 全部熔断", "kind", kind, "model", model)
		return nil
	}

	return s.WeightedSelect(available)
}

// NormalizeMessages 把任意消息表示统一成 ChatMessage。
//
// 对应 normalize_messages。支持 ChatMessage 与 map[string]any 两种输入，
// 其他类型报错而不是静默跳过：静默跳过会让请求发出时少几条消息，
// 模型看到残缺上下文，排查成本极高。
func NormalizeMessages(raw []any) ([]ChatMessage, error) {
	out := make([]ChatMessage, 0, len(raw))
	for i, item := range raw {
		switch typed := item.(type) {
		case ChatMessage:
			out = append(out, typed)
		case map[string]any:
			message := ChatMessage{
				Role:            stringValue(typed["role"], "user"),
				Content:         typed["content"],
				ToolCallID:      stringValue(typed["tool_call_id"], ""),
				CacheBreakpoint: boolValue(typed["cache_breakpoint"]),
			}
			out = append(out, message)
		default:
			return nil, fmt.Errorf("gateway: 第 %d 条消息类型不支持：%T", i, item)
		}
	}
	return out, nil
}

func stringValue(raw any, fallback string) string {
	if text, ok := raw.(string); ok && text != "" {
		return text
	}
	return fallback
}

func boolValue(raw any) bool {
	if value, ok := raw.(bool); ok {
		return value
	}
	return false
}
