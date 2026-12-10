package runtime

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// 解析：探测到的需求 → 具体版本 → 绑定或"需要安装"（见 docs/plans.md §5.5/§6）。
//
// 关键区分（决定了接下来做什么动作）：
//
//	Resolved  本地已装，可以直接绑定
//	Required  本地没有，需要下载安装（**不静默下载**，由调用方确认后执行）
//	Blocked   被策略禁用（不换版本，直接报错）
//	Failed    没有可用版本或约束无法解析

// ResolutionStatus 是一条需求的解析结果。
type ResolutionStatus string

// 解析状态取值。
const (
	// StatusResolved 表示本地已装。
	StatusResolved ResolutionStatus = "resolved"
	// StatusRequired 表示需要安装。
	StatusRequired ResolutionStatus = "required"
	// StatusBlocked 表示被策略禁用。
	StatusBlocked ResolutionStatus = "blocked"
	// StatusFailed 表示无法解析。
	StatusFailed ResolutionStatus = "failed"
)

// ResolutionItem 是一条需求的处理结果。
type ResolutionItem struct {
	Kind       Kind
	Constraint string
	Source     string
	Version    string
	Status     ResolutionStatus
	// Detail 是给人看的原因（required/blocked/failed 时用）。
	Detail string
	// Available 是本地已装版本（给"可选替代"用）。
	Available []string
}

// Resolution 是一次解析的汇总。
type Resolution struct {
	// Items 与探测顺序一致。
	Items []ResolutionItem
	// Profile 可直接用于注入（只含 resolved 的项）。
	Profile Profile
	// NeedsInstall 是需要下载的项。
	NeedsInstall []ResolutionItem
	// Blocked / Failed 是必须报给用户的项。
	Blocked []ResolutionItem
	Failed  []ResolutionItem
}

// HasBlockers 表示存在必须报错的项。
func (r Resolution) HasBlockers() bool {
	return len(r.Blocked) > 0 || len(r.Failed) > 0
}

// Reasons 汇总所有阻塞原因（用于 `runtime_required`/`runtime_blocked` 的说明）。
func (r Resolution) Reasons() []string {
	out := make([]string, 0, len(r.Blocked)+len(r.Failed))
	for _, item := range r.Blocked {
		out = append(out, fmt.Sprintf("%s：%s", item.Source, item.Detail))
	}
	for _, item := range r.Failed {
		out = append(out, fmt.Sprintf("%s：%s", item.Source, item.Detail))
	}
	sort.Strings(out)
	return out
}

// ResolveOptions 是解析输入。
type ResolveOptions struct {
	// Detected 是探测结果（顺序会被保留）。
	Detected []Detected
	// Available 是可用于解析的版本（通常来自清单 index.json）。
	Available map[Kind][]string
	// Installed 是**本地已装**的版本（用于判断 resolved 还是 required）。
	Installed map[Kind][]string
	// LTS 是标记为 LTS 的版本（Node）。
	LTS map[Kind][]string
	// Policy 是策略（已下发时生效）。
	Policy Policy
	// HasPolicy 表示 Policy 是否有效（从未下发时为零值 + false）。
	HasPolicy bool
	// Scope 决定 Profile 的作用域。
	Scope LockProfile
}

// Resolve 把探测结果解析成"能绑定的"与"要安装的"。
//
// 顺序决定语义：
//
//  1. 约束解析在**策略过滤后的可用版本**上做 → 被禁版本永远解不出来
//  2. 解出来的版本再查"本地是否已装" → 决定 resolved / required
//  3. 本地已装但被禁用 → blocked（**不因为文件在就放行**）
func ResolveRequirements(opt ResolveOptions) Resolution {
	resolution := Resolution{Profile: Profile{Scope: "workspace"}}
	resolution.Profile.Runtimes = nil

	for _, item := range opt.Detected {
		entry := ResolutionItem{
			Kind: item.Kind, Constraint: item.Constraint, Source: item.Source,
			Available: sortedVersions(opt.Installed[item.Kind]),
		}

		// 1) 约束能否解析（写坏了要能报出来）
		constraint, err := ParseConstraint(item.Constraint)
		if err != nil {
			entry.Status = StatusFailed
			entry.Detail = fmt.Sprintf("版本约束无法解析（%q）：%v", item.Constraint, err)
			resolution.Failed = append(resolution.Failed, entry)
			resolution.Items = append(resolution.Items, entry)
			continue
		}

		// 2) 在"可用且未被策略禁止"的版本里解析
		available := opt.Available[item.Kind]
		if len(available) == 0 {
			available = opt.Installed[item.Kind]
		}
		var version string
		if opt.HasPolicy {
			version, err = opt.Policy.ResolveConstrained(item.Kind, constraint, available, opt.LTS[item.Kind])
		} else {
			version, err = Resolve(constraint, available, opt.LTS[item.Kind])
		}
		if err != nil {
			// 区分 blocked 与"纯粹没有版本"
			if blocked, reason := blockedFromError(err); blocked {
				entry.Status = StatusBlocked
				entry.Detail = reason
				resolution.Blocked = append(resolution.Blocked, entry)
			} else {
				entry.Status = StatusFailed
				entry.Detail = err.Error()
				resolution.Failed = append(resolution.Failed, entry)
			}
			resolution.Items = append(resolution.Items, entry)
			continue
		}
		entry.Version = version

		// 3) 已装？还是需要安装？
		if containsVersion(opt.Installed[item.Kind], version) {
			entry.Status = StatusResolved
			resolution.Items = append(resolution.Items, entry)
			resolution.Profile.Runtimes = append(resolution.Profile.Runtimes,
				RuntimeRef{Kind: item.Kind, Version: version})
			continue
		}

		entry.Status = StatusRequired
		entry.Detail = fmt.Sprintf("本地未安装 %s %s（来源 %s）", item.Kind, version, item.Source)
		resolution.NeedsInstall = append(resolution.NeedsInstall, entry)
		resolution.Items = append(resolution.Items, entry)
	}
	return resolution
}

// blockedFromError 判断解析错误是不是"被策略禁用"。
func blockedFromError(err error) (bool, string) {
	var blocked BlockedError
	if errors.As(err, &blocked) {
		return true, blocked.Reason
	}
	if strings.Contains(err.Error(), ErrRuntimeBlocked.Error()) {
		return true, err.Error()
	}
	return false, ""
}

// containsVersion 判断版本列表里是否有某个版本。
func containsVersion(versions []string, version string) bool {
	for _, candidate := range versions {
		if candidate == version {
			return true
		}
	}
	return false
}
