package gateway

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// PreflightTokens 是未指定 max_tokens 时的预扣量。对应 router.py:41 的 _PREFLIGHT_TOKENS。
//
// 4096：够覆盖绝大多数单轮对话，又不会把预算锁得太死。估多了会让并发请求
// 互相挤占，估少了会让预算在结算时集中爆发。
const PreflightTokens = 4096

// DefaultPolicyDigest 是"请求没带策略摘要"时补上的占位值。
//
// 缓存域要求 policy_digest 非空（见 CacheDomain.Enabled）：空串意味着"这次请求
// 没有可比较的策略"，而缓存跨策略复用回答是数据泄漏。问题是桌面版没有策略服务，
// 所有请求都不带——于是缓存域恒不成立，缓存层一次都不会命中（配置改了也看不出来）。
//
// 用一个进程内恒定的占位值补上：它不会把"A 策略的答案"塞给"B 策略的请求"
// （真带了策略的请求仍用自己那份摘要），只是让"都没策略"这种常见情形可以缓存。
const DefaultPolicyDigest = "deployment-default"

// policyDigestFor 返回本次请求进入缓存域时使用的策略摘要。
func policyDigestFor(req ChatRequest) string {
	if digest := strings.TrimSpace(req.PolicyDigest); digest != "" {
		return digest
	}
	return DefaultPolicyDigest
}

// LatencySmoothing 是延迟估计的平滑系数。对应 router.py 的 `0.8*old + 0.2*new`。
//
// 指数平滑而不是直接覆盖：单次抖动不该立刻改变选路偏好，
// 但持续变慢要能渐进反映出来。
const LatencySmoothing = 0.2

// ChatRequest 是一次对话请求。
type ChatRequest struct {
	Messages       []any
	Model          string
	TenantID       int64
	ProviderHint   string
	MaxTokens      int
	Temperature    float64
	Tools          []map[string]any
	ResponseFormat map[string]any
	// Private 为 nil 时由 CacheIdentity 决定。
	Private      *bool
	PolicyDigest string
}

// CacheIdentity 解析缓存身份。
//
// 对应 _runtime_cache_identity。返回缓存租户、用户、以及私密标志。
// 源实现从运行时上下文读，Go 用函数注入。
type CacheIdentity func(tenantID int64, private *bool) (cacheTenant int64, user string, isPrivate bool)

// ModelRateReason 返回模型调用限流的原因，空串表示未限流。
//
// 对应 _model_rate_reason。返回 "tenant" / "user" 表示哪一级超限。
type ModelRateReason func(tenantID int64) string

// Orchestrator 把缓存、预算、选路、熔断、用量统计串成一次完整调用。
//
// 对应 router.py 的 GatewayRouter.chat / chat_stream 的编排部分。
// 决策层在 Selector，这里只负责「按什么顺序做哪些事」。
type Orchestrator struct {
	Selector *Selector
	Cache    *SemanticCache
	Budget   *TokenBudget
	Keys     *KeyRing
	// Degrader 在模型不可用时挑同系列替代品；nil 时用内置档位表。
	Degrader *ModelDegrader

	// CacheIdentity 解析缓存身份，为 nil 时不做缓存。
	CacheIdentity CacheIdentity
	// ModelRateReason 检查限流，为 nil 时不检查。
	ModelRateReason ModelRateReason
	// ProviderExtra 返回 provider 特有的额外参数与生效的 response_format。
	// 对应 _provider_extra_kwargs，为 nil 时直接用请求里的 ResponseFormat。
	ProviderExtra func(provider LLMProvider, responseFormat map[string]any) (map[string]any, map[string]any)
	// Refresh 在选路失败时刷新 provider 列表，对应 refresh_providers。
	Refresh func() bool

	// OnUsage 在成功调用后回报用量（对应 record_model_usage）。
	OnUsage func(provider, model string, tenantID int64, response ChatResponse, latency time.Duration)
	// OnError 在失败后回报异常（对应 record_model_error）。
	OnError func(provider, model string, err error)
	// OnSpanStart/OnSpanEnd 是追踪钩子。
	OnSpanStart func(model, provider string, tenantID int64, stream bool) any
	OnSpanEnd   func(span any)

	// tenantRoutes 是 sync_routes 拉来的租户路由表，按租户分组。
	tenantRoutes map[int64][]ModelRoute
}

