// Package limits 集中管理可调整的运行限额与保留策略。
//
// 为什么集中：这些数字此前散落在 internal/agent 的 6 个文件里，且都是 const——
// 运维想调上下文预算、工具输出上限、检查点保留天数，只能改代码重新编译。
// 它们不是算法内部约束（那类留在代码里并注明），而是**策略参数**。
//
// 解析顺序：内置默认 < config.toml（[limits] / [checkpoint]）< 环境变量。
package limits

import (
	"os"
	"strconv"
)

// 环境变量名。
const (
	EnvMaxContextTokens        = "CHIRON_LIMIT_MAX_CONTEXT_TOKENS"
	EnvOutputReserveTokens     = "CHIRON_LIMIT_OUTPUT_RESERVE_TOKENS"
	EnvMaxMessages             = "CHIRON_LIMIT_MAX_MESSAGES"
	EnvToolResultMaxChars      = "CHIRON_LIMIT_TOOL_RESULT_MAX_CHARS"
	EnvResultBudgetChars       = "CHIRON_LIMIT_RESULT_BUDGET_CHARS"
	EnvJudgeMaxTokens          = "CHIRON_LIMIT_JUDGE_MAX_TOKENS"
	EnvBoundedMaxTokens        = "CHIRON_LIMIT_BOUNDED_MAX_TOKENS"
	EnvCheckpointRetentionDays = "CHIRON_CHECKPOINT_RETENTION_DAYS"
	EnvCheckpointGcPlannedMax  = "CHIRON_CHECKPOINT_GC_PLANNED_MAX"
	EnvIngestUntrackedMax      = "CHIRON_CHECKPOINT_INGEST_UNTRACKED_MAX"
)

// Limits 是可调整的策略参数。
type Limits struct {
	MaxContextTokens                    int
	OutputReserveMinTokens              int
	MaxMessages                         int
	ToolResultMaxChars                  int
	ResultDefaultBudgetChars            int
	JudgeMaxTokens                      int
	BoundedMaxTokens                    int
	CheckpointMaxRetentionDays          int
	CheckpointMinUnreferencedAgeSeconds float64
	CheckpointGcPlannedMax              int
	IngestUntrackedMax                  int
}

// Default 返回内置默认值（与治理前的取值完全一致）。
func Default() Limits {
	return Limits{
		MaxContextTokens:                    8192,
		OutputReserveMinTokens:              1024,
		MaxMessages:                         200,
		ToolResultMaxChars:                  16000,
		ResultDefaultBudgetChars:            3000,
		JudgeMaxTokens:                      1200,
		BoundedMaxTokens:                    800,
		CheckpointMaxRetentionDays:          3650,
		CheckpointMinUnreferencedAgeSeconds: 3600,
		CheckpointGcPlannedMax:              200,
		IngestUntrackedMax:                  5000,
	}
}

// Load 返回应用了环境变量覆盖的限额。
func Load(env func(string) string) Limits {
	value := Default()
	value.ApplyEnv(env)
	return value
}

// ApplyEnv 在当前值之上应用环境变量覆盖。
//
// 单独暴露是为了让合并顺序正确：内置默认 → config.toml → 环境变量。
// 若只提供 Load，调用方在读完 config.toml 后再套环境变量会没有入口。
func (l *Limits) ApplyEnv(env func(string) string) {
	if env == nil {
		env = os.Getenv
	}
	for _, item := range []struct {
		key    string
		target *int
	}{
		{EnvMaxContextTokens, &l.MaxContextTokens},
		{EnvOutputReserveTokens, &l.OutputReserveMinTokens},
		{EnvMaxMessages, &l.MaxMessages},
		{EnvToolResultMaxChars, &l.ToolResultMaxChars},
		{EnvResultBudgetChars, &l.ResultDefaultBudgetChars},
		{EnvJudgeMaxTokens, &l.JudgeMaxTokens},
		{EnvBoundedMaxTokens, &l.BoundedMaxTokens},
		{EnvCheckpointRetentionDays, &l.CheckpointMaxRetentionDays},
		{EnvCheckpointGcPlannedMax, &l.CheckpointGcPlannedMax},
		{EnvIngestUntrackedMax, &l.IngestUntrackedMax},
	} {
		if parsed, ok := parsePositive(env(item.key)); ok {
			*item.target = parsed
		}
	}
}

// Current 是进程启动时解析一次的限额。
//
// 只在启动期写入（config.Load 会用 config.toml 覆盖一次），之后只读。
// 运行中改变这些值会让"同一会话内行为前后不一致"，比不可配置更糟。
var Current = Load(os.Getenv)

// Apply 用 config.toml 的分组表覆盖当前值。
//
// 非法值（<=0、非数字）被忽略并保留原值：一个写错的配置不该把上下文预算
// 变成 0，从而让所有请求失败。
func (l *Limits) Apply(limitsTable, checkpointTable map[string]any) {
	applyInt(limitsTable, "max_context_tokens", &l.MaxContextTokens)
	applyInt(limitsTable, "output_reserve_min_tokens", &l.OutputReserveMinTokens)
	applyInt(limitsTable, "max_messages", &l.MaxMessages)
	applyInt(limitsTable, "tool_result_max_chars", &l.ToolResultMaxChars)
	applyInt(limitsTable, "result_default_budget_chars", &l.ResultDefaultBudgetChars)
	applyInt(limitsTable, "judge_max_tokens", &l.JudgeMaxTokens)
	applyInt(limitsTable, "bounded_default_max_tokens", &l.BoundedMaxTokens)

	applyInt(checkpointTable, "max_retention_days", &l.CheckpointMaxRetentionDays)
	applyInt(checkpointTable, "gc_planned_max", &l.CheckpointGcPlannedMax)
	applyInt(checkpointTable, "ingest_untracked_max", &l.IngestUntrackedMax)
	if seconds, ok := floatValue(checkpointTable, "min_unreferenced_age_seconds"); ok && seconds > 0 {
		l.CheckpointMinUnreferencedAgeSeconds = seconds
	}
}

func applyInt(table map[string]any, key string, target *int) {
	if value, ok := intValue(table, key); ok && value > 0 {
		*target = value
	}
}

func intValue(table map[string]any, key string) (int, bool) {
	raw, ok := table[key]
	if !ok {
		return 0, false
	}
	switch value := raw.(type) {
	case int64:
		return int(value), true
	case int:
		return value, true
	default:
		return 0, false
	}
}

func floatValue(table map[string]any, key string) (float64, bool) {
	raw, ok := table[key]
	if !ok {
		return 0, false
	}
	switch value := raw.(type) {
	case float64:
		return value, true
	case int64:
		return float64(value), true
	default:
		return 0, false
	}
}

func parsePositive(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	parsed, err := strconv.Atoi(text)
	if err != nil || parsed <= 0 {
		return 0, false
	}
	return parsed, true
}
