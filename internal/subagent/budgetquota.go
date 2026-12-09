package subagent

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 子代理预算的默认值。对应 subagent/budget.py:10-12。
const (
	// SubagentDefaultMaxTokens 是子代理的默认 token 预算。
	//
	// 200000：比主代理的单回合预算小得多。子代理是「做一件
	// 具体的事」，20 万 token 足够，再多说明任务该被拆开。
	SubagentDefaultMaxTokens = 200_000
	// SubagentDefaultMaxSeconds 是默认的墙钟上限。
	//
	// **0 表示不限时**。同步委派有自己的 300 秒上限，
	// 后台委派不该再叠一层。
	SubagentDefaultMaxSeconds = 0
	// SubagentDefaultMaxCost 是默认的花费上限（0 = 不限）。
	SubagentDefaultMaxCost = 0.0
	// SubagentBudgetEnvPrefix 是预算环境变量的前缀。
	SubagentBudgetEnvPrefix = "SUBAGENT"
)

// TaskBudgetSpec 是一次任务的预算上限。
//
// **三个维度各自独立**：token / 秒 / 花费。
// 任一维度耗尽即停止，不需要三个都到。
type TaskBudgetSpec struct {
	MaxTokens  int
	MaxSeconds int
	MaxCost    float64
	// MaxSteps 是步数上限（0 = 不限）。
	MaxSteps int
}

// Dict 转成对外字典。
func (b TaskBudgetSpec) Dict() map[string]any {
	return map[string]any{
		"max_tokens":  b.MaxTokens,
		"max_seconds": b.MaxSeconds,
		"max_cost":    b.MaxCost,
		"max_steps":   b.MaxSteps,
	}
}

// Unlimited 判断预算是否完全不限。
func (b TaskBudgetSpec) Unlimited() bool {
	return b.MaxTokens <= 0 && b.MaxSeconds <= 0 && b.MaxCost <= 0 && b.MaxSteps <= 0
}

// DescribeTaskBudget 返回预算的一行描述。
func DescribeTaskBudget(b TaskBudgetSpec) string {
	if b.Unlimited() {
		return "budget: unlimited"
	}
	parts := make([]string, 0, 4)
	if b.MaxTokens > 0 {
		parts = append(parts, fmt.Sprintf("%d tokens", b.MaxTokens))
	}
	if b.MaxSeconds > 0 {
		parts = append(parts, fmt.Sprintf("%ds", b.MaxSeconds))
	}
	if b.MaxCost > 0 {
		parts = append(parts, fmt.Sprintf("%.4f cost", b.MaxCost))
	}
	if b.MaxSteps > 0 {
		parts = append(parts, fmt.Sprintf("%d steps", b.MaxSteps))
	}
	return "budget: " + strings.Join(parts, ", ")
}

// ResolveTaskBudget 解析预算：显式值优先，否则读环境变量，再否则用默认。
//
// 对应 budget.from_env。**每个维度独立解析**——
// 调用方可能只限制 token 而不限制时间。
//
// `default_steps` 传 0，即子代理默认不限步数（token 预算已经
// 是更强的约束）。
func ResolveTaskBudget(maxTokens, maxSeconds int, maxCost float64,
	lookup func(string) string) TaskBudgetSpec {

	if lookup == nil {
		lookup = os.Getenv
	}

	tokens := maxTokens
	if tokens <= 0 {
		tokens = envIntWithPrefix(lookup, "MAX_TOKENS", SubagentDefaultMaxTokens)
	}

	seconds := maxSeconds
	if seconds <= 0 {
		seconds = envIntWithPrefix(lookup, "MAX_SECONDS", SubagentDefaultMaxSeconds)
	}

	cost := maxCost
	if cost <= 0 {
		cost = envFloatWithPrefix(lookup, "MAX_COST", SubagentDefaultMaxCost)
	}

	return TaskBudgetSpec{
		MaxTokens:  tokens,
		MaxSeconds: seconds,
		MaxCost:    cost,
		MaxSteps:   0,
	}
}

