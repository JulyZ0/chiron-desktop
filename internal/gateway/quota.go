package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// LuaEvaler 是执行 Lua 脚本所需的最小接口。
//
// db.AtomicRedis 天然满足。用 Lua 而不是逐个命令，是因为这些操作都必须原子：
//   - token 配额：INCRBY 后单独 EXPIRE，若中间进程崩溃，那个 key 就永不过期，
//     该用户在这一分钟之外也被永久限额
//   - 预算扣减：HINCRBY 后单独 HGET 再判断是否告警，并发下会重复告警或漏告警
type LuaEvaler interface {
	Eval(ctx context.Context, script string, keys []string, args ...interface{}) *redis.Cmd
}

// KeyPrefixer 把逻辑名转成 Redis 键。对应 redis_keys.py 的 rkey。
//
// Python 侧是 settings.redis_key_prefix + name；Go 用函数注入，避免依赖配置层。
type KeyPrefixer func(name string) string

// DefaultKeyPrefix 是最简前缀实现（空串）。
func DefaultKeyPrefix(name string) string { return name }

// ---------- token_quota ----------

// TokenQuotaKeyPrefix 是 TPM 键的逻辑前缀。对应 token_quota.py:9。
const TokenQuotaKeyPrefix = "ratelimit:llm:tpm"

// TokenQuotaTTL 是 TPM 计数键的存活时间。对应 token_quota.py:10。
//
// 120 秒：分钟键只需要活过它自己的那一分钟，设太长会让 Redis 堆积大量过期键。
const TokenQuotaTTL = 120 * time.Second

// tokenQuotaAddScript 原子地累加并续期。
//
// 源实现是两次调用（incrby 再 expire）。这里做成一次：
// 中途崩溃不会留下永不过期的计数器。
const tokenQuotaAddScript = `
redis.call('INCRBY', KEYS[1], ARGV[1])
redis.call('EXPIRE', KEYS[1], ARGV[2])
return 1
`

// TokenQuota 是每分钟 token 限额（TPM）。
//
// 对应 token_quota.py:14 的 TokenQuota。两个维度：
//   - tenant：整个租户的分钟上限
//   - user：单个用户的上限
//
// 两个都设为 0 时 `Enabled()` 为 false，所有检查直接通过——单机部署通常不配这个。
type TokenQuota struct {
	TenantTPM int
	UserTPM   int
	Prefix    string
	Keys      KeyPrefixer

	rdb LuaEvaler
}

// NewTokenQuota 返回限额器。tenantTPM / userTPM 为 0 表示不限制该维度。
func NewTokenQuota(rdb LuaEvaler, keys KeyPrefixer, tenantTPM, userTPM int) *TokenQuota {
	if keys == nil {
		keys = DefaultKeyPrefix
	}
	if tenantTPM < 0 {
		tenantTPM = 0
	}
	if userTPM < 0 {
		userTPM = 0
	}
	return &TokenQuota{
		TenantTPM: tenantTPM,
		UserTPM:   userTPM,
		Prefix:    TokenQuotaKeyPrefix,
		Keys:      keys,
		rdb:       rdb,
	}
}

// Enabled 表示是否配置了任何限额。
func (q *TokenQuota) Enabled() bool {
	return q.TenantTPM > 0 || q.UserTPM > 0
}

// MinuteBucket 返回当前 UTC 分钟桶（YYYYMMDDHHMM）。
//
// 用 UTC 而不是本地时间：多副本部署在不同时区时，本地分钟桶会让限额翻倍。
func MinuteBucket(now time.Time) string {
	return now.UTC().Format("200601021504")
}

func (q *TokenQuota) key(scope string, key any, now time.Time) string {
	return q.Keys(fmt.Sprintf("%s:%s:%v:%s", q.Prefix, scope, key, MinuteBucket(now)))
}

func (q *TokenQuota) used(ctx context.Context, scope string, key any, now time.Time) int {
	raw, err := q.rdb.Eval(ctx, "return redis.call('GET', KEYS[1])", []string{q.key(scope, key, now)}).Result()
	if err != nil || raw == nil {
		return 0
	}
	switch typed := raw.(type) {
	case string:
		parsed, convErr := strconv.Atoi(typed)
		if convErr != nil {
			return 0
		}
		return parsed
	case int64:
		return int(typed)
	default:
		return 0
	}
}

