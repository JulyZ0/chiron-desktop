package isolation

import (
	"fmt"
	"runtime"
)

// ContainerStatus 是容器后端（kiri）的状态。
//
// 对应 __init__.py:470 的 _container_status。kiri 还没迁，所以这里恒为「不可用」
// 并给出原因——不要因为"还没实现"就返回空对象，前端要靠 reason 说明为什么选不了。
type ContainerStatus struct {
	Version     string  `json:"version"`
	Supported   bool    `json:"supported"`
	Installed   bool    `json:"installed"`
	Socket      string  `json:"socket"`
	Engine      *string `json:"engine"`
	Reason      string  `json:"reason"`
	Asset       *string `json:"asset"`
	InstallHint string  `json:"install_hint"`
}

// EgressCapability 说明当前的出网约束强度。
//
// 对应 __init__.py:488 的 egress_capability。三种情况差别很大，必须说清楚：
//   - enforced：container 档，命令在 --network none 的一次性容器里跑，真隔离
//   - cooperative：其他档位，只靠工具闸门与环境变量约束，**直接 socket 不受限**
type EgressCapability struct {
	Level              string `json:"level"`
	EffectiveIsolation string `json:"effective_isolation"`
	ContainerAvailable bool   `json:"container_available"`
	Reason             string `json:"reason"`
	Limitation         string `json:"limitation,omitempty"`
}

// StatusReport 是 isolation 的完整状态，供设置页与诊断使用。
// 对应 __init__.py:524 的 status()。
type StatusReport struct {
	Requested           string            `json:"requested"`
	Effective           string            `json:"effective"`
	Degraded            bool              `json:"degraded"`
	Floor               string            `json:"floor"`
	BelowFloor          bool              `json:"below_floor"`
	UserSelected        bool              `json:"user_selected"`
	Reasons             []string          `json:"reasons"`
	DowngradeAllowed    bool              `json:"downgrade_allowed"`
	Selectable          []string          `json:"selectable"`
	AcknowledgeRequired []string          `json:"acknowledge_required"`
	UnavailableReasons  map[string]string `json:"unavailable_reasons"`
	Capabilities        CapabilityReport  `json:"capabilities"`
	Container           ContainerStatus   `json:"container"`
	Egress              EgressCapability  `json:"egress"`
}

// levelExecutable 判断某档位在这台机器上能不能真的跑起来。
//
// 对应 __init__.py:428 的 _level_executable。探针失败按「不可用」处理：
// 宁可少列一个可选档位，也不要把选不了的档位摆出来让用户点了才报错。
func levelExecutable(level Level) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()

	if level == LevelContainer {
		// kiri 未迁移：Windows 上本来就不支持，非 Windows 上也还没有实现
		return false
	}
	if runtime.GOOS != "windows" {
		return level == LevelNone
	}
	if level.Rank() < LevelJob.Rank() {
		return true
	}
	if level == LevelLowIL {
		return probeLowIL()
	}
	return probeJob()
}

// levelUnavailableReason 给出某档位为什么选不了。
func levelUnavailableReason(level Level) string {
	if level == LevelContainer {
		if runtime.GOOS == "windows" {
			return "Windows 的 Kiri 通过命名管道提供 Docker API，本版未实现该驱动"
		}
		return "容器后端（kiri）尚未迁移到 Go"
	}
	if runtime.GOOS != "windows" {
		return ""
	}
	if level == LevelLowIL {
		return "低完整性级别不可设置"
	}
	return "Job Object 不可用"
}

// BuildEgressCapability 计算出网约束。decision 传零值表示用当前配置重新决策。
func BuildEgressCapability(decision ...IsolationDecision) EgressCapability {
	var d IsolationDecision
	if len(decision) > 0 {
		d = decision[0]
	} else {
		d = ResolveLevel()
	}

	enforced := d.Effective == LevelContainer
	containerAvailable := levelExecutable(LevelContainer)

	if enforced {
		return EgressCapability{
			Level:              "enforced",
			EffectiveIsolation: string(d.Effective),
			ContainerAvailable: containerAvailable,
			Reason:             "生效档位是 container：命令在 --network none 的一次性容器里执行",
		}
	}

	reason := fmt.Sprintf("生效档位是 %s，它不置管网络", d.Effective)
	if containerAvailable {
		reason += "；本机可用 container 档（切过去才有内核层边界）"
	} else {
		reason += "；本机也没有可用的 container 档"
	}

	return EgressCapability{
		Level:              "cooperative",
		EffectiveIsolation: string(d.Effective),
		ContainerAvailable: containerAvailable,
		Reason:             reason,
		Limitation: "只约束通过工具闸门与子进程环境进行的联网（pip / npm / curl / git 等" +
			"读环境变量的客户端）；直接 socket 连接不受限制",
	}
}

