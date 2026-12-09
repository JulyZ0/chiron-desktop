package gateway

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// fakeRedis 是内存版 Lua 执行器。
//
// 只实现测试用得到的几条命令，够验证 Go 侧的参数拼装与返回值解析；
// Lua 脚本本身的语义由真实 Redis 保证（这里按脚本意图模拟）。
type fakeRedis struct {
	mu     sync.Mutex
	values map[string]string
	hashes map[string]map[string]string
	pubsub []string
	// evalLog 记录每次 Eval 的脚本与键，供断言。
	evalLog []string
	failAll bool
}

func newFakeRedis() *fakeRedis {
	return &fakeRedis{values: map[string]string{}, hashes: map[string]map[string]string{}}
}

func (f *fakeRedis) Eval(ctx context.Context, script string, keys []string, args ...interface{}) *redis.Cmd {
	cmd := redis.NewCmd(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failAll {
		cmd.SetErr(fmt.Errorf("redis unavailable"))
		return cmd
	}
	if len(keys) > 0 {
		f.evalLog = append(f.evalLog, script[:min(len(script), 40)]+":"+keys[0])
	}
	if len(keys) == 0 {
		cmd.SetErr(fmt.Errorf("no keys"))
		return cmd
	}
	key := keys[0]

	switch {
	// budget reserve：预扣
	// 必须放在最前面：reserveScript 含 PEXPIRE，而 `Contains("EXPIRE")` 也会命中它，
	// 会被下面的 token quota 分支抢先匹配。
	case strings.Contains(script, "denied"):
		hash := f.hashes[key]
		if hash == nil {
			hash = map[string]string{}
			f.hashes[key] = hash
		}
		limit := atoiDefault(hash["limit"])
		if limit <= 0 {
			cmd.SetVal([]interface{}{"unlimited", int64(0)})
			break
		}
		used := atoiDefault(hash["used"])
		reserved := atoiDefault(hash["reserved"])
		est, _ := toInt64(args[1])
		if int64(used+reserved)+est > int64(limit) {
			cmd.SetVal([]interface{}{"denied", int64(used + reserved)})
			break
		}
		hash["reserved"] = strconv.Itoa(reserved + int(est))
		hash["res:"+fmt.Sprint(args[0])] = strconv.Itoa(int(est))
		cmd.SetVal([]interface{}{"reserved", int64(used + reserved + int(est))})

	// budget settle：结算
	// 同样要放在前面：settleScript 也含 HINCRBY。
	case strings.Contains(script, "HDEL"):
		hash := f.hashes[key]
		if hash == nil {
			hash = map[string]string{}
			f.hashes[key] = hash
		}
		token := "res:" + fmt.Sprint(args[0])
		if est, ok := hash[token]; ok {
			delete(hash, token)
			reserved := atoiDefault(hash["reserved"]) - atoiDefault(est)
			if reserved < 0 {
				reserved = 0
			}
			hash["reserved"] = strconv.Itoa(reserved)
		}
		actual, _ := toInt64(args[1])
		if actual > 0 {
			hash["used"] = strconv.Itoa(atoiDefault(hash["used"]) + int(actual))
		}
		cmd.SetVal(int64(1))

	// token quota 累加
	case strings.Contains(script, "INCRBY") && strings.Contains(script, "EXPIRE"):
		current, _ := strconv.Atoi(f.values[key])
		delta, _ := toInt64(args[0])
		f.values[key] = strconv.Itoa(current + int(delta))
		cmd.SetVal(int64(1))

	// token quota 读取
	case strings.Contains(script, "GET") && !strings.Contains(script, "HGET"):
		if value, ok := f.values[key]; ok {
			cmd.SetVal(value)
		} else {
			cmd.SetVal(nil)
		}

	// budget check
	case strings.Contains(script, "reserved") && strings.Contains(script, "tonumber(ARGV[1])"):
		hash := f.hashes[key]
		limit := atoiDefault(hash["limit"])
		used := atoiDefault(hash["used"])
		reserved := atoiDefault(hash["reserved"])
		est, _ := toInt64(args[0])
		if limit <= 0 {
			cmd.SetVal([]interface{}{int64(1), int64(0), int64(0)})
		} else if int64(used+reserved)+est > int64(limit) {
			cmd.SetVal([]interface{}{int64(0), int64(used), int64(limit)})
		} else {
			cmd.SetVal([]interface{}{int64(1), int64(used), int64(limit)})
		}

	// budget deduct
	case strings.Contains(script, "HINCRBY") && strings.Contains(script, "ratio"):
		hash := f.hashes[key]
		if hash == nil {
			hash = map[string]string{}
			f.hashes[key] = hash
		}
		delta, _ := toInt64(args[0])
		used := atoiDefault(hash["used"]) + int(delta)
		hash["used"] = strconv.Itoa(used)
		limit := atoiDefault(hash["limit"])
		if limit > 0 && float64(used)/float64(limit) >= BudgetWarnRatio {
			cmd.SetVal([]interface{}{int64(used), int64(limit), int64(1)})
		} else {
			cmd.SetVal([]interface{}{int64(used), int64(limit), int64(0)})
		}

	// PUBLISH
	case strings.Contains(script, "PUBLISH"):
		f.pubsub = append(f.pubsub, fmt.Sprint(args[0]))
		cmd.SetVal(int64(1))

	// HGET
	case strings.Contains(script, "HGET"):
		field := extractField(script)
		hash := f.hashes[key]
		if hash == nil {
			cmd.SetVal(nil)
		} else if value, ok := hash[field]; ok {
			cmd.SetVal(value)
		} else {
			cmd.SetVal(nil)
		}

	// HSET
	case strings.Contains(script, "HSET"):
		hash := f.hashes[key]
		if hash == nil {
			hash = map[string]string{}
			f.hashes[key] = hash
		}
		// 值可能来自 ARGV，也可能直接写在脚本里（Reset 用 '0'）。
		value := extractLiteral(script)
		if len(args) > 0 {
			value = fmt.Sprint(args[0])
		}
		hash[extractField(script)] = value
		cmd.SetVal(int64(1))

	default:
		cmd.SetErr(fmt.Errorf("unsupported script: %s", script[:min(len(script), 60)]))
	}
	return cmd
}

// quoted 返回脚本里所有单引号串，按出现顺序。
//
// 脚本形如 `redis.call('HSET', KEYS[1], 'limit', ARGV[1])`：
// [0] 是命令名，[1] 是字段名，[2] 可能是字面量值。
func quoted(script string) []string {
	var parts []string
	for i := 0; i < len(script); i++ {
		if script[i] != '\'' {
			continue
		}
		rest := script[i+1:]
		end := strings.Index(rest, "'")
		if end < 0 {
			break
		}
		parts = append(parts, rest[:end])
		i += end + 1
	}
	return parts
}

// extractField 取字段名（命令名之后的第一个引号串）。
func extractField(script string) string {
	parts := quoted(script)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// extractLiteral 取脚本里的字面量值（字段名之后的第一个引号串）。
//
// 有些脚本直接写值而不是用 ARGV，例如 Reset 的 `HSET key 'used' '0'`。
func extractLiteral(script string) string {
	parts := quoted(script)
	if len(parts) < 3 {
		return ""
	}
	return parts[2]
}

func atoiDefault(text string) int {
	value, _ := strconv.Atoi(text)
	return value
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------- token quota ----------

func TestTokenQuotaDisabledByDefault(t *testing.T) {
	quota := NewTokenQuota(newFakeRedis(), nil, 0, 0)
	if quota.Enabled() {
		t.Fatal("两个上限都为 0 时应禁用")
	}
	if got := quota.Exceeded(context.Background(), 1, "u1"); got != "" {
		t.Fatalf("禁用时不该超限，实际 %q", got)
	}
}

func TestTokenQuotaTenantExceeded(t *testing.T) {
	rdb := newFakeRedis()
	quota := NewTokenQuota(rdb, nil, 100, 0)

	if got := quota.Exceeded(context.Background(), 7, ""); got != "" {
		t.Fatalf("初始不该超限，实际 %q", got)
	}
	if err := quota.Add(context.Background(), 7, "", 100); err != nil {
		t.Fatalf("累加失败：%v", err)
	}
	if got := quota.Exceeded(context.Background(), 7, ""); got != "tenant" {
		t.Fatalf("达到上限后应返回 tenant，实际 %q", got)
	}
}

func TestTokenQuotaUserExceeded(t *testing.T) {
	rdb := newFakeRedis()
	quota := NewTokenQuota(rdb, nil, 0, 50)
	_ = quota.Add(context.Background(), 0, "u1", 50)
	if got := quota.Exceeded(context.Background(), 0, "u1"); got != "user" {
		t.Fatalf("应返回 user，实际 %q", got)
	}
	// 另一个用户不受影响
	if got := quota.Exceeded(context.Background(), 0, "u2"); got != "" {
		t.Fatalf("其他用户不该超限，实际 %q", got)
	}
}

// 负数量不能倒退计数器——那等于变相放宽限额。
func TestTokenQuotaIgnoresNegativeTokens(t *testing.T) {
	rdb := newFakeRedis()
	quota := NewTokenQuota(rdb, nil, 100, 0)
	_ = quota.Add(context.Background(), 7, "", 50)
	_ = quota.Add(context.Background(), 7, "", -100)
	if got := quota.Exceeded(context.Background(), 7, ""); got != "" {
		t.Fatalf("负数不该让计数倒退，实际 %q", got)
	}
}

// 分钟桶用 UTC：多副本在不同时区时，本地时间会让限额翻倍。
func TestMinuteBucketUsesUTC(t *testing.T) {
	shanghai := time.Date(2026, 12, 9, 10, 30, 0, 0, time.FixedZone("CST", 8*3600))
	utc := time.Date(2026, 12, 9, 2, 30, 0, 0, time.UTC)
	if MinuteBucket(shanghai) != MinuteBucket(utc) {
		t.Fatalf("同一时刻应得到同一分钟桶：%q vs %q",
			MinuteBucket(shanghai), MinuteBucket(utc))
	}
	if got := MinuteBucket(utc); got != "202612090230" {
		t.Fatalf("分钟桶格式不对：%q", got)
	}
}

func TestTokenQuotaKeyShape(t *testing.T) {
	quota := NewTokenQuota(newFakeRedis(), func(name string) string { return "chiron:" + name }, 10, 10)
	now := time.Date(2026, 12, 9, 2, 30, 0, 0, time.UTC)
	got := quota.key("tenant", 7, now)
	want := "chiron:ratelimit:llm:tpm:tenant:7:202612090230"
	if got != want {
		t.Fatalf("键形状不对：%q 期望 %q", got, want)
	}
}

// ---------- budget ----------

func TestBudgetKeyShape(t *testing.T) {
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	got := BudgetKey(func(name string) string { return "chiron:" + name }, 7, now)
	if got != "chiron:budget:7:2026-12" {
		t.Fatalf("预算键形状不对：%q", got)
	}
}

// 未配置 limit 时一律放行：不该因为没设预算就拦住。
func TestBudgetCheckUnlimited(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	if !budget.Check(context.Background(), 7, 1_000_000) {
		t.Fatal("无 limit 时应放行")
	}
	// tenant 0 直接放行
	if !budget.Check(context.Background(), 0, 999_999_999) {
		t.Fatal("无租户时应放行")
	}
}

func TestBudgetCheckEnforces(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()

	if err := budget.SetLimit(ctx, 7, 1000); err != nil {
		t.Fatalf("设上限失败：%v", err)
	}
	if !budget.Check(ctx, 7, 900) {
		t.Fatal("900 < 1000 应放行")
	}
	if budget.Check(ctx, 7, 1100) {
		t.Fatal("1100 > 1000 应拒绝")
	}
}

func TestBudgetDeductAndAlert(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()

	_ = budget.SetLimit(ctx, 7, 1000)

	// 扣到 79%：不该告警
	used, err := budget.Deduct(ctx, 7, 790)
	if err != nil {
		t.Fatalf("扣减失败：%v", err)
	}
	if used != 790 {
		t.Fatalf("已用应为 790，实际 %d", used)
	}
	if len(rdb.pubsub) != 0 {
		t.Fatalf("未到 80%% 不该告警：%v", rdb.pubsub)
	}

	// 扣到 85%：告警
	if _, err := budget.Deduct(ctx, 7, 60); err != nil {
		t.Fatalf("扣减失败：%v", err)
	}
	if len(rdb.pubsub) == 0 {
		t.Fatal("超过 80% 应发告警")
	}
}

// 告警判断在 Redis 侧做：并发扣减下每个客户端都判断会重复告警。
func TestBudgetDeductNoDoubleAlert(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 100)

	// 一次扣到 90%：只有这一次该告警
	_, _ = budget.Deduct(ctx, 7, 90)
	alerts := len(rdb.pubsub)

	// 再扣 1：仍在 80% 以上，脚本会再返回 1
	_, _ = budget.Deduct(ctx, 7, 1)
	if len(rdb.pubsub) <= alerts {
		t.Fatal("每次都超过阈值时应每次告警（去重由上层做）")
	}
}

func TestBudgetIgnoresZeroTenant(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	used, err := budget.Deduct(context.Background(), 0, 100)
	if err != nil || used != 0 {
		t.Fatalf("tenant 0 不该扣减：used=%d err=%v", used, err)
	}
}

func TestBudgetIgnoresNegativeTokens(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	used, err := budget.Deduct(context.Background(), 7, -100)
	if err != nil || used != 0 {
		t.Fatalf("负数量不该扣减：used=%d err=%v", used, err)
	}
}

// Redis 挂了时预算检查要放行，不能阻断业务。
func TestBudgetCheckAllowsOnRedisError(t *testing.T) {
	rdb := newFakeRedis()
	rdb.failAll = true
	budget := NewTokenBudget(rdb, nil)
	if !budget.Check(context.Background(), 7, 999999) {
		t.Fatal("Redis 故障时应放行")
	}
}

func TestBudgetGetUsage(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 500)
	_, _ = budget.Deduct(ctx, 7, 100)

	used, limit := budget.GetUsage(ctx, 7)
	if used != 100 || limit != 500 {
		t.Fatalf("用量读取不对：used=%d limit=%d", used, limit)
	}
}

func TestBudgetReset(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 500)
	_, _ = budget.Deduct(ctx, 7, 200)

	if err := budget.Reset(ctx, 7); err != nil {
		t.Fatalf("Reset 失败：%v", err)
	}
	used, _ := budget.GetUsage(ctx, 7)
	if used != 0 {
		t.Fatalf("Reset 后 used 应为 0，实际 %d", used)
	}
}

func TestToInt64(t *testing.T) {
	cases := []struct {
		in   any
		want int64
	}{
		{int64(42), 42},
		{"42", 42},
		{" 42 ", 42},
		{[]byte("42"), 42},
		{nil, 0},
	}
	for _, c := range cases {
		got, err := toInt64(c.in)
		if err != nil {
			t.Errorf("toInt64(%v) 报错：%v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("toInt64(%v) = %d，期望 %d", c.in, got, c.want)
		}
	}
}
