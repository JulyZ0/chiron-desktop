package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

// ProbeModels 是各 provider 的探活模型。对应 router.py 的 PROBE_MODELS。
//
// 用小模型而不是主力模型：探活每分钟都在跑，用大模型会白白烧钱。
var ProbeModels = map[string]string{
	"openai":    "gpt-3.5-turbo",
	"anthropic": "claude-3-haiku-20240307",
	"deepseek":  "deepseek-chat",
	"google":    "gemini-2.0-flash",
	"xai":       "grok-beta",
	"groq":      "llama-3.1-8b-instant",
	"mistral":   "mistral-small-latest",
	"moonshot":  "moonshot-v1-8k",
}

// ProbeTimeout 是单次探活的超时。
const ProbeTimeout = 10 * time.Second

// HTTPGet 是拉取路由表所需的 HTTP 能力。
//
// 注入而不是直接用 http.Client：便于测试，也避免 gateway 包绑定具体实现。
type HTTPGet func(url string, headers map[string]string, timeout time.Duration) (body []byte, status int, err error)

// DeleteCache 删除某次请求对应的缓存条目，返回删除条数。
//
// 对应 router.py:860 的 delete_cache。要先选 provider 才能算出完整的缓存域
// （域里含 provider 特有参数），所以这里也要走一次选路。
func (o *Orchestrator) DeleteCache(ctx context.Context, req ChatRequest) int {
	if o.Cache == nil || len(req.Tools) > 0 || req.Model == "" || o.CacheIdentity == nil {
		return 0
	}

	messages, err := NormalizeMessages(req.Messages)
	if err != nil {
		return 0
	}

	cacheTenant, cacheUser, cachePrivate := o.CacheIdentity(req.TenantID, req.Private)
	if cachePrivate || cacheTenant == 0 || cacheUser == "" {
		return 0
	}

	tenant := req.TenantID
	if tenant == 0 {
		tenant = cacheTenant
	}
	provider := o.Selector.Select(req.Model, req.ProviderHint, tenant, false, o.Refresh)
	if provider == nil {
		return 0
	}

	opts := CacheOptions{
		UserID:         cacheUser,
		Private:        cachePrivate,
		PolicyDigest:   policyDigestFor(req),
		ModelLineage:   provider.Name() + ":" + req.Model,
		ResponseFormat: o.effectiveResponseFormat(provider, req.ResponseFormat),
	}
	return o.Cache.Delete(tenantString(cacheTenant, req.TenantID), req.Model,
		messages, req.Tools, req.Temperature, opts)
}

// effectiveResponseFormat 返回 provider 实际支持的 response_format。
//
// 对应 _provider_extra_kwargs。不支持时必须**丢弃**而不是报错：
// 前端不知道每个 provider 的能力，硬塞过去会让请求直接失败，
// 而实际上只要降级成纯文本就能返回结果。
func (o *Orchestrator) effectiveResponseFormat(provider LLMProvider, format map[string]any) map[string]any {
	if len(format) == 0 {
		return nil
	}
	if !provider.SupportsResponseFormat() {
		slog.Info("provider 不支持 response_format，已丢弃（回答将是纯文本）",
			"provider", provider.Name())
		return nil
	}
	return format
}

// Embed 把文本向量化。
//
// 对应 router.py:926 的 embed。走独立的 provider 集合与熔断器。
func (o *Orchestrator) Embed(ctx context.Context, text, model, providerHint string) EmbeddingResponse {
	provider := o.Selector.Select(model, providerHint, 0, true, o.Refresh)
	if provider == nil {
		return EmbeddingResponse{}
	}

	response, err := provider.Embed(ctx, text, model)
	if err != nil {
		o.Selector.breakerFor(provider.Name(), true).RecordFailure()
		if o.Keys != nil {
			o.Keys.NoteLastError(provider.Name(), err)
		}
		if o.OnError != nil {
			o.OnError(provider.Name(), model, err)
		}
		return EmbeddingResponse{}
	}

	o.Selector.breakerFor(provider.Name(), true).RecordSuccess()
	return response
}