func (o *Orchestrator) span(models providerSpanInfo) any {
	if o.OnSpanStart == nil {
		return nil
	}
	return o.OnSpanStart(models.model, models.provider, models.tenantID, models.stream)
}

type providerSpanInfo struct {
	model, provider string
	tenantID        int64
	stream          bool
}

// Chat 执行一次非流式对话补全。
//
// 对应 router.py:679 的 chat。返回的错误不用 error 承载，而是放在
// ChatResponse 里（finish_reason="error" + message）——调用方只需检查一个字段。
// 源实现如此，保留：这样重试、降级、缓存这些路径都统一处理。
func (o *Orchestrator) Chat(ctx context.Context, req ChatRequest) ChatResponse {
	messages, err := NormalizeMessages(req.Messages)
	if err != nil {
		return errorResponse(req.Model, "none", err.Error())
	}

	var provider LLMProvider
	var cacheTenant int64
	var cacheUser string
	var cachePrivate bool
	cacheReady := false

	// 缓存路径：需要先选 provider 拿到 provider 特有的参数，
	// 因为缓存域要包含那些参数（同一个模型不同 provider 的回答不能混用）。
	if o.Cache != nil && len(req.Tools) == 0 && o.CacheIdentity != nil {
		cacheTenant, cacheUser, cachePrivate = o.CacheIdentity(req.TenantID, req.Private)
		if !cachePrivate && cacheTenant != 0 && cacheUser != "" && req.Model != "" {
			tenant := req.TenantID
			if tenant == 0 {
				tenant = cacheTenant
			}
			provider = o.Selector.Select(req.Model, req.ProviderHint, tenant, false, o.Refresh)
			if provider == nil {
				return errorResponse(req.Model, "none", o.noProviderMessage(req.Model))
			}
			cacheReady = true

			opts := CacheOptions{
				UserID:         cacheUser,
				Private:        cachePrivate,
				PolicyDigest:   policyDigestFor(req),
				ModelLineage:   provider.Name() + ":" + req.Model,
				ResponseFormat: req.ResponseFormat,
			}
			if cached := o.Cache.Lookup(tenantString(cacheTenant, req.TenantID), req.Model,
				messages, req.Tools, req.Temperature, opts); cached != nil {
				cached.Provider = provider.Name()
				cached.Model = req.Model
				return *cached
			}
		}
	}

	// 限流
	if o.ModelRateReason != nil {
		if scope := o.ModelRateReason(req.TenantID); scope != "" {
			response := errorResponse(req.Model, "none", "model calls rate limited for this "+scope)
			response.ErrorCode = "rate_limited"
			return response
		}
	}

	if provider == nil {
		provider = o.Selector.Select(req.Model, req.ProviderHint, req.TenantID, false, o.Refresh)
	}
	if provider == nil {
		return errorResponse(req.Model, "none", o.noProviderMessage(req.Model))
	}

	// 预算预扣
	var reservation *Reservation
	if o.Budget != nil && req.TenantID != 0 {
		estimate := req.MaxTokens
		if estimate <= 0 {
			estimate = PreflightTokens
		}
		reserved, reserveErr := ReserveBudget(ctx, o.Budget, req.TenantID, estimate, 0)
		if reserveErr != nil {
			slog.Warn("预算预扣失败，继续执行", "tenant", req.TenantID, "err", reserveErr)
		} else if reserved == nil {
			return errorResponse(req.Model, provider.Name(), "tenant budget exhausted")
		} else {
			reservation = reserved
		}
	}

	start := time.Now()
	opts := ChatOptions{
		MaxTokens:      req.MaxTokens,
		Temperature:    req.Temperature,
		Tools:          req.Tools,
		ResponseFormat: req.ResponseFormat,
	}

	// 候选链：首选 provider 失败后，同模型的其它 provider 继续尝试。
	// 确定性客户端错误（400/401/404…）换 provider 也没用，直接返回。
	model := req.Model
	var (
		response     ChatResponse
		callErr      error
		used         LLMProvider
		lastProvider string
	)
	attempted := make(map[string]struct{}, 2)
	deterministic := false
	for _, candidate := range o.chatCandidates(provider, model) {
		attempted[candidate.Name()] = struct{}{}
		lastProvider = candidate.Name()
		response, callErr = o.chatOnce(ctx, candidate, model, messages, opts, req.TenantID)
		if callErr == nil {
			used = candidate
			break
		}
		if IsDeterministicClientError(callErr) {
			deterministic = true
			break
		}
	}

	// 同模型的所有 provider 都失败后，再试同系列降级模型（SeriesFallback）。
	if used == nil && !deterministic {
		if fallbackModel := o.selectFallbackModel(model, provider.Name()); fallbackModel != "" && o.Selector != nil {
			if fallbackProvider := o.Selector.Select(fallbackModel, "", req.TenantID, false, nil); fallbackProvider != nil {
				if _, dup := attempted[fallbackProvider.Name()]; !dup {
					model = fallbackModel
					lastProvider = fallbackProvider.Name()
					response, callErr = o.chatOnce(ctx, fallbackProvider, model, messages, opts, req.TenantID)
					if callErr == nil {
						used = fallbackProvider
					}
				}
			}
		}
	}

	if used == nil {
		// 失败要释放预扣，否则这笔额度要等 24 小时 TTL 才回来。
		if reservation != nil {
			if releaseErr := ReleaseBudget(ctx, o.Budget, reservation); releaseErr != nil {
				slog.Warn("释放预算预扣失败", "tenant", req.TenantID, "err", releaseErr)
			}
		}
		if callErr == nil {
			callErr = errors.New("all providers failed")
		}
		return errorResponse(req.Model, lastProvider, callErr.Error())
	}

	latency := time.Since(start)
	provider = used
	response.Provider = used.Name()
	response.Model = model
	response.LatencyMS = float64(latency.Milliseconds())

	if o.OnUsage != nil {
		o.OnUsage(used.Name(), model, req.TenantID, response, latency)
	}

	o.breakerFor(used.Name()).RecordSuccess()

	// 存缓存（有 cacheReady 说明缓存路径是可用的）。
	// 降级模型的结果不按原模型缓存，否则会把弱模型回答喂给强模型请求。
	if o.Cache != nil && cacheReady && model == req.Model && len(req.Tools) == 0 && response.FinishReason != "error" {
		opts := CacheOptions{
			UserID:         cacheUser,
			Private:        cachePrivate,
			PolicyDigest:   policyDigestFor(req),
			ModelLineage:   used.Name() + ":" + model,
			ResponseFormat: req.ResponseFormat,
		}
		o.Cache.Store(tenantString(cacheTenant, req.TenantID), model,
			messages, req.Tools, req.Temperature, response, opts)
	}

	// 结算预算
	if o.Budget != nil && reservation != nil {
		if commitErr := CommitBudget(ctx, o.Budget, reservation, response.TotalTokens()); commitErr != nil {
			slog.Warn("结算预算失败", "tenant", req.TenantID, "err", commitErr)
		}
	}

	return response
}

