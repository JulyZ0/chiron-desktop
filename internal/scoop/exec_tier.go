package scoop

import (
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// 执行档位（对外展示用的稳定字符串）。
//
// 只有两档对外可见：
//   - low_il  低完整性进程（隔离生效，写不了用户数据）
//   - medium  普通进程 + Job Object（资源受限但**没有**完整性隔离）
//
// 内部还有 container/none，但 scoop 的安装器是 PowerShell + 7z + git，
// 容器档拿不到解压/写盘能力，所以 scoop 只请求 low_il，不请求 container。
const (
	TierLowIL  = "low_il"
	TierMedium = "medium"
)

// ExecutionTier 记录"计划档位 → 实际生效档位"以及降级原因。
//
// 这是状态页与日志的唯一事实来源：Requested 是调用方想要的档位，
// Actual 是这一轮真实生效的档位，Degraded 里逐条写清为什么没到低完整性。
type ExecutionTier struct {
	Requested string    `json:"requested"`
	Actual    string    `json:"actual"`
	Isolation string    `json:"isolation,omitempty"`
	Degraded  []string  `json:"degraded,omitempty"`
	Runs      int       `json:"runs"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// tierOf 把 isolation 档位映射成对外的执行档位。
//
// low_il 及以上（container）都算"已隔离"；job/none 只能记 medium——
// 它们只有资源限制，没有完整性边界，不能算隔离。
func tierOf(level isolation.Level) string {
	if level.Rank() >= isolation.LevelLowIL.Rank() {
		return TierLowIL
	}
	return TierMedium
}

// LastTier 返回最近一次真实执行的档位记录。
func (r *Runner) LastTier() (ExecutionTier, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		return ExecutionTier{}, false
	}
	tier := *r.last
	tier.Degraded = append([]string(nil), tier.Degraded...)
	return tier, true
}

// recordTier 记录一次执行的档位，供状态页与日志使用。
func (r *Runner) recordTier(tier ExecutionTier) ExecutionTier {
	r.mu.Lock()
	defer r.mu.Unlock()
	tier.Runs = 1
	tier.UpdatedAt = time.Now()
	if r.last != nil {
		tier.Runs = r.last.Runs + 1
	}
	r.last = &tier
	snapshot := tier
	snapshot.Degraded = append([]string(nil), tier.Degraded...)
	return snapshot
}

// Plan 返回"计划档位 → 实际档位"的当前判断。
//
// 没执行过任何命令时只能用 isolation 的探测结果预估；执行过之后一律以
// 最近一次真实执行的档位为准——状态页报的必须是事实，不是期望。
func (r *Runner) Plan() ExecutionTier {
	requested := r.requestLevel()
	tier := ExecutionTier{
		Requested: tierOf(requested),
		Actual:    tierOf(requested),
		Isolation: string(requested),
	}
	if requested.Rank() >= isolation.LevelLowIL.Rank() {
		decision := isolation.ResolveLevel(requested)
		tier.Actual = tierOf(decision.Effective)
		tier.Isolation = string(decision.Effective)
		tier.Degraded = append(tier.Degraded, decision.Reasons...)
	} else {
		tier.Degraded = append(tier.Degraded, lowILDisabledReason)
	}
	if last, ok := r.LastTier(); ok {
		// 真实执行过：以实际结果为准，探测只作为解释。
		tier.Actual = last.Actual
		tier.Isolation = last.Isolation
		if len(last.Degraded) > 0 {
			tier.Degraded = last.Degraded
		}
		tier.Runs = last.Runs
		tier.UpdatedAt = last.UpdatedAt
	}
	return tier
}

// TierNote 生成状态页的一行事实描述。
//
// 不允许出现内部阶段编号（P0/P5 之类）：用户关心的是"现在到底哪一档、
// 为什么不是低完整性、我能怎么修"。
func (r *Runner) TierNote() string {
	tier := r.Plan()
	if tier.Actual == TierLowIL {
		return "执行档位：low_il（已隔离）"
	}
	reason := "低完整性不可用"
	if len(tier.Degraded) > 0 {
		reason = "低完整性不可用：" + strings.Join(tier.Degraded, "；")
	}
	note := "执行档位：medium（" + reason + "）"
	if hint := r.remediation(tier); hint != "" {
		note += "；" + hint
	}
	return note
}

// remediation 给"为什么降级 / 用户能怎么解决"的可执行建议。
func (r *Runner) remediation(tier ExecutionTier) string {
	joined := strings.Join(tier.Degraded, " ")
	if strings.Contains(joined, lowILDisabledReason) {
		return "处理建议：去掉 " + LowIntegrityEnv + "=0 后重启应用"
	}
	if dirs := r.writeDirs(); len(dirs) > 0 {
		return "处理建议：以管理员身份启动应用，或把数据目录换到当前用户可写的位置" +
			"（当前 Scoop 根：" + dirs[0] + "）"
	}
	return "处理建议：以管理员身份启动应用，或把数据目录换到当前用户可写的位置"
}