// ProbeModel 返回某 provider 的探活模型。对应 _probe_model。
//
// catalog 里配了就用配置的，否则用内置默认；都没有返回空串（表示跳过探活）。
func (o *Orchestrator) ProbeModel(name string) string {
	if o.Selector != nil {
		if preset, ok := o.Selector.Catalog[name]; ok {
			if model, ok := preset["probe_model"].(string); ok && model != "" {
				return model
			}
		}
	}
	return ProbeModels[name]
}

// ProviderHealth 是单个 provider 的探活结果。
type ProviderHealth struct {
	Status  string `json:"status"`
	Circuit string `json:"circuit"`
	Probe   string `json:"probe,omitempty"`
	Message string `json:"message,omitempty"`
}

// HealthCheck 逐个探活 provider。
//
// 对应 health_check。发一个 max_tokens=1、temperature=0 的最小请求：
// 只验证「能通」，不验证「答得好」。
//
// 没有探活模型的 provider 报 ok + probe=skipped：那些多半是自定义端点，
// 瞎探反而会触发它们的计费或告警。
func (o *Orchestrator) HealthCheck(ctx context.Context) map[string]ProviderHealth {
	result := make(map[string]ProviderHealth, len(o.Selector.Providers))

	for name, provider := range o.Selector.Providers {
		breaker := o.Selector.breakerFor(name, false)
		probeModel := o.ProbeModel(name)

		if probeModel == "" {
			result[name] = ProviderHealth{
				Status:  "ok",
				Circuit: string(breaker.State()),
				Probe:   "skipped",
			}
			continue
		}

		probeCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
		opts := ChatOptions{MaxTokens: 1, Temperature: 0.001}
		response, err := provider.Chat(probeCtx,
			[]ChatMessage{{Role: "user", Content: "ping"}}, probeModel, opts)
		cancel()

		if err != nil {
			breaker.RecordFailure()
			result[name] = ProviderHealth{
				Status:  "error",
				Circuit: string(breaker.State()),
				Message: err.Error(),
			}
			continue
		}
		if response.FinishReason == "error" {
			result[name] = ProviderHealth{
				Status:  "error",
				Circuit: string(breaker.State()),
				Message: "probe failed",
			}
			continue
		}

		breaker.RecordSuccess()
		result[name] = ProviderHealth{
			Status:  "ok",
			Circuit: string(breaker.State()),
		}
	}
	return result
}

// ResetBreaker 重置某 provider 的两个熔断器。
//
// 对应 reset_breaker。chat 与 embed 两套都重置：只重置其中一个的话，
// 运维以为修好了，向量化那条路还是不通。
func (o *Orchestrator) ResetBreaker(providerName string) bool {
	if o.Selector == nil {
		return false
	}
	found := false
	if breaker, ok := o.Selector.Breakers[providerName]; ok {
		breaker.Reset()
		found = true
	}
	if breaker, ok := o.Selector.EmbedBreakers[providerName]; ok {
		breaker.Reset()
		found = true
	}
	return found
}

