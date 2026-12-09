package tools

import (
	"fmt"
	"log/slog"
)

// SandboxToolNames 是需要沙箱配额的工具。对应 SANDBOX_TOOL_NAMES。
//
// 这四个都能执行任意代码或命令——它们是「重资源」使用者，
// 需要按租户限流。
var SandboxToolNames = map[string]struct{}{
	"run_code":         {},
	"execute_python":   {},
	"sandbox_exec":     {}, // 兼容旧名
	"shell_exec":       {},
	"persistent_shell": {},
}

// 配额常量。对应 _SLOT_TTL_SECONDS 与 _slot_key_prefix。
const (
	// SandboxSlotTTLSeconds 是配额键的存活时间（5 分钟）。
	//
	// 5 分钟：比一次典型命令执行长得多。它是兜底——如果释放
	// 失败（进程崩溃），键会自动过期，不会永久占用配额。
	SandboxSlotTTLSeconds = 300
	// SandboxSlotKeyPrefix 是配额键的前缀。
	SandboxSlotKeyPrefix = "sem:sandbox:"
)

// SandboxSlotKey 返回某租户的配额键。
func SandboxSlotKey(tenantID int64) string {
	return fmt.Sprintf("%s%d", SandboxSlotKeyPrefix, tenantID)
}

// SandboxAcquireResult 是获取配额的结果。
type SandboxAcquireResult struct {
	// Acquired 表示是否拿到配额。
	Acquired bool
	// Degraded 表示配额组件故障，按放行处理。
	//
	// **故障时放行**：限流是保护措施，它自己挂了不该让整个
	// 功能不可用。这与「安全边界」的取舍方向相反，是有意的。
	Degraded bool
	// Key 是配额键（用于释放）。
	Key string
	// Reason 说明为什么没拿到。
	Reason string
}

// Dict 转成对外字典。
func (r SandboxAcquireResult) Dict() map[string]any {
	out := map[string]any{
		"acquired": r.Acquired,
		"degraded": r.Degraded,
	}
	if r.Reason != "" {
		out["reason"] = r.Reason
	}
	return out
}

// QuotaBackend 是配额的存储后端。
type QuotaBackend interface {
	// Acquire 尝试占一个名额，返回是否成功。
	Acquire(key string, limit int, ttlSeconds int) (bool, error)
	// Release 归还一个名额。
	Release(key string) error
}

// AcquireSandboxSlot 尝试获取沙箱配额。
//
// 对应 acquire_sandbox_slot。四处判断：
//
//  1. limit <= 0 或 tenant 为 0 → **不限流**（未配置）
//  2. Acquire 成功 → 拿到配额
//  3. Acquire 返回 false → 配额用尽
//  4. **Acquire 报错 → 放行并标记 degraded**
//
// 第 4 条是有意的取舍：限流是保护措施，它自己挂了不该让
// 整个功能不可用。这与安全边界的方向相反——那里故障要拒绝，
// 这里故障要放行。
func AcquireSandboxSlot(tenantID int64, limit int, backend QuotaBackend) SandboxAcquireResult {
	if limit <= 0 || tenantID == 0 {
		return SandboxAcquireResult{
			Acquired: true,
			Reason:   "quota not configured",
		}
	}

	key := SandboxSlotKey(tenantID)

	if backend == nil {
		return SandboxAcquireResult{
			Acquired: true,
			Degraded: true,
			Key:      key,
			Reason:   "quota backend unavailable",
		}
	}

	acquired, err := backend.Acquire(key, limit, SandboxSlotTTLSeconds)
	if err != nil {
		slog.Warn("沙箱配额获取失败，放行执行",
			"tenant", tenantID, "err", err)
		return SandboxAcquireResult{
			Acquired: true,
			Degraded: true,
			Key:      key,
			Reason:   err.Error(),
		}
	}

	if acquired {
		return SandboxAcquireResult{Acquired: true, Key: key}
	}

	return SandboxAcquireResult{
		Acquired: false,
		Key:      key,
		Reason:   fmt.Sprintf("tenant %d reached sandbox concurrency limit %d", tenantID, limit),
	}
}

// LuaSandboxAcquire 是原子获取配额的脚本。
//
// 对应 _ACQUIRE_LUA。**先 INCR 再判断，超限要 DECR 回来**：
// 分成两次请求的话，两个并发的获取会同时看到「还有名额」。
const LuaSandboxAcquire = `
local v = redis.call('INCR', KEYS[1])
if v > tonumber(ARGV[1]) then
  redis.call('DECR', KEYS[1])
  return 0
end
redis.call('EXPIRE', KEYS[1], ARGV[2])
return 1
`

// LuaSandboxRelease 是原子释放配额的脚本。
//
// 对应 _RELEASE_LUA。**不能减到负数**：多释放几次会把配额
// 放大成无限，所以要先检查当前值。
const LuaSandboxRelease = `
local cur = redis.call('GET', KEYS[1])
if not cur then return 0 end
local n = tonumber(cur)
if not n or n <= 0 then return 0 end
redis.call('DECR', KEYS[1])
return 1
`

// SandboxLease 是一次配额持有。
//
// 对应 SandboxLease。**Release 幂等**：重复调用只生效一次，
// 否则会多归还一个名额。
type SandboxLease struct {
	Key      string
	backend  QuotaBackend
	released bool
}

// NewSandboxLease 返回一个租约。
func NewSandboxLease(key string, backend QuotaBackend) *SandboxLease {
	return &SandboxLease{Key: key, backend: backend}
}

// Release 归还配额。
//
// 幂等：重复调用不会多归还。没有 backend 或 key 时什么都不做。
//
// **释放失败只打日志**：TTL 会兜底（键过期后配额自然回收）。
func (l *SandboxLease) Release() {
	if l.released || l.Key == "" || l.backend == nil {
		return
	}
	l.released = true

	if err := l.backend.Release(l.Key); err != nil {
		slog.Warn("沙箱配额释放失败（将由 TTL 兜底）", "key", l.Key, "err", err)
	}
}

// Released 返回是否已释放。
func (l *SandboxLease) Released() bool {
	return l.released
}

// MemoryQuotaBackend 是内存版的配额后端（测试与单机部署用）。
type MemoryQuotaBackend struct {
	counts map[string]int
	// FailAcquire 让 Acquire 返回错误（测试用）。
	FailAcquire bool
	// FailRelease 让 Release 返回错误（测试用）。
	FailRelease bool
}

// NewMemoryQuotaBackend 返回一个内存配额后端。
func NewMemoryQuotaBackend() *MemoryQuotaBackend {
	return &MemoryQuotaBackend{counts: map[string]int{}}
}

// Acquire 实现 QuotaBackend。
func (b *MemoryQuotaBackend) Acquire(key string, limit, ttlSeconds int) (bool, error) {
	if b.FailAcquire {
		return false, fmt.Errorf("配额后端不可用")
	}
	if b.counts[key] >= limit {
		return false, nil
	}
	b.counts[key]++
	return true, nil
}

// Release 实现 QuotaBackend。
func (b *MemoryQuotaBackend) Release(key string) error {
	if b.FailRelease {
		return fmt.Errorf("释放失败")
	}
	if b.counts[key] > 0 {
		b.counts[key]--
	}
	return nil
}

// Count 返回某键的当前计数。
func (b *MemoryQuotaBackend) Count(key string) int {
	return b.counts[key]
}

// IsSandboxTool 判断工具是否需要沙箱配额。
func IsSandboxTool(toolName string) bool {
	_, ok := SandboxToolNames[toolName]
	return ok
}
