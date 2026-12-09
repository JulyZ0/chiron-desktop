// Package subagent 是 python-engine/app/subagent 的 Go 对等实现。
//
// subagent 属于 SCC-5，但内部有文件只依赖 Redis 与配置——
// 按叶子文件逐个推进，不从包级别批量搬。
package subagent

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 行账本的默认值与上限。对应 line_ledger.py:20-33。
const (
	// DefaultLineMaxTokens 是单行的 token 上限。
	DefaultLineMaxTokens = 2_000_000
	// CapUnlimited 表示不限制。
	CapUnlimited = -1
	// PauseReasonBudget 是「预算耗尽」的暂停原因。
	PauseReasonBudget = "budget_exhausted"
	// MaxCapTokens 是 cap 的硬上限，防止配置写错导致溢出。
	MaxCapTokens = 1_000_000_000_000

	// ProjectionLookaheadSeconds 是外推的时间窗口。
	ProjectionLookaheadSeconds = 120
	// ProjectionMinSampleSeconds 是外推的最小采样窗口。
	ProjectionMinSampleSeconds = 30

	// DefaultProjectionMode 是投影的默认模式。
	DefaultProjectionMode = "shadow"
	// DefaultSessionLineMode 是会话行闸的默认模式。
	DefaultSessionLineMode = "shadow"
)

// 账本的键与 TTL。对应 line_ledger.py:50-53。
const (
	// UsedTTLSeconds 是已用量键的存活时间。
	UsedTTLSeconds = 60
	// ReserveTTLSeconds 是预留键的存活时间。
	ReserveTTLSeconds = 3600
	// SweepCooldownSeconds 是清理的最小间隔。
	SweepCooldownSeconds = 30
	// MaxTrackedHandles 是同时跟踪的句柄上限。
	MaxTrackedHandles = 4096
)

// tab 是成员标识里的字段分隔符。
const tab = "\t"

// ProjectionModes 是合法的投影模式。对应 PROJECTION_MODES。
var ProjectionModes = []string{"off", "shadow", "enforce"}

// SessionLineModes 是合法的会话行闸模式。对应 SESSION_LINE_MODES。
var SessionLineModes = []string{"off", "shadow", "enforce"}

// EnvInt 读一个整数环境变量，读不到或非法时用默认值。
//
// 对应 _env_int。非法值静默退到默认值而不是报错：这是配置项，
// 因为一个环境变量写错就让整个服务起不来是不划算的。
func EnvInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

// DefaultCap 返回默认的每行 token 上限。
//
// 对应 default_cap。从 SUBAGENT_LINE_MAX_TOKENS 读，读不到用 200 万。
func DefaultCap() int {
	return EnvInt("SUBAGENT_LINE_MAX_TOKENS", DefaultLineMaxTokens)
}

// ProjectionMode 返回投影模式。
//
// 对应 projection_mode。非法值退到默认值（shadow）而不是报错。
func ProjectionMode() string {
	return pickMode("SUBAGENT_LINE_PROJECTION", ProjectionModes, DefaultProjectionMode)
}

// SessionLineMode 返回会话行闸模式。
func SessionLineMode() string {
	return pickMode("SESSION_LINE_GATE", SessionLineModes, DefaultSessionLineMode)
}

func pickMode(envName string, allowed []string, fallback string) string {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(envName)))
	for _, mode := range allowed {
		if raw == mode {
			return raw
		}
	}
	return fallback
}

// UsableRoot 判断 root 字符串能否当作标识使用。
//
// 对应 _usable_root。长度上限 64，且只允许字母数字与 `-_.`：
// 这个值会进 Redis 键名，出现其他字符会让键名结构变形。
func UsableRoot(root string) bool {
	if root == "" || len(root) > 64 {
		return false
	}
	for _, char := range root {
		if !isAlnum(char) && char != '-' && char != '_' && char != '.' {
			return false
		}
	}
	return true
}

func isAlnum(char rune) bool {
	return (char >= 'a' && char <= 'z') ||
		(char >= 'A' && char <= 'Z') ||
		(char >= '0' && char <= '9')
}

