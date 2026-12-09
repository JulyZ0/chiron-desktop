package subagent

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// 子 Agent 挂起的常量。对应 subagent/suspension.py:11-17。
const (
	// DefaultSuspendWaitSeconds 是挂起等待的默认时长。
	DefaultSuspendWaitSeconds = 900.0
	// MinSuspendWaitSeconds 是挂起等待的下限。
	//
	// **60 秒**：短于这个值的等待会让「挂起」退化成忙等——
	// 委派方还没处理完就超时，然后立刻重试。
	MinSuspendWaitSeconds = 60.0
	// MaxSuspendWaitSeconds 是挂起等待的上限。
	//
	// **3600 秒**：一小时后用户可能已经去干别的了，继续占着
	// 委派槽位没有意义。
	MaxSuspendWaitSeconds = 3600.0
	// MaxSuspendRounds 是最大挂起轮次。
	MaxSuspendRounds = 3
	// DefaultPollSeconds 是轮询间隔的默认值。
	DefaultPollSeconds = 1.0
	// MinPollSeconds 是轮询间隔的下限。
	//
	// **0.01**：防忙等。
	MinPollSeconds = 0.01
	// MaxPollSeconds 是轮询间隔的上限。
	//
	// **5.0**：防止一次长睡错过整个等待窗口。
	MaxPollSeconds = 5.0
	// SuspendStatusExpired 是过期状态。
	SuspendStatusExpired = "expired"
	// SuspendStatusAnswered 是已回答状态。
	SuspendStatusAnswered = "answered"
	// SuspendWaitEnv 是等待时长的环境变量。
	SuspendWaitEnv = "SUBAGENT_SUSPEND_WAIT_SECONDS"
	// SuspendRunTokenChars 是 run token 的字符数。
	SuspendRunTokenChars = 32
)

// SuspendTerminalStatuses 是运行行的终态。
//
// 已处于这些状态的行不该被改写——上层已经给出了明确结论，
// 覆盖它会让审计记录自相矛盾。
var SuspendTerminalStatuses = []string{
	"completed", "failed", "cancelled", SuspendStatusExpired, "abandoned",
}

// ClarifySuspendWaitSeconds 把一个值规整成合法的等待时长。
//
// 对应 `clamp_wait_seconds`。**三处规整，且只夹上界**：
//
//  1. 解析失败 → 900
//  2. **NaN 或 <= 0 → 900**（NaN 用 `number != number` 检测）
//  3. `min(number, 3600)`
//
// **下界 60 不在这里**：`clamp_wait_seconds` 是个通用规整器，
// 业务下界由 `suspend_wait_seconds` 叠加。把它塞进来的话，
// 其他调用方（比如测试）就没法用低于 60 的值。
func ClarifySuspendWaitSeconds(value any) float64 {
	number, ok := coerceSuspendFloat(value)
	if !ok {
		return DefaultSuspendWaitSeconds
	}
	if math.IsNaN(number) || number <= 0 {
		return DefaultSuspendWaitSeconds
	}
	return math.Min(number, MaxSuspendWaitSeconds)
}

// coerceSuspendFloat 把值转成浮点。
func coerceSuspendFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	case nil:
		return 0, false
	default:
		return 0, false
	}
}

// ResolveSuspendWaitSeconds 解析实际的挂起等待时长。
//
// 对应 `suspend_wait_seconds`。**两段式**：
//
//	raw = env → settings → 默认
//	limit = max(60, clamp(raw))
//
// 先 `clamp` 夹上界（并把无效值变成 900），再 `max` 抬起下界。
// 顺序不能反：先抬下界的话，一个负数会被抬到 60 而不是
// 回到默认的 900——用户填 `-1` 的意图是「用默认」而不是
// 「用最短」。
func ResolveSuspendWaitSeconds(envValue, settingValue string) float64 {
	raw := strings.TrimSpace(envValue)
	if raw == "" {
		raw = strings.TrimSpace(settingValue)
	}
	clamped := ClarifySuspendWaitSeconds(raw)
	if math.IsNaN(clamped) || clamped <= 0 {
		clamped = DefaultSuspendWaitSeconds
	}
	return math.Max(MinSuspendWaitSeconds, clamped)
}

// ClarifySuspendPollSeconds 规整轮询间隔。
//
// 对应 `wait_for_answer` 里的 `interval`。**三重钳制**：
//
//	interval = max(0.01, min(poll_seconds or 1.0, 5.0))
//
// 下界防忙等，上界防「一次长睡错过整个窗口」。
func ClarifySuspendPollSeconds(pollSeconds any) float64 {
	number, ok := coerceSuspendFloat(pollSeconds)
	// **`or 1.0`**：0 也视为「未设」
	if !ok || number == 0 {
		number = DefaultPollSeconds
	}
	number = math.Min(number, MaxPollSeconds)
	return math.Max(MinPollSeconds, number)
}

