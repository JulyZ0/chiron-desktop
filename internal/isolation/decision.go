package isolation

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
)

// IsolationDecision 是一次级别决策的结果。
// 对应 __init__.py:132 的 IsolationDecision。
type IsolationDecision struct {
	// Requested 是请求的级别（可能来自配置或调用方）。
	Requested Level `json:"requested"`
	// Effective 是实际生效的级别。
	Effective Level `json:"effective"`
	// Reasons 说明为什么降级。空表示没降级。
	Reasons []string `json:"reasons,omitempty"`
	// BelowFloor 表示生效级别低于安全底线。
	BelowFloor bool `json:"below_floor"`
	// UserSelected 表示低级别是用户显式选择的，不是能力不足导致的。
	UserSelected bool `json:"user_selected"`
}

// Degraded 表示生效级别弱于请求级别。
func (d IsolationDecision) Degraded() bool {
	return d.Effective.Rank() < d.Requested.Rank()
}

// Describe 给出一行可读描述。
func (d IsolationDecision) Describe() string {
	if !d.Degraded() {
		return "isolation=" + string(d.Effective)
	}
	detail := strings.Join(d.Reasons, "；")
	if detail == "" {
		detail = "原因未知"
	}
	return fmt.Sprintf("isolation=%s（请求 %s，降级：%s）", d.Effective, d.Requested, detail)
}

var (
	probeMu          sync.Mutex
	jobProbeOK       *bool
	lowILProbeOK     *bool
	containerProbeOK *bool
)

// ResetProbes 清掉探针缓存，下次决策重新探测。
func ResetProbes() {
	probeMu.Lock()
	defer probeMu.Unlock()
	jobProbeOK = nil
	lowILProbeOK = nil
	containerProbeOK = nil
}

func probeJob() bool {
	probeMu.Lock()
	if jobProbeOK != nil {
		cached := *jobProbeOK
		probeMu.Unlock()
		return cached
	}
	probeMu.Unlock()

	job, err := OpenJob(DefaultLimits())
	ok := err == nil
	if ok {
		_ = job.Close()
	}

	probeMu.Lock()
	jobProbeOK = &ok
	probeMu.Unlock()
	return ok
}

func probeLowIL() bool {
	probeMu.Lock()
	if lowILProbeOK != nil {
		cached := *lowILProbeOK
		probeMu.Unlock()
		return cached
	}
	probeMu.Unlock()

	report := ProbeCapabilities()
	ok := report.LowIntegrity

	probeMu.Lock()
	lowILProbeOK = &ok
	probeMu.Unlock()
	return ok
}

// probeContainer 探测 AppContainer 是否可创建进程。
//
// ProbeCapabilities 会建/删一个临时 AppContainer profile，开销明显；
// 与 job/lowIL 一样缓存结果，避免每条命令都做一次。
func probeContainer() bool {
	probeMu.Lock()
	if containerProbeOK != nil {
		cached := *containerProbeOK
		probeMu.Unlock()
		return cached
	}
	probeMu.Unlock()

	report := ProbeCapabilities()
	ok := report.AppContainer

	probeMu.Lock()
	containerProbeOK = &ok
	probeMu.Unlock()
	return ok
}

// probeSafely 把探针的 panic/错误统一当作「该档不可用」。
// 对应 __init__.py:151。探针失败不能挡住启动，但也不能当成成功。
func probeSafely(probe func() bool) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return probe()
}

// ResolveLevel 决定最终用哪个隔离级别。
//
// 对应 __init__.py:159 的 resolve_level。传空切片表示用配置里的级别。
//
// 决策顺序（每一步都能降级，但每一步都留 reason）：
//  1. container：Windows 上 AppContainer 可用则保留；不可用降级 low_il
//  2. 非 Windows → none（走 POSIX setrlimit）
//  3. 低于安全底线：用户显式选择则保留，否则提到 FLOOR
//  4. Job Object 不可用 → none
//  5. 低完整性不可设 → job
func ResolveLevel(requested ...Level) IsolationDecision {
	want := DefaultLevel
	if len(requested) > 0 && requested[0] != "" {
		want = requested[0]
	} else if level, err := ConfiguredLevel(); err == nil {
		want = level
	}

	var reasons []string
	userSelected := false

	if want == LevelContainer {
		if runtime.GOOS != "windows" {
			return IsolationDecision{
				Requested:  want,
				Effective:  LevelNone,
				Reasons:    []string{"非 Windows 平台的容器后端未迁移（kiri 尚未实现）"},
				BelowFloor: true,
			}
		}
		if !probeSafely(probeContainer) {
			reasons = append(reasons, "AppContainer 不可用，降级到低完整性")
			want = LevelLowIL
		} else {
			return IsolationDecision{
				Requested:  want,
				Effective:  want,
				Reasons:    reasons,
				BelowFloor: want.BelowFloor(),
			}
		}
	}

	if runtime.GOOS != "windows" {
		return IsolationDecision{
			Requested:  want,
			Effective:  LevelNone,
			Reasons:    []string{"非 Windows 平台；POSIX 走 setrlimit"},
			BelowFloor: want.BelowFloor(),
		}
	}

	if want.Rank() < FloorLevel.Rank() {
		override, hasOverride := RuntimeOverride()
		switch {
		case hasOverride && override == want && (want.Rank() >= LevelJob.Rank() || RuntimeAcknowledged()):
			reason := fmt.Sprintf("低于安全底线 %s 的档位 %s 已由用户显式选择", FloorLevel, want)
			if RuntimeAcknowledged() {
				reason += "（并已确认）"
			}
			reasons = append(reasons, reason)
			userSelected = true
		case hasOverride && override == want:
			reasons = append(reasons, fmt.Sprintf(
				"请求档位 %s 低于安全底线 %s，但未做显式确认，按底线执行", want, FloorLevel))
			want = FloorLevel
		default:
			reasons = append(reasons, fmt.Sprintf(
				"请求档位 %s 低于安全底线 %s，按底线执行", want, FloorLevel))
			want = FloorLevel
		}
	}

	if want.Rank() >= LevelJob.Rank() && !probeSafely(probeJob) {
		reasons = append(reasons, "Job Object 不可用")
		return IsolationDecision{Requested: want, Effective: LevelNone, Reasons: reasons, BelowFloor: true}
	}

	if want.Rank() >= LevelLowIL.Rank() && !probeSafely(probeLowIL) {
		reasons = append(reasons, "低完整性级别不可设置")
		return IsolationDecision{Requested: want, Effective: LevelJob, Reasons: reasons, BelowFloor: true}
	}

	return IsolationDecision{
		Requested:    want,
		Effective:    want,
		Reasons:      reasons,
		BelowFloor:   want.BelowFloor() && !userSelected,
		UserSelected: userSelected,
	}
}