// HolderOf 从成员标识里取出持有者。
//
// 对应 _holder_of。成员标识是 `name\ttokens\tholder` 三段式，
// 段数不足时返回空——那是老格式或格式错误的记录。
func HolderOf(member string) string {
	parts := strings.Split(member, tab)
	if len(parts) >= 3 {
		return parts[2]
	}
	return ""
}

// HandleFor 构造成员句柄。
//
// 对应 _handle_for。有持有者时是三段式，没有时是两段式。
// 持有者不可用时用空串而不是原始值：它要进键名，非法字符会让键名变形。
func HandleFor(member string, tokens int, holder string) string {
	if !UsableRoot(holder) {
		holder = ""
	}
	if holder == "" {
		return member + tab + strconv.Itoa(tokens)
	}
	return member + tab + strconv.Itoa(tokens) + tab + holder
}

// ProjectedTokens 按当前消耗速率外推一个时间窗口后的用量。
//
// 对应 projected_tokens。算法：
//
//	projected = spent + spent / sample * 120
//
// 其中 sample 至少 30 秒——采样窗口太小会让外推值爆炸
// （跑了 1 秒花了 1000 token，按 1 秒外推 120 秒就是 120 000）。
//
// 结果被 per_run_cap 夹住，且不会小于已消耗量。
func ProjectedTokens(spent int, elapsedSeconds float64, perRunCap int) int {
	if spent < 0 {
		spent = 0
	}
	if spent == 0 {
		return 0
	}

	sample := elapsedSeconds
	if sample < ProjectionMinSampleSeconds {
		sample = ProjectionMinSampleSeconds
	}

	projected := spent + int(float64(spent)/sample*ProjectionLookaheadSeconds)

	if perRunCap > 0 && projected > perRunCap {
		projected = perRunCap
	}
	if projected < spent {
		projected = spent
	}
	return projected
}

// LineState 是一行的账本状态。对应 LineState。
type LineState struct {
	Root        string
	TenantID    int64
	Cap         int
	Settled     int
	Reserved    int
	Paused      bool
	PauseReason string
}

// Charged 返回含本次用量在内的已计入总量。
//
// 对应 charged。负数按 0 处理：调用方传负数说明它算错了，
// 但那不该让总量倒扣。
func (s LineState) Charged(ownTokens int) int {
	if ownTokens < 0 {
		ownTokens = 0
	}
	return s.Settled + s.Reserved + ownTokens
}

// 违规原因。对应 violation 的两个返回值。
const (
	// ViolationPaused 表示该行已被暂停。
	ViolationPaused = "line_paused"
	// ViolationTokens 表示 token 用量已达上限。
	ViolationTokens = "line_tokens"
)

// Violation 返回违规原因，空串表示没有违规。
//
// 对应 violation。**暂停优先于超限**：已暂停的行即使用量没到上限
// 也不该继续，暂停是更强的信号。
func (s LineState) Violation(ownTokens int) string {
	if s.Paused {
		return ViolationPaused
	}
	if s.Cap > 0 && s.Charged(ownTokens) >= s.Cap {
		return ViolationTokens
	}
	return ""
}

// Describe 返回人类可读的状态描述。
//
// 对应 describe。cap 为 0 或负数时显示 unlimited——
// 运维看到 "cap=0" 会以为是 bug，看到 "unlimited" 才知道是设计。
func (s LineState) Describe() string {
	capText := strconv.Itoa(s.Cap)
	if s.Cap <= 0 {
		capText = "unlimited"
	}

	paused := "0"
	if s.Paused {
		paused = "1"
	}
	text := fmt.Sprintf("root=%s settled=%d reserved=%d cap=%s paused=%s",
		s.Root, s.Settled, s.Reserved, capText, paused)

	if s.PauseReason != "" {
		text += ":" + s.PauseReason
	}
	return text
}

// RKey 给 Redis 键名加前缀。
//
// 对应 redis_keys.py 的 rkey。那一行函数之前被记为「不迁」，
// 但 line_ledger 会调用它，所以它有真实调用方了——清单需要更正。
func RKey(prefix, name string) string {
	return prefix + name
}