// envIntWithPrefix 读取 `<PREFIX>_<NAME>` 形式的整数环境变量。
func envIntWithPrefix(lookup func(string) string, name string, fallback int) int {
	raw := strings.TrimSpace(lookup(SubagentBudgetEnvPrefix + "_" + name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return parsed
}

// envFloatWithPrefix 读取浮点环境变量。
func envFloatWithPrefix(lookup func(string) string, name string, fallback float64) float64 {
	raw := strings.TrimSpace(lookup(SubagentBudgetEnvPrefix + "_" + name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

// ---------- 配额 ----------

// 子代理并发配额的默认值。对应 subagent/quota.py:11-14。
const (
	// QuotaDefaultSessionLimit 是单会话的并发上限。
	//
	// 8：一个会话同时跑 8 个子代理已经够多。再多的话
	// 用户根本无法同时跟踪它们的进展。
	QuotaDefaultSessionLimit = 8
	// QuotaDefaultTenantLimit 是单租户的并发上限。
	//
	// 24 = 3 个会话同时满载。防止一个租户用多个会话绕过单会话限制。
	QuotaDefaultTenantLimit = 24
	// QuotaDefaultGlobalLimit 是全局并发上限。
	//
	// 96 = 4 个租户同时满载。防止整个部署被子代理压垮。
	QuotaDefaultGlobalLimit = 96
	// QuotaDefaultLeaseSeconds 是配额租约的秒数。
	//
	// 3600：一小时的租约足够长（子代理很少跑超过一小时），
	// 又能在进程崩溃时自动回收。
	QuotaDefaultLeaseSeconds = 3600
)

// 配额层名。
const (
	// QuotaLayerTenant 是租户层。
	QuotaLayerTenant = "tenant"
	// QuotaLayerSession 是会话层。
	QuotaLayerSession = "session"
	// QuotaLayerGlobal 是全局层。
	QuotaLayerGlobal = "global"
)

// QuotaAcquireLua 是获取配额的 Lua 脚本。
//
// **关键的两段**：
//
//  1. 先 ZREMRANGEBYSCORE 清掉过期成员
//  2. 再逐层检查 ZCARD
//
// 第 1 段不能省：进程崩溃时租约不会主动释放，只能靠
// score 过期。不清过期成员的话，死租约会永久占住配额。
//
// **不过期时间**：三层共用同一个 score `now + lease_ms`，
// 因为它们在同一次 acquire 里被一起加上。
const QuotaAcquireLua = `
local now = tonumber(ARGV[1])
local lease_ms = tonumber(ARGV[2])
local member = ARGV[3]
local lim = {tonumber(ARGV[4]), tonumber(ARGV[5]), tonumber(ARGV[6])}
local names = {'tenant', 'session', 'global'}

-- 先清掉已过期的租约，避免死租约永久占住配额。
for i = 1, 3 do
  redis.call('ZREMRANGEBYSCORE', KEYS[i], '-inf', now)
end

for i = 1, 3 do
  if lim[i] > 0 and redis.call('ZCARD', KEYS[i]) >= lim[i] then
    return names[i]
  end
end

for i = 1, 3 do
  redis.call('ZADD', KEYS[i], now + lease_ms, member)
  redis.call('PEXPIRE', KEYS[i], lease_ms)
end
return 'ok'
`

// QuotaReleaseLua 是释放配额的 Lua 脚本。
//
// 三层一次删掉。**删不存在的成员是幂等的**：重复释放不报错。
const QuotaReleaseLua = `
for i = 1, 3 do
  redis.call('ZREM', KEYS[i], ARGV[1])
end
return 1
`

// QuotaLimits 返回三层并发上限。
//
// 对应 limits()。返回顺序是 **(租户, 会话, 全局)**——与 Lua 里
// 的键顺序 `{tenant, session, global}` 一致。
//
// **`max(0, ...)`：负值夹到 0，而 0 表示「这一层不限」**。
//
// 这与命令白名单的语义**正好相反**：
//
//	配额 0     → 不限（运维想关掉某层限制）
//	白名单空   → 全禁（没有安全兜底）
//
// 两者的默认方向不同是因为目的不同：配额防过载，
// 过载的兜底是「让它跑」而不是「让它死」。
func QuotaLimits(lookup func(string) string) (tenant, session, global int) {
	if lookup == nil {
		lookup = os.Getenv
	}
	tenant = envIntDefault(lookup, "SUBAGENT_QUOTA_PER_TENANT", QuotaDefaultTenantLimit)
	session = envIntDefault(lookup, "SUBAGENT_QUOTA_PER_SESSION", QuotaDefaultSessionLimit)
	global = envIntDefault(lookup, "SUBAGENT_QUOTA_GLOBAL", QuotaDefaultGlobalLimit)

	if tenant < 0 {
		tenant = 0
	}
	if session < 0 {
		session = 0
	}
	if global < 0 {
		global = 0
	}
	return tenant, session, global
}

// QuotaLeaseSeconds 返回租约秒数。
//
// 对应 lease_seconds。**下限是 1 不是 0**：
// 租约 0 秒意味着刚加上就过期，配额永远拿不到。
func QuotaLeaseSeconds(lookup func(string) string) int {
	if lookup == nil {
		lookup = os.Getenv
	}
	value := envIntDefault(lookup, "SUBAGENT_QUOTA_LEASE_SECONDS", QuotaDefaultLeaseSeconds)
	if value < 1 {
		return 1
	}
	return value
}

// envIntDefault 读取整数环境变量，解析失败用默认值。
func envIntDefault(lookup func(string) string, name string, fallback int) int {
	raw := strings.TrimSpace(lookup(name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return parsed
}

// NewQuotaOwnerID 生成配额持有者标识。
//
// 对应 new_owner_id。**12 位十六进制**：48 位熵，
// 在单次租约窗口内碰撞概率可以忽略。
func NewQuotaOwnerID(randomHex func(int) string) string {
	value := ""
	if randomHex != nil {
		value = randomHex(12)
	}
	return "sq_" + value
}

// QuotaKeys 返回三层配额键。
//
// 对应 _keys。**租户为 0 也要给键**：0 是合法的租户值
// （未认证场景），不能因为它就跳过该层。
func QuotaKeys(tenantID int, sessionID string) []string {
	return []string{
		fmt.Sprintf("subq:t:%d", tenantID),
		"subq:s:" + sessionID,
		"subq:g",
	}
}

// QuotaRejection 是一次配额拒绝。
type QuotaRejection struct {
	Layer     string
	Limit     int
	Scope     string
	Error     string
	Retryable bool
}

// Dict 转成对外字典。
func (r QuotaRejection) Dict() map[string]any {
	return map[string]any{
		"status":    "rejected",
		"reason":    "subagent_quota_exceeded",
		"layer":     r.Layer,
		"limit":     r.Limit,
		"error":     r.Error,
		"retryable": r.Retryable,
	}
}

// QuotaScopeOf 返回层对应的可读范围名。
func QuotaScopeOf(layer string) string {
	switch layer {
	case QuotaLayerTenant:
		return "this tenant"
	case QuotaLayerSession:
		return "this conversation"
	case QuotaLayerGlobal:
		return "this deployment"
	default:
		return "the system"
	}
}

// QuotaLimitOf 返回层对应的上限。
func QuotaLimitOf(layer string, tenant, session, global int) int {
	switch layer {
	case QuotaLayerTenant:
		return tenant
	case QuotaLayerSession:
		return session
	case QuotaLayerGlobal:
		return global
	default:
		return 0
	}
}

// BuildQuotaRejection 构造配额拒绝载荷。
//
// 对应 rejection_payload。**三个要点**：
//
//  1. `retryable: false`——立即重试必然被再次拒绝
//  2. 明确的替代方案（「自己做，或者等」）
//  3. 说出是哪一层、上限多少
//
// 第 2 条最重要：只说「超限」会让模型原地重试。
// 告诉它「自己做」才有出路。
func BuildQuotaRejection(layer string, tenant, session, global int) QuotaRejection {
	limit := QuotaLimitOf(layer, tenant, session, global)
	scope := QuotaScopeOf(layer)

	message := fmt.Sprintf(
		"Too many concurrent subagents for %s (limit=%d). "+
			"Do the work yourself instead, or wait for a running subagent to finish "+
			"before delegating again. Retrying immediately will be rejected again.",
		scope, limit)

	return QuotaRejection{
		Layer:     layer,
		Limit:     limit,
		Scope:     scope,
		Error:     message,
		Retryable: false,
	}
}

// DescribeQuota 返回配额配置的一行描述。
func DescribeQuota(tenant, session, global, leaseSeconds int) string {
	fill := func(limit int) string {
		if limit <= 0 {
			return "unlimited"
		}
		return strconv.Itoa(limit)
	}
	return fmt.Sprintf("subagent quota: tenant=%s session=%s global=%s lease=%ds",
		fill(tenant), fill(session), fill(global), leaseSeconds)
}