// ---------- run token ----------

// NewSuspendRunToken 生成一个 run token。
//
// 对应 `new_run_token`。**32 位小写十六进制、无连字符**：
//
//	`uuid.uuid4().hex` 去掉连字符，正好 32 个字符。它要能
//	直接拼进 SQL 与 Redis 键，所以不能有连字符。
func NewSuspendRunToken(source func() [16]byte) string {
	const hexDigits = "0123456789abcdef"

	if source == nil {
		return strings.Repeat("0", SuspendRunTokenChars)
	}
	raw := source()

	out := make([]byte, 0, SuspendRunTokenChars)
	for _, value := range raw {
		out = append(out, hexDigits[value>>4], hexDigits[value&0x0f])
	}
	return string(out)
}

// IsSuspendRunToken 判断一个字符串是否像 run token。
func IsSuspendRunToken(token string) bool {
	if len(token) != SuspendRunTokenChars {
		return false
	}
	for _, char := range token {
		if (char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') {
			continue
		}
		return false
	}
	return true
}

// ---------- SQL 命令标签解析 ----------

// ParseSuspendRowCount 从 SQL 命令标签里解析影响行数。
//
// 对应 `_rowcount`。**三种标签格式**：
//
//	`UPDATE 3`    → 3
//	`DELETE 3`    → 3
//	`INSERT 0 3`  → **3**（中间那个 0 是 OID，不是行数）
//
// 其他格式一律 0。**INSERT 取第三段而不是第二段**——把 OID
// 当成行数会让「删了 0 行」被误判成「删了 1 行」。
func ParseSuspendRowCount(result string) int {
	parts := strings.Fields(strings.TrimSpace(result))
	if len(parts) == 0 {
		return 0
	}

	switch parts[0] {
	case "UPDATE", "DELETE":
		if len(parts) < 2 {
			return 0
		}
		parsed, err := strconv.Atoi(parts[1])
		if err != nil {
			return 0
		}
		return parsed

	case "INSERT":
		// **`INSERT oid count`：取第三段**
		if len(parts) < 3 {
			return 0
		}
		parsed, err := strconv.Atoi(parts[2])
		if err != nil {
			return 0
		}
		return parsed
	}
	return 0
}

// ---------- 等待轮询 ----------

// SuspendPollDecision 是一次轮询的决策。
type SuspendPollDecision struct {
	// Answered 表示已得到答案，应停止等待。
	Answered bool
	// Expired 表示已超时，应放弃。
	Expired bool
	// SleepSeconds 是本次应睡多久。
	SleepSeconds float64
}

// DecideSuspendPoll 判定一次轮询后该做什么。
//
// 对应 `wait_for_answer` 的循环体。**四步，顺序固定**：
//
//  1. **任一交互已回答 → Answered**（先于超时判定：
//     刚好在截止时刻答上来的应该算成功）
//  2. `remaining <= 0` → Expired
//  3. `sleep(min(interval, remaining))` —— **不睡过头**
//
// `rows` 是本次轮询拿到的交互列表；读取失败时调用方传空列表，
// 于是本次轮询自然「没答案，继续等」。
func DecideSuspendPoll(rows []SuspendInteractionRow, elapsed, limit,
	interval float64) SuspendPollDecision {

	// 1. **已回答优先于超时**
	for _, row := range rows {
		if row.Status == SuspendStatusAnswered {
			return SuspendPollDecision{Answered: true}
		}
	}

	// 2. 超时
	remaining := limit - elapsed
	if remaining <= 0 {
		return SuspendPollDecision{Expired: true}
	}

	// 3. **不睡过头**
	sleep := interval
	if sleep > remaining {
		sleep = remaining
	}
	return SuspendPollDecision{SleepSeconds: sleep}
}

// SuspendInteractionRow 是一条待答交互。
type SuspendInteractionRow struct {
	Status string
}

// AnySuspendAnswered 判断是否已有交互被回答。
func AnySuspendAnswered(rows []SuspendInteractionRow) bool {
	for _, row := range rows {
		if row.Status == SuspendStatusAnswered {
			return true
		}
	}
	return false
}

// ---------- 运行行 ----------

// SuspendGeneration 把代数夹到最小 1。
//
// 对应 `max(1, int(generation))`。**下限 1 而不是 0**：
// 0 代在栅栏比较里等于「没有代数」，而每次运行都必须有一个。
func SuspendGeneration(generation any) int {
	parsed, ok := coerceSuspendInt(generation)
	if !ok {
		return 1
	}
	if parsed < 1 {
		return 1
	}
	return parsed
}