// chatCandidates 返回本次调用的 provider 尝试顺序：首选在前，其余同模型候选按名字排。
//
// 熔断中的 provider 不进入候选——选它只会再失败一次并拖长请求。
// 首选来自 Select（可能走租户绑定或 hint），不一定在 FindCandidates 里，
// 因此先放首选再去重追加。
func (o *Orchestrator) chatCandidates(primary LLMProvider, model string) []LLMProvider {
	if primary == nil {
		return nil
	}
	out := []LLMProvider{primary}
	seen := map[string]struct{}{primary.Name(): {}}
	if o.Selector == nil {
		return out
	}
	for _, candidate := range o.Selector.FindCandidates(model) {
		if _, dup := seen[candidate.Name()]; dup {
			continue
		}
		if !o.breakerFor(candidate.Name()).Allow() {
			continue
		}
		seen[candidate.Name()] = struct{}{}
		out = append(out, candidate)
	}
	return out
}

// chatOnce 调用一个 provider，并记录延迟、熔断、错误与追踪。
func (o *Orchestrator) chatOnce(ctx context.Context, provider LLMProvider, model string, messages []ChatMessage, opts ChatOptions, tenantID int64) (ChatResponse, error) {
	span := o.span(providerSpanInfo{model: model, provider: provider.Name(), tenantID: tenantID})
	start := time.Now()
	response, err := provider.Chat(ctx, messages, model, opts)
	latency := time.Since(start)

	if o.Selector != nil {
		name := provider.Name()
		previous := o.Selector.Latencies[name]
		if previous == 0 {
			previous = 500
		}
		o.Selector.Latencies[name] = previous*(1-LatencySmoothing) +
			float64(latency.Milliseconds())*LatencySmoothing
	}

	if err != nil {
		// 确定性客户端错误不计入熔断：它们说明请求本身有问题，
		// 记成 provider 故障会让熔断器被无效请求打爆。
		if !IsDeterministicClientError(err) {
			o.breakerFor(provider.Name()).RecordFailure()
		}
		if o.Keys != nil {
			o.Keys.NoteLastError(provider.Name(), err)
		}
		if o.OnError != nil {
			o.OnError(provider.Name(), model, err)
		}
	}
	if o.OnSpanEnd != nil {
		o.OnSpanEnd(span)
	}
	return response, err
}

