package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// DefaultReserveTTL 是预扣记录的存活时间。对应 budget_reserve.py 的 ttl_seconds=86400。
//
// 24 小时：进程崩在 reserve 与 commit 之间时，reserved 字段会被永久占住，
// 该租户在当月剩余时间里都会显得"预算不够"。TTL 让这个泄漏自动回收。
const DefaultReserveTTL = 24 * time.Hour

// reserveScript 原子地预扣。
//
// 对应 _RESERVE_LUA。返回 {status, 当前占用}：
//   - {"unlimited", 0}：没配 limit，不预扣
//   - {"denied", used+reserved}：加上预估后超出
//   - {"reserved", used+reserved+est}：预扣成功
//
// 全部在 Redis 侧完成：读 used/reserved、判断、写入三步之间不能有间隙，
// 否则并发请求会各自看到"还有空间"而一起通过。
const reserveScript = `
local limit = tonumber(redis.call('HGET', KEYS[1], 'limit') or '0')
if limit <= 0 then
    return {'unlimited', 0}
end
local used = tonumber(redis.call('HGET', KEYS[1], 'used') or '0')
local reserved = tonumber(redis.call('HGET', KEYS[1], 'reserved') or '0')
local est = tonumber(ARGV[2])
if used + reserved + est > limit then
    return {'denied', used + reserved}
end
redis.call('HINCRBY', KEYS[1], 'reserved', est)
redis.call('HSET', KEYS[1], 'res:' .. ARGV[1], est)
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return {'reserved', used + reserved + est}
`

// settleScript 原子地结算一次预扣。
//
// 对应 _SETTLE_LUA。两件事：
//  1. 从 reserved 里减掉这条记录的预扣量，删掉记录
//  2. 把实际用量加到 used
//
// 第 1 步有 `left < 0 then left = 0` 保护：如果同一条记录被结算两次
// （重试、进程重启），第二次减出负数会把 reserved 变成负值，
// 等于凭空给这个租户放宽额度。
const settleScript = `
local est = tonumber(redis.call('HGET', KEYS[1], 'res:' .. ARGV[1]) or '0')
if est >= 0 then
    redis.call('HDEL', KEYS[1], 'res:' .. ARGV[1])
    local reserved = tonumber(redis.call('HGET', KEYS[1], 'reserved') or '0')
    local left = reserved - est
    if left < 0 then left = 0 end
    redis.call('HSET', KEYS[1], 'reserved', left)
end
local actual = tonumber(ARGV[2])
if actual > 0 then
    redis.call('HINCRBY', KEYS[1], 'used', actual)
end
return 1
`

// Reservation 是一次预扣的凭据。
//
// 对应 budget_reserve.py:41 的 Reservation。Unlimited 表示根本没有预扣
// （未配预算或预估为 0），此时 commit 走普通的 deduct。
type Reservation struct {
	TenantID  int64
	Estimated int
	Token     string
	Unlimited bool
}

func (r Reservation) String() string {
	return fmt.Sprintf("Reservation(tenant=%d, est=%d, unlimited=%v)",
		r.TenantID, r.Estimated, r.Unlimited)
}

// ReserveBudget 预扣估算用量。
//
// 对应 reserve。返回 (nil, nil) 表示预算不足——
// 这不是错误，是正常的业务拒绝，所以不返回 error。
func ReserveBudget(ctx context.Context, budget *TokenBudget, tenantID int64, estimatedTokens int, ttl time.Duration) (*Reservation, error) {
	if budget == nil {
		return nil, errors.New("gateway: budget 不可用")
	}
	if tenantID == 0 || estimatedTokens <= 0 {
		// 未指定租户或预估为 0：不做预扣，但仍返回凭据让调用方统一处理。
		return &Reservation{TenantID: tenantID, Unlimited: true}, nil
	}
	if budget.rdb == nil {
		return &Reservation{TenantID: tenantID, Unlimited: true}, nil
	}
	if ttl <= 0 {
		ttl = DefaultReserveTTL
	}

	token, err := randomToken()
	if err != nil {
		return nil, fmt.Errorf("gateway: 生成预扣凭据: %w", err)
	}

	raw, err := budget.rdb.Eval(ctx, reserveScript,
		[]string{BudgetKey(budget.Keys, tenantID, time.Now())},
		token, estimatedTokens, int(ttl.Milliseconds())).Result()
	if err != nil {
		return nil, fmt.Errorf("gateway: 预算预扣: %w", err)
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 1 {
		return nil, fmt.Errorf("gateway: 预算预扣返回格式异常：%T", raw)
	}
	status := toStringOr(values[0])

	switch status {
	case "denied":
		return nil, nil
	case "unlimited":
		return &Reservation{TenantID: tenantID, Unlimited: true}, nil
	default:
		return &Reservation{
			TenantID:  tenantID,
			Estimated: estimatedTokens,
			Token:     token,
		}, nil
	}
}

// ReleaseBudget 取消一次预扣（不产生实际用量）。
//
// 对应 release。请求失败或最终没有消耗时调用。
func ReleaseBudget(ctx context.Context, budget *TokenBudget, reservation *Reservation) error {
	if budget == nil || reservation == nil || reservation.Unlimited || reservation.Token == "" {
		return nil
	}
	if budget.rdb == nil {
		return nil
	}
	_, err := budget.rdb.Eval(ctx, settleScript,
		[]string{BudgetKey(budget.Keys, reservation.TenantID, time.Now())},
		reservation.Token, 0).Result()
	if err != nil {
		return fmt.Errorf("gateway: 释放预扣: %w", err)
	}
	return nil
}

// CommitBudget 结算一次预扣，把实际用量计入已用。
//
// 对应 commit。两条路径：
//   - 无预扣（Unlimited）→ 直接扣减
//   - 有预扣 → 结算 Lua（同时释放预扣并累加实际）
func CommitBudget(ctx context.Context, budget *TokenBudget, reservation *Reservation, actualTokens int) error {
	if budget == nil || reservation == nil {
		return nil
	}
	if actualTokens < 0 {
		actualTokens = 0
	}

	if reservation.Unlimited || reservation.Token == "" {
		if actualTokens > 0 {
			if _, err := budget.Deduct(ctx, reservation.TenantID, actualTokens); err != nil {
				return fmt.Errorf("gateway: 结算预算: %w", err)
			}
		}
		return nil
	}
	if budget.rdb == nil {
		return nil
	}

	_, err := budget.rdb.Eval(ctx, settleScript,
		[]string{BudgetKey(budget.Keys, reservation.TenantID, time.Now())},
		reservation.Token, actualTokens).Result()
	if err != nil {
		return fmt.Errorf("gateway: 结算预扣: %w", err)
	}
	return nil
}

// ReservedTotal 返回当前已预扣的总量。
//
// 对应 reserved_total。用于诊断「为什么预算看起来够但请求被拒」——
// 答案通常是有一批预扣还没结算。
func ReservedTotal(ctx context.Context, budget *TokenBudget, tenantID int64) int64 {
	if budget == nil || budget.rdb == nil || tenantID == 0 {
		return 0
	}
	raw, err := budget.rdb.Eval(ctx, "return redis.call('HGET', KEYS[1], 'reserved')",
		[]string{BudgetKey(budget.Keys, tenantID, time.Now())}).Result()
	if err != nil || raw == nil {
		return 0
	}
	value, _ := toInt64(raw)
	return value
}

// randomToken 生成 16 字节的十六进制凭据。
//
// 用 crypto/rand 而不是 math/rand：凭据写进 Redis 的字段名，
// 可预测的话别的租户能猜到并抢先结算掉。
func randomToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