// Status 汇总 isolation 的完整状态。
func Status() (StatusReport, error) {
	want, err := ConfiguredLevel()
	if err != nil {
		// 配置写错也要能出状态页：用默认级别继续，但把错误带在 reasons 里。
		want = DefaultLevel
	}

	decision := ResolveLevel(want)

	var selectable []string
	var acknowledgeRequired []string
	unavailable := map[string]string{}
	for _, level := range LevelOrder {
		if levelExecutable(level) {
			selectable = append(selectable, string(level))
			if level.Rank() < LevelJob.Rank() {
				acknowledgeRequired = append(acknowledgeRequired, string(level))
			}
			continue
		}
		if reason := levelUnavailableReason(level); reason != "" {
			unavailable[string(level)] = reason
		}
	}

	report := StatusReport{
		Requested:           string(want),
		Effective:           string(decision.Effective),
		Degraded:            decision.Degraded(),
		Floor:               string(FloorLevel),
		BelowFloor:          decision.BelowFloor,
		UserSelected:        decision.UserSelected,
		Reasons:             decision.Reasons,
		DowngradeAllowed:    DowngradeAllowed(),
		Selectable:          selectable,
		AcknowledgeRequired: acknowledgeRequired,
		UnavailableReasons:  unavailable,
		Capabilities:        ProbeCapabilities(),
		Container: ContainerStatus{
			Supported: false,
			Reason:    levelUnavailableReason(LevelContainer),
		},
		Egress: BuildEgressCapability(decision),
	}
	if report.Reasons == nil {
		report.Reasons = []string{}
	}
	if report.Selectable == nil {
		report.Selectable = []string{}
	}
	if report.AcknowledgeRequired == nil {
		report.AcknowledgeRequired = []string{}
	}
	return report, err
}

// RevokeAllResult 是撤销全部隔离授权的报告。
// 对应 __init__.py:563 的 revoke_all。
type RevokeAllResult struct {
	AppContainerProfile string              `json:"appcontainer_profile"`
	PathGrants          []PathGrantRevoked  `json:"path_grants"`
	IntegrityLabels     []IntegrityRestored `json:"integrity_labels"`
}

// PathGrantRevoked 记录一条被撤销的路径授权。
type PathGrantRevoked struct {
	Path    string `json:"path"`
	Removed bool   `json:"removed"`
	Message string `json:"message"`
}

// IntegrityRestored 记录一条被恢复的完整性标签。
type IntegrityRestored struct {
	Path       string `json:"path"`
	RestoredTo string `json:"restored_to"`
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
}

// RevokeAll 把某个路径上的沙箱授权全部撤掉，并把完整性标签恢复成 Medium。
//
// workspace 由调用方给：Python 侧从 app.tools.sandbox 取，Go 侧没有那个装配层。
// 用途是「关闭沙箱」或「清理残留」——留下 Low 标签的工作区会让普通进程也写不进去。
func RevokeAll(workspace string) RevokeAllResult {
	out := RevokeAllResult{
		PathGrants:      []PathGrantRevoked{},
		IntegrityLabels: []IntegrityRestored{},
	}

	if runtime.GOOS == "windows" && workspace != "" {
		err := SetPathIntegrity(workspace, "(OI)(CI)M")
		entry := IntegrityRestored{Path: workspace, RestoredTo: "medium", OK: err == nil}
		if err != nil {
			entry.Message = err.Error()
		}
		out.IntegrityLabels = append(out.IntegrityLabels, entry)

		labeledMu.Lock()
		delete(labeledWorkspace, workspace)
		labeledMu.Unlock()
	}

	name := AppContainerName("default")
	sid, err := EnsureAppContainer(name)
	if err == nil && sid != "" {
		removeErr := RemoveAppContainerPath(sid, workspace)
		entry := PathGrantRevoked{Path: workspace, Removed: removeErr == nil}
		if removeErr != nil {
			entry.Message = removeErr.Error()
		}
		out.PathGrants = append(out.PathGrants, entry)
	}

	if delErr := DeleteAppContainer(name); delErr != nil {
		out.AppContainerProfile = fmt.Sprintf("删除失败: %v", delErr)
	} else {
		out.AppContainerProfile = "已删除"
	}
	return out
}