// selectFallbackModel 选同系列降级模型；未知模型返回空串。
func (o *Orchestrator) selectFallbackModel(model, failedProvider string) string {
	if o.Selector == nil {
		return ""
	}
	degrader := o.Degrader
	if degrader == nil {
		degrader = NewModelDegrader(nil)
	}
	return degrader.Select(model, failedProvider, map[string]struct{}{model: {}})
}

func (o *Orchestrator) breakerFor(name string) *CircuitBreaker {
	if o.Selector == nil {
		return NewCircuitBreaker(name, "chat", nil)
	}
	return o.Selector.breakerFor(name, false)
}

// noProviderMessage 生成「没有 provider 能接这个模型」的说明。
func (o *Orchestrator) noProviderMessage(model string) string {
	if o.Selector == nil {
		return "no provider configured for model " + model
	}
	available := []string{}
	for name := range o.Selector.Providers {
		available = append(available, name)
	}
	family := ModelFamily(model)
	needed := DirectProviderByFamily[family]
	message := "no provider accepts model " + model
	if needed != "" {
		message += "（该模型需要 provider=" + needed + "）"
	}
	message += "；已注册：" + joinOrNone(available)
	return message
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "无"
	}
	out := ""
	for i, item := range items {
		if i > 0 {
			out += ","
		}
		out += item
	}
	return out
}

func numOr(value, fallback int64) int64 {
	if value != 0 {
		return value
	}
	return fallback
}

// tenantString 把缓存租户转成字符串（SemanticCache 的域字段是字符串）。
func tenantString(primary, fallback int64) string {
	return strconv.FormatInt(numOr(primary, fallback), 10)
}

// errorResponse 构造错误响应。
//
// 源实现所有失败都走这条路：调用方只看 finish_reason 与 message，
// 不需要区分是选路失败、预算不足还是上游报错。
func errorResponse(model, provider, message string) ChatResponse {
	return ChatResponse{
		FinishReason: "error",
		Message:      message,
		Provider:     provider,
		Model:        model,
	}
}

// IsErrorResponse 判断响应是否为错误。
func IsErrorResponse(response ChatResponse) bool {
	return response.FinishReason == "error"
}