// Exceeded 检查是否超出限额，返回超出的维度（"tenant" / "user" / 空串）。
//
// 对应 token_quota.py:43。先查 tenant 再查 user：租户级超限时不必再查用户级。
func (q *TokenQuota) Exceeded(ctx context.Context, tenantID int64, userID string) string {
	if !q.Enabled() || q.rdb == nil {
		return ""
	}
	now := time.Now()
	if q.TenantTPM > 0 && tenantID != 0 {
		if q.used(ctx, "tenant", tenantID, now) >= q.TenantTPM {
			return "tenant"
		}
	}
	if q.UserTPM > 0 && userID != "" {
		if q.used(ctx, "user", userID, now) >= q.UserTPM {
			return "user"
		}
	}
	return ""
}

// Add 累加用量。
//
// 对应 token_quota.py:56 的 add。tokens <= 0 时不做事：
// 负数量会让计数器倒退，等于变相放宽限额。
func (q *TokenQuota) Add(ctx context.Context, tenantID int64, userID string, tokens int) error {
	if tokens <= 0 || !q.Enabled() || q.rdb == nil {
		return nil
	}

	now := time.Now()
	var firstErr error
	bump := func(scope string, key any) {
		err := q.rdb.Eval(ctx, tokenQuotaAddScript, []string{q.key(scope, key, now)},
			tokens, int(TokenQuotaTTL.Seconds())).Err()
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if q.TenantTPM > 0 && tenantID != 0 {
		bump("tenant", tenantID)
	}
	if q.UserTPM > 0 && userID != "" {
		bump("user", userID)
	}
	return firstErr
}

// ---------- budget ----------

// BudgetWarnRatio 是触发预算告警的比例。对应 budget.py:25 的 BUDGET_WARN_RATIO。
const BudgetWarnRatio = 0.8

// BudgetAlertChannel 是预算告警的发布频道。对应 budget.py:59。
const BudgetAlertChannel = "budget:alerts"

// budgetCheckScript 原子地判断预算是否够用。
//
// 返回 {allowed(0/1), used, limit}。全部在 Redis 侧算完，
// 避免「先读再判断」的竞态——并发扣减下那种写法会超发。
const budgetCheckScript = `
local limit = tonumber(redis.call('HGET', KEYS[1], 'limit') or '0')
if limit <= 0 then
  return {1, 0, 0}
end
local used = tonumber(redis.call('HGET', KEYS[1], 'used') or '0')
local reserved = tonumber(redis.call('HGET', KEYS[1], 'reserved') or '0')
local est = tonumber(ARGV[1])
if used + reserved + est > limit then
  return {0, used, limit}
end
return {1, used, limit}
`

// budgetDeductScript 原子地扣减并在超阈值时返回告警标志。
//
// 返回 {newUsed, limit, shouldAlert(0/1)}。告警判断也在 Redis 侧做：
// 否则并发扣减时每个客户端都会看到超阈值，重复发告警。
const budgetDeductScript = `
local newUsed = redis.call('HINCRBY', KEYS[1], 'used', ARGV[1])
local limit = tonumber(redis.call('HGET', KEYS[1], 'limit') or '0')
if limit <= 0 then
  return {newUsed, 0, 0}
end
local ratio = tonumber(ARGV[2])
if newUsed / limit >= ratio then
  return {newUsed, limit, 1}
end
return {newUsed, limit, 0}
`

// TokenBudget 是按租户、按月计算的 token 预算。
//
// 对应 budget.py:29 的 TokenBudget。Redis hash 存三个字段：
//   - limit：月度上限，0 或缺失表示不限制
//   - used：已用
//   - reserved：已预留（预扣但未结算，见 BudgetReserve）
type TokenBudget struct {
	Keys KeyPrefixer

	rdb LuaEvaler
}

// NewTokenBudget 返回预算器。
func NewTokenBudget(rdb LuaEvaler, keys KeyPrefixer) *TokenBudget {
	if keys == nil {
		keys = DefaultKeyPrefix
	}
	return &TokenBudget{Keys: keys, rdb: rdb}
}

// BudgetKey 返回某租户当月的预算键。对应 budget.py:31 的 _key。
//
// 按月分键：月度重置不需要清理动作，旧键自然过期即可。
func BudgetKey(keys KeyPrefixer, tenantID int64, now time.Time) string {
	if keys == nil {
		keys = DefaultKeyPrefix
	}
	return keys(fmt.Sprintf("budget:%d:%s", tenantID, now.Format("2006-01")))
}

// Check 判断预算是否够用。
//
// 对应 budget.py:34。tenantID 为 0 或没有 limit 时一律放行——
// 未配置预算的租户不该被拦。
func (b *TokenBudget) Check(ctx context.Context, tenantID int64, estimatedTokens int) bool {
	if tenantID == 0 || b.rdb == nil {
		return true
	}
	raw, err := b.rdb.Eval(ctx, budgetCheckScript,
		[]string{BudgetKey(b.Keys, tenantID, time.Now())}, estimatedTokens).Result()
	if err != nil {
		// Redis 不可用时放行：预算检查失败不该阻断业务。
		slog.Warn("budget check failed, allowing", "tenant", tenantID, "err", err)
		return true
	}
	values, ok := raw.([]interface{})
	if !ok || len(values) < 1 {
		return true
	}
	allowed, convErr := toInt64(values[0])
	if convErr != nil {
		return true
	}
	return allowed == 1
}

// Deduct 扣减用量，超过 80% 时发告警。
//
// 对应 budget.py:48。返回扣减后的已用量。
func (b *TokenBudget) Deduct(ctx context.Context, tenantID int64, actualTokens int) (int64, error) {
	if tenantID == 0 || actualTokens <= 0 || b.rdb == nil {
		return 0, nil
	}

	key := BudgetKey(b.Keys, tenantID, time.Now())
	raw, err := b.rdb.Eval(ctx, budgetDeductScript, []string{key},
		actualTokens, BudgetWarnRatio).Result()
	if err != nil {
		return 0, fmt.Errorf("gateway: 预算扣减: %w", err)
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 3 {
		return 0, nil
	}
	newUsed, _ := toInt64(values[0])
	limit, _ := toInt64(values[1])
	alert, _ := toInt64(values[2])

	if alert == 1 {
		payload, _ := json.Marshal(map[string]any{
			"tenant_id": tenantID,
			"used":      newUsed,
			"limit":     limit,
		})
		// 告警发布失败不影响扣减结果：账已经记上了。
		if pubErr := b.publish(ctx, payload); pubErr != nil {
			slog.Warn("budget alert publish failed", "tenant", tenantID, "err", pubErr)
		}
		slog.Warn("budget alert", "tenant", tenantID, "used", newUsed, "limit", limit,
			"percent", float64(newUsed)/float64(limit)*100)
	}
	return newUsed, nil
}

// publish 用 Eval 包一层 PUBLISH，避免让接口再多一个方法。
func (b *TokenBudget) publish(ctx context.Context, payload []byte) error {
	channel := BudgetAlertChannel
	if b.Keys != nil {
		channel = b.Keys(BudgetAlertChannel)
	}
	return b.rdb.Eval(ctx, "return redis.call('PUBLISH', KEYS[1], ARGV[1])",
		[]string{channel}, string(payload)).Err()
}

// GetUsage 返回 (used, limit)。对应 budget.py:72。
func (b *TokenBudget) GetUsage(ctx context.Context, tenantID int64) (used, limit int64) {
	if tenantID == 0 || b.rdb == nil {
		return 0, 0
	}
	key := BudgetKey(b.Keys, tenantID, time.Now())

	if raw, err := b.rdb.Eval(ctx, "return redis.call('HGET', KEYS[1], 'used')", []string{key}).Result(); err == nil {
		used, _ = toInt64(raw)
	}
	if raw, err := b.rdb.Eval(ctx, "return redis.call('HGET', KEYS[1], 'limit')", []string{key}).Result(); err == nil {
		limit, _ = toInt64(raw)
	}
	return used, limit
}

// SetLimit 设置月度上限。对应 budget.py:80。
func (b *TokenBudget) SetLimit(ctx context.Context, tenantID, limit int64) error {
	if b.rdb == nil {
		return fmt.Errorf("gateway: Redis 不可用")
	}
	key := BudgetKey(b.Keys, tenantID, time.Now())
	return b.rdb.Eval(ctx, "redis.call('HSET', KEYS[1], 'limit', ARGV[1]) return 1",
		[]string{key}, limit).Err()
}

// Reset 把已用量清零（不动 limit）。对应 budget.py:85。
func (b *TokenBudget) Reset(ctx context.Context, tenantID int64) error {
	if b.rdb == nil {
		return fmt.Errorf("gateway: Redis 不可用")
	}
	key := BudgetKey(b.Keys, tenantID, time.Now())
	return b.rdb.Eval(ctx, "redis.call('HSET', KEYS[1], 'used', '0') return 1",
		[]string{key}).Err()
}

// toInt64 把 Redis 返回值转成 int64。
func toInt64(raw any) (int64, error) {
	switch typed := raw.(type) {
	case int64:
		return typed, nil
	case int:
		// Eval 的参数与部分返回值是 int（Go 的默认整数类型），必须处理。
		return int64(typed), nil
	case int32:
		return int64(typed), nil
	case float64:
		return int64(typed), nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
	case nil:
		return 0, nil
	case []byte:
		return strconv.ParseInt(strings.TrimSpace(string(typed)), 10, 64)
	default:
		return 0, fmt.Errorf("gateway: 无法转成整数：%T", raw)
	}
}
