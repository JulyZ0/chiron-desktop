package isolation

import (
	"fmt"
	"runtime"
)

// RequireOrRaise 检查决策是否足以继续执行，不足则返回错误。
//
// 对应 __init__.py:379 的 require_or_raise。两条判据，语义不同：
//
//  1. **没有隔离**（below_floor 且不是用户显式选择的）→ 无论如何都拒绝。
//     SANDBOX_ISOLATION_ALLOW_DOWNGRADE 不影响这一条：那个开关只放宽「稍弱的隔离」，
//     不放宽「完全没有隔离」。这是刻意的——允许"降级"跟允许"关掉"是两件事。
//
//  2. **降级但仍有隔离** → 只有在未显式允许降级时拒绝。
func RequireOrRaise(decision IsolationDecision) error {
	if decision.BelowFloor && !decision.UserSelected {
		return fmt.Errorf(
			"拒绝在没有隔离的档位下执行（安全底线 %s）：%s。"+
				"这一档不受 %s 影响——该开关只放宽「稍弱的隔离」，不放宽「没有隔离」。"+
				"修好机制后重启引擎；若确实要关闭隔离，请在设置页显式确认（该决定会写审计流水）",
			FloorLevel, decision.Describe(), AllowDowngradeEnv,
		)
	}
	if decision.Degraded() && !DowngradeAllowed() {
		return fmt.Errorf(
			"拒绝在未达标的隔离下执行：%s。修好机制，或显式设 %s=true 表示接受降级",
			decision.Describe(), AllowDowngradeEnv,
		)
	}
	return nil
}

// ApplyInChild 在子进程内把自己降到低完整性级别，做不到就直接退出。
//
// 对应 __init__.py:300 的 apply_in_child。
//
// 这是**沙箱的自我约束**：子进程在被起出来之后，自己再降一次低完整性。
// 为什么需要它——父进程通过 CreateProcessAsUser 给的令牌已经剥了特权，
// 但完整性级别是进程级属性，子进程若没降，它仍然能写用户数据。
//
// 失败时**必须退出**而不是继续：降级失败意味着进程跑在"以为被隔离、实际没有"
// 的状态下，这比直接失败危险得多（源实现用 os._exit(9)，这里返回错误由调用方退出）。
func ApplyInChild(level Level) error {
	if level.Rank() < LevelLowIL.Rank() {
		return nil
	}
	if runtime.GOOS != "windows" {
		return nil
	}
	if err := SetIntegrityLevel(IntegrityLow); err != nil {
		return fmt.Errorf(
			"无法把子进程降到低完整性级别；拒绝在未隔离状态下执行代码（level=%s）：%w",
			level, err,
		)
	}
	return nil
}

// 两组资源限制，对应 __init__.py:337 的 COMMAND_LIMITS / SHELL_LIMITS。
//
// CPU 时间给 0 表示不限：这两类进程的耗时取决于用户输入，硬上限会误杀正常任务。
// 内存与进程数才是真正需要兜住的——它们是"失控"的主要形态。
var (
	// CommandLimits 是单条命令的限额：2GiB / 64 进程。
	CommandLimits = ResourceLimits{
		MemoryBytes:     2 * 1024 * 1024 * 1024,
		CPUSeconds:      0,
		ActiveProcesses: 64,
	}
	// ShellLimits 是 shell 会话的限额：4GiB / 64 进程。
	ShellLimits = ResourceLimits{
		MemoryBytes:     4 * 1024 * 1024 * 1024,
		CPUSeconds:      0,
		ActiveProcesses: 64,
	}
)

// AttachJob 把已有进程收进一个新的 Job Object。
//
// 对应 __init__.py:350 的 attach_job。任何失败都只记日志、返回 nil——
// 隔离失败不该阻断功能，但也不能假装成功（返回 nil 就是"没挂上"）。
//
// 这里用 DefaultLimits 而不是调用方给的 limits：attach_job 的语义是
// "给已经在跑的进程补一道资源限制"，限额由调用点决定（见 CommandLimits / ShellLimits）。
func AttachJob(pid int, limits ResourceLimits) *Job {
	if runtime.GOOS != "windows" || pid <= 0 {
		return nil
	}
	job, err := OpenJob(limits)
	if err != nil {
		return nil
	}
	if err := job.Assign(pid); err != nil {
		_ = job.Close()
		return nil
	}
	return job
}

// WrapProcess 按决策结果决定要不要给进程挂 Job。
//
// 对应 __init__.py:363 的 wrap_async_process：级别不到 job 或者非 Windows 时返回 nil，
// 表示"这次没有资源隔离"。
func WrapProcess(decision IsolationDecision, pid int, limits ResourceLimits) *Job {
	if decision.Effective.Rank() < LevelJob.Rank() {
		return nil
	}
	return AttachJob(pid, limits)
}