// coerceSuspendInt 把值转成整数。
func coerceSuspendInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) ||
			typed != math.Trunc(typed) {
			return 0, false
		}
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// ShouldEnsureSuspendRunRow 判断是否需要为挂起建运行行。
//
// 对应 `ensure_run_row` 的门控。**两个字段都必须非空**：
// 没有 session_id 就无处挂起，没有 run_token 就无法栅栏化。
func ShouldEnsureSuspendRunRow(sessionID, runToken string) bool {
	return strings.TrimSpace(sessionID) != "" && strings.TrimSpace(runToken) != ""
}

// EnsureSuspendRunRowOutcome 是建行三步的结果。
type EnsureSuspendRunRowOutcome struct {
	// Step 是执行到的那一步：update / exists / insert / failed。
	Step string
	// OK 表示建行成功。
	OK bool
	// Degraded 表示失败但降级（不该让委派失败）。
	Degraded bool
}

// DecideEnsureSuspendRunRow 判定建行该走哪条路径。
//
// 对应 `ensure_run_row` 的三步 + 异常兜底。**顺序**：
//
//  1. UPDATE 影响 > 0 → 成功
//  2. **行已存在 → 成功**（即使状态是 awaiting_input）
//  3. 都不行 → INSERT
//  4. **任何异常 → 降级失败**
//
// 第 2 步是「已存在即算成功」：行在就说明这个 session 有回收
// 路径，挂起机制能工作。查它是不是刚被我们更新不重要。
//
// 第 4 步的降级是核心语义：**建行失败只是「不能挂起」，
// 不该让委派失败**。子 Agent 就算不能挂起也应该能跑完。
func DecideEnsureSuspendRunRow(updatedRows int, rowExists bool,
	insertOK bool, hadError bool) EnsureSuspendRunRowOutcome {

	if hadError {
		return EnsureSuspendRunRowOutcome{Step: "failed", OK: false, Degraded: true}
	}
	if updatedRows > 0 {
		return EnsureSuspendRunRowOutcome{Step: "update", OK: true}
	}
	if rowExists {
		return EnsureSuspendRunRowOutcome{Step: "exists", OK: true}
	}
	if insertOK {
		return EnsureSuspendRunRowOutcome{Step: "insert", OK: true}
	}
	return EnsureSuspendRunRowOutcome{Step: "failed", OK: false, Degraded: true}
}

// ShouldFinishSuspendRunRow 判断能否把运行行改写成终态。
//
// 对应 `finish_run_row` 的两个门控：
//
//  1. session_id 与 status 都必须非空
//  2. **当前状态不在五个终态里**
//
// 第 2 条防止覆盖已有结论。那个判断在 SQL 的
// `status NOT IN (...)` 里，所以这里只提供状态列表。
func ShouldFinishSuspendRunRow(sessionID, status, currentStatus string) bool {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(status) == "" {
		return false
	}
	for _, terminal := range SuspendTerminalStatuses {
		if currentStatus == terminal {
			return false
		}
	}
	return true
}

// ---------- 等待信息 ----------

// SuspendAwaitingInfo 提取运行时的待答信息。
//
// 对应 `awaiting_info`。**两条取值路径**：
//
//  1. `awaiting_input_info()` 可调用 → 返回值是 dict 就用，
//     不是 dict 返回 nil
//  2. 否则读 `_awaiting_input` 字段，**必须是 dict**
//
// 返回的是**副本**：调用方改它不该影响运行时的内部状态。
func SuspendAwaitingInfo(callable func() any, field any) map[string]any {
	if callable != nil {
		if value := callable(); value != nil {
			if info, ok := value.(map[string]any); ok {
				return copySuspendMap(info)
			}
			// **可调用但返回非 dict → nil**（不再退回字段）
			if value != nil {
				return nil
			}
		}
		return nil
	}
	if info, ok := field.(map[string]any); ok {
		return copySuspendMap(info)
	}
	return nil
}

// copySuspendMap 浅拷贝一个映射。
func copySuspendMap(source map[string]any) map[string]any {
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

// DescribeSuspendWait 返回等待配置的一行描述。
func DescribeSuspendWait(limit, interval float64, rounds int) string {
	return fmt.Sprintf("subagent suspend: wait=%.1fs poll=%.2fs rounds=%d",
		limit, interval, rounds)
}

// DescribeEnsureSuspendRunRow 返回建行结果的一行描述。
func DescribeEnsureSuspendRunRow(outcome EnsureSuspendRunRowOutcome) string {
	if outcome.OK {
		return "subagent run row: ok via " + outcome.Step
	}
	if outcome.Degraded {
		return "subagent run row: degraded (cannot suspend, delegation continues)"
	}
	return "subagent run row: failed via " + outcome.Step
}
