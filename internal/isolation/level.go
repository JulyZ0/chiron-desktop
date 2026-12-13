package isolation

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// Level 是沙箱隔离级别。对应 python-engine/app/isolation/__init__.py:19 的 Level。
//
// 排序即强度：none < job < low_il < container。
type Level string

const (
	// LevelNone 不施加任何隔离。
	LevelNone Level = "none"
	// LevelJob 只用 Job Object 限制资源（CPU/内存/进程数）。
	LevelJob Level = "job"
	// LevelLowIL 低完整性级别：进程写不了用户数据。
	LevelLowIL Level = "low_il"
	// LevelContainer AppContainer：最严，独立容器网络与文件系统视图。
	LevelContainer Level = "container"
)

// LevelOrder 是从弱到强的完整顺序。对应 `_ORDER`。
var LevelOrder = []Level{LevelNone, LevelJob, LevelLowIL, LevelContainer}

const (
	// DefaultLevel 是没配置时的默认级别。
	//
	// AppContainer 可以真正启动进程后，默认走最强档；ResolveLevel 会在
	// AppContainer 不可用时显式降级并留下 reason，而不是静默退到 job。
	DefaultLevel = LevelContainer
	// FloorLevel 是安全底线：低于它的选择必须显式确认。
	FloorLevel = LevelLowIL

	// LevelEnv 是覆盖级别的环境变量名。
	LevelEnv = "SANDBOX_ISOLATION_LEVEL"
	// AllowDowngradeEnv 是允许低于底线续跑的环境变量名。
	AllowDowngradeEnv = "SANDBOX_ISOLATION_ALLOW_DOWNGRADE"
)

// Rank 返回级别在顺序里的下标；未知级别返回 -1。
func (l Level) Rank() int {
	for i, candidate := range LevelOrder {
		if candidate == l {
			return i
		}
	}
	return -1
}

// BelowFloor 表示级别低于安全底线。
func (l Level) BelowFloor() bool {
	return l.Rank() < FloorLevel.Rank()
}

// ParseLevel 解析级别字符串。
//
// 对应 __init__.py:43。两个已废弃的旧值（restricted / appcontainer）映射到 low_il：
// 它们曾经是独立级别，现在统一归到低完整性——直接报错会让老配置文件全部失效。
func ParseLevel(value string) (Level, error) {
	trimmed := strings.TrimSpace(strings.ToLower(value))
	if trimmed == "" {
		return DefaultLevel, nil
	}

	switch trimmed {
	case "restricted", "appcontainer":
		return LevelLowIL, nil
	}

	for _, candidate := range LevelOrder {
		if string(candidate) == trimmed {
			return candidate, nil
		}
	}

	allowed := make([]string, 0, len(LevelOrder))
	for _, candidate := range LevelOrder {
		allowed = append(allowed, string(candidate))
	}
	return "", fmt.Errorf("无效的隔离级别 %q；可选值：%s", value, strings.Join(allowed, ", "))
}

var (
	levelMu         sync.RWMutex
	runtimeLevel    Level
	hasRuntimeLevel bool
	runtimeAck      bool
)

// ConfiguredLevel 返回当前生效的级别：运行时覆盖 > 环境变量 > 默认。
//
// 对应 __init__.py:62。环境变量里的非法值按错误处理而不是静默退回默认——
// 配置写错却悄悄降级，是最难查的那类事故。
func ConfiguredLevel() (Level, error) {
	levelMu.RLock()
	if hasRuntimeLevel {
		level := runtimeLevel
		levelMu.RUnlock()
		return level, nil
	}
	levelMu.RUnlock()

	raw := strings.TrimSpace(os.Getenv(LevelEnv))
	if raw == "" {
		return DefaultLevel, nil
	}
	return ParseLevel(raw)
}

// RuntimeOverride 返回运行时覆盖值。对应 runtime_override()。
func RuntimeOverride() (Level, bool) {
	levelMu.RLock()
	defer levelMu.RUnlock()
	return runtimeLevel, hasRuntimeLevel
}

// RuntimeAcknowledged 表示覆盖到低于底线时调用方是否显式确认过。
func RuntimeAcknowledged() bool {
	levelMu.RLock()
	defer levelMu.RUnlock()
	return runtimeAck
}

// SetRuntimeLevel 设置运行时覆盖，返回之前的覆盖值（若有）。
//
// 对应 __init__.py:93。acknowledgeBelowFloor 只在真的低于底线时才有意义：
// 调用方必须明确表示"我知道这低于安全底线"。
func SetRuntimeLevel(level Level, acknowledgeBelowFloor bool) (previous Level, hadPrevious bool) {
	levelMu.Lock()
	defer levelMu.Unlock()
	previous, hadPrevious = runtimeLevel, hasRuntimeLevel
	runtimeLevel = level
	hasRuntimeLevel = true
	runtimeAck = acknowledgeBelowFloor && level.BelowFloor()
	if !level.BelowFloor() {
		// 高于底线时确认标记没有意义，清掉避免污染后续判断。
		runtimeAck = false
	}
	return previous, hadPrevious
}

// ClearRuntimeLevel 清掉运行时覆盖，返回之前的值。
func ClearRuntimeLevel() (previous Level, hadPrevious bool) {
	levelMu.Lock()
	defer levelMu.Unlock()
	previous, hadPrevious = runtimeLevel, hasRuntimeLevel
	runtimeLevel = ""
	hasRuntimeLevel = false
	runtimeAck = false
	return previous, hadPrevious
}

// ResetLevelForTest 清空全部运行时状态，供测试重置。
func ResetLevelForTest() {
	levelMu.Lock()
	defer levelMu.Unlock()
	runtimeLevel = ""
	hasRuntimeLevel = false
	runtimeAck = false
}

// AllowWriteEnv 是额外的可写目录列表（`;` 或 `,` 分隔）。
const AllowWriteEnv = "SANDBOX_ALLOW_WRITE"

// ConfiguredAllowWrite 返回允许额外写入的目录列表。
//
// 这些目录会交给 AppContainer 授权；空列表表示只允许工作区。
func ConfiguredAllowWrite() []string {
	raw := strings.TrimSpace(os.Getenv(AllowWriteEnv))
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// DowngradeAllowed 表示是否允许低于安全底线继续跑。
//
// 对应 __init__.py:117。默认 false——安全底线只有在明确打开时才让步。
func DowngradeAllowed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AllowDowngradeEnv))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return false
}
