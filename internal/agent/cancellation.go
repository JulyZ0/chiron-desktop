package agent

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 取消收敛的时间参数。对应 cancellation.py:14-18。
const (
	// DefaultConvergenceSeconds 是取消动作的收敛窗口。
	//
	// 2 秒：发起取消后等这么久，工具还没停下来就认定「停不住」。
	// 太短会让正常的清理来不及做，太长会让用户觉得卡住了。
	DefaultConvergenceSeconds = 2.0
	// DefaultPollIntervalSeconds 是轮询取消标记的间隔。
	DefaultPollIntervalSeconds = 0.1
	// MinConvergenceSeconds 是收敛窗口的下限。
	MinConvergenceSeconds = 0.2
	// MaxConvergenceSeconds 是收敛窗口的上限。
	MaxConvergenceSeconds = 30.0
)

// 环境变量名。
const (
	// ConvergenceEnv 覆盖收敛窗口。
	ConvergenceEnv = "AGENT_CANCEL_CONVERGENCE_SECONDS"
	// PollIntervalEnv 覆盖轮询间隔。
	PollIntervalEnv = "AGENT_CANCEL_POLL_SECONDS"
)

// envFloat 读一个浮点环境变量。
//
// 对应 _env_float。**空、非法、非正都退到默认值**：
// 这三个都不是「用户想设成 0」，而是「没设」或「设错了」。
// 尤其非正值——收敛窗口为 0 意味着完全不等待，那是灾难。
func envFloat(name string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	if value <= 0 {
		return fallback
	}
	return value
}

// clampFloat 把值夹到 [lo, hi]。
func clampFloat(value, lo, hi float64) float64 {
	if value < lo {
		return lo
	}
	if value > hi {
		return hi
	}
	return value
}

// ConvergenceSeconds 返回取消动作的收敛窗口。
//
// 对应 convergence_seconds。夹到 [0.2, 30]：
// 下限保证有基本的清理时间，上限避免「取消」变成一个卡死的操作。
func ConvergenceSeconds() float64 {
	return clampFloat(
		envFloat(ConvergenceEnv, DefaultConvergenceSeconds),
		MinConvergenceSeconds,
		MaxConvergenceSeconds,
	)
}

// PollIntervalSeconds 返回轮询取消标记的间隔。
//
// 对应 poll_interval_seconds。上限是收敛窗口的 1/4——
// 整个窗口里至少要能轮询 4 次，否则「取消」可能来不及被看到。
//
// 下限 0.01：再密就是对 Redis 的滥用。
func PollIntervalSeconds() float64 {
	ceiling := ConvergenceSeconds() / 4.0
	fallback := DefaultPollIntervalSeconds
	if ceiling < fallback {
		fallback = ceiling
	}
	value := envFloat(PollIntervalEnv, fallback)
	return clampFloat(value, 0.01, ceiling)
}

// TerminateGraceSeconds 返回终止进程的等待时间。
//
// 对应 terminate_grace_seconds。收敛窗口减去轮询间隔——
// 留出一轮轮询的余量，避免「刚发完取消就判超时」。
//
// 下限 0.1：即使收敛窗口很小，也要给进程一点退出时间。
func TerminateGraceSeconds() float64 {
	value := ConvergenceSeconds() - PollIntervalSeconds()
	if value < 0.1 {
		return 0.1
	}
	return value
}

// 取消结果的两种 outcome。对应 cancelled_result 里的两个分支。
const (
	// OutcomeUnknown 表示结果未知（可能已产生副作用）。
	OutcomeUnknown = "unknown"
	// OutcomeCancelled 表示已取消且无副作用。
	OutcomeCancelled = "cancelled"
)

// CancelledResult 是一次取消的结果。对应 cancelled_result 的返回。
type CancelledResult struct {
	Cancelled bool
	Outcome   string
	// ResultUnknown 表示结果未知。
	//
	// 这个字段是整个模块最重要的输出：**取消成功不等于没做事**。
	ResultUnknown bool
	Level         string
	// Attempted 表示工具确实开始执行了。
	//
	// 只在 ResultUnknown 时出现——读操作被取消时它没产生副作用，
	// 也就谈不上"尝试过"。
	Attempted      bool
	ElapsedSeconds float64
	Error          string
	Note           string
}

// Dict 转成对外字典。
func (r CancelledResult) Dict() map[string]any {
	out := map[string]any{
		"cancelled":       r.Cancelled,
		"outcome":         r.Outcome,
		"result_unknown":  r.ResultUnknown,
		"level":           r.Level,
		"elapsed_seconds": roundTo(r.ElapsedSeconds, 3),
		"error":           r.Error,
		"note":            r.Note,
	}
	if r.ResultUnknown {
		out["attempted"] = r.Attempted
	}
	return out
}

// roundTo 四舍五入到指定位数。
func roundTo(value float64, digits int) float64 {
	scale := 1.0
	for i := 0; i < digits; i++ {
		scale *= 10
	}
	scaled := value * scale
	if scaled < 0 {
		return float64(int(scaled-0.5)) / scale
	}
	return float64(int(scaled+0.5)) / scale
}

// BuildCancelledResult 构造一次取消的结果。
//
// 对应 cancelled_result。判定一句话就能概括：
//
//	unknown = 工具可能改变了外部状态 || 它没在窗口内停下来
//
// 三种情形对应三种后果：
//
//  1. 写操作 + 已停住 → **结果未知**。它可能已经写了一半。
//  2. 写操作 + 没停住 → **结果未知**，而且更糟：还在继续改。
//  3. 读操作 + 已停住 → 已取消，没有副作用。
//
// 第 1 条最容易做错：很多人会认为「进程杀掉了就是没做」。
// 但文件可能已经写了一半，远程请求可能已经发出。
//
// isRead 由调用方从 tool_policy 取出后传入。
func BuildCancelledResult(toolName, level string, isRead bool, stopped bool, elapsedSeconds float64) CancelledResult {
	sideEffectsPossible := !isRead
	unknown := sideEffectsPossible || !stopped

	if unknown {
		var condition string
		if !stopped {
			condition = " and did not stop within the convergence window"
		}
		note := fmt.Sprintf(
			"Tool '%s' was cancelled while it was already running%s. "+
				"It may already have changed external state: **the result is unknown, not a success**. "+
				"Do not report this step as done — re-check the target "+
				"(file / job / remote resource) before doing anything else.",
			toolName, condition)

		return CancelledResult{
			Cancelled:      true,
			Outcome:        OutcomeUnknown,
			ResultUnknown:  true,
			Level:          level,
			Attempted:      true,
			ElapsedSeconds: elapsedSeconds,
			Error:          note,
			Note:           note,
		}
	}

	note := fmt.Sprintf(
		"Tool '%s' was cancelled before it finished; it was a read-only call, "+
			"so no side effect was produced — but no result was collected either.",
		toolName)

	return CancelledResult{
		Cancelled:      true,
		Outcome:        OutcomeCancelled,
		ResultUnknown:  false,
		Level:          level,
		ElapsedSeconds: elapsedSeconds,
		Error:          note,
		Note:           note,
	}
}

// ShouldRecheck 判断调用方是否必须重新检查目标状态。
//
// 从 BuildCancelledResult 的 note 里提炼出的机器可读判断。
// 上层据此决定「要不要在取消后跑一次验证」。
func (r CancelledResult) ShouldRecheck() bool {
	return r.ResultUnknown
}

// DescribeElapsed 返回耗时的可读描述。
func (r CancelledResult) DescribeElapsed() string {
	return fmt.Sprintf("%.2fs", r.ElapsedSeconds)
}