// Close 关闭所有 provider 连接。对应 close。
func (o *Orchestrator) Close() error {
	if o.Selector == nil {
		return nil
	}
	var firstErr error
	for _, provider := range o.Selector.Providers {
		if err := provider.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ProviderStats 是单个 provider 的运行状态。
type ProviderStats struct {
	CircuitState      string  `json:"circuit_state"`
	EmbedCircuitState string  `json:"embed_circuit_state"`
	AvgLatencyMS      float64 `json:"avg_latency_ms"`
}

// RouterStats 是整体运行状态。对应 stats。
type RouterStats struct {
	Providers    map[string]ProviderStats `json:"providers"`
	Cache        map[string]int64         `json:"cache,omitempty"`
	TenantRoutes int                      `json:"tenant_routes"`
}

// Stats 返回运行状态快照。
func (o *Orchestrator) Stats() RouterStats {
	stats := RouterStats{Providers: map[string]ProviderStats{}}
	if o.Selector == nil {
		return stats
	}

	for name := range o.Selector.Providers {
		entry := ProviderStats{
			CircuitState: string(o.Selector.breakerFor(name, false).State()),
		}
		if breaker, ok := o.Selector.EmbedBreakers[name]; ok {
			entry.EmbedCircuitState = string(breaker.State())
		}
		if latency, ok := o.Selector.Latencies[name]; ok {
			// 保留一位小数，与源实现的 round(x, 1) 一致。
			entry.AvgLatencyMS = float64(int(latency*10+0.5)) / 10
		}
		stats.Providers[name] = entry
	}

	if o.Cache != nil {
		stats.Cache = o.Cache.Stats()
	}
	return stats
}

// ModelRoute 是一条租户模型路由。
//
// 对应 sync_routes 拉取的 /v1/internal/model-routes 的条目。
type ModelRoute struct {
	TenantID        string `json:"tenant_id"`
	ModelID         string `json:"model_id"`
	PrimaryProvider string `json:"primary_provider"`
	Enabled         *bool  `json:"enabled"`
}

// IsEnabled 判断路由是否启用。缺省为启用。
func (r ModelRoute) IsEnabled() bool {
	return r.Enabled == nil || *r.Enabled
}

// SyncRoutes 从网关拉取租户路由表，返回加载的条目数。
//
// 对应 sync_routes。地址或令牌缺失时静默跳过返回 0——
// 这不是错误，单实例部署根本不配这两个值。
func (o *Orchestrator) SyncRoutes(ctx context.Context, gatewayURL, internalToken string, fetch HTTPGet) int {
	if gatewayURL == "" || internalToken == "" || fetch == nil {
		slog.Info("sync_routes 跳过：未配置 gateway_url 或 internal_token")
		return 0
	}

	body, status, err := fetch(
		gatewayURL+"/v1/internal/model-routes",
		map[string]string{"X-Internal-Token": internalToken},
		10*time.Second,
	)
	if err != nil {
		slog.Warn("sync_routes 失败", "err", err)
		return 0
	}
	if status != 200 {
		slog.Warn("sync_routes 返回非 200", "status", status)
		return 0
	}

	var payload struct {
		Routes []ModelRoute `json:"routes"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		slog.Warn("sync_routes 解析失败", "err", err)
		return 0
	}

	tenantMap := map[int64][]ModelRoute{}
	for _, route := range payload.Routes {
		tenant := parseTenantID(route.TenantID)
		if tenant == 0 {
			continue
		}
		tenantMap[tenant] = append(tenantMap[tenant], route)
	}

	o.tenantRoutes = tenantMap
	slog.Info("sync_routes 已加载", "routes", len(payload.Routes), "tenants", len(tenantMap))
	return len(payload.Routes)
}

// TenantProvider 查某租户对某模型绑定的 provider。
//
// 对应 _get_tenant_provider。只看启用的路由，且 model_id 要完全匹配。
func (o *Orchestrator) TenantProvider(model string, tenantID int64) string {
	if tenantID == 0 {
		return ""
	}
	for _, route := range o.tenantRoutes[tenantID] {
		if route.ModelID == model && route.IsEnabled() {
			return route.PrimaryProvider
		}
	}
	return ""
}

// parseTenantID 把租户标识归一化成整数。对应 to_tenant_int。
func parseTenantID(raw string) int64 {
	var value int64
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0
		}
		value = value*10 + int64(r-'0')
		if value > 1<<62 {
			return 0
		}
	}
	return value
}

// EnsureOrchestratorRouting 把 SyncRoutes 的结果接到 Selector 上。
//
// 单独一个函数是因为 Selector.TenantRoutes 是函数类型，
// 需要闭包捕获 Orchestrator 才能读到最新路由表。
func (o *Orchestrator) EnsureOrchestratorRouting() {
	if o.Selector == nil {
		return
	}
	o.Selector.TenantRoutes = func(model string, tenantID int64) string {
		return o.TenantProvider(model, tenantID)
	}
}

// RouteCount 返回已加载的租户路由条数。
func (o *Orchestrator) RouteCount() int {
	total := 0
	for _, routes := range o.tenantRoutes {
		total += len(routes)
	}
	return total
}

// 保证 fmt 被用到（错误信息格式化的备用）。
var _ = fmt.Sprintf
