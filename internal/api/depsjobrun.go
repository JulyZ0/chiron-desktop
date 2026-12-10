package api

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// 这一层是作业的**执行体**：`_run_install_job` 与 `_run_restore_job` 的对照。
//
// 两个作业的骨架相同（预检 → 快照 → 工具调用 → 结果落进作业），
// 差别在步骤组成：install 是「一次 install」，restore 是
// 「先卸掉多余的，再按快照钉版本装」。
//
// 每一步都先写 `Status` / `Message` / `Progress` 再干活：
// 用户看到的是「正在做什么」，不是「做完之后说做过什么」。

// depsProgress 是一次进度更新。
type depsProgress struct {
	Status   string
	Message  string
	Progress int
}

// setProgress 更新作业的进度。
func (r *DepsJobs) setProgress(jobID string, update depsProgress) {
	r.update(jobID, func(job *DepsJob) {
		if update.Status != "" {
			job.Status = update.Status
		}
		if update.Message != "" {
			job.Message = update.Message
		}
		if update.Progress > 0 {
			job.Progress = update.Progress
		}
	})
}

// setReturnCode 记录工具退出码。
func (r *DepsJobs) setReturnCode(jobID string, code int) {
	r.update(jobID, func(job *DepsJob) {
		value := code
		job.ReturnCode = &value
	})
}

// markRestartRequired 标记「装完要重启引擎才生效」。
func (r *DepsJobs) markRestartRequired(jobID string) {
	r.update(jobID, func(job *DepsJob) { job.RestartRequired = true })
}

// containsOutput 判断作业日志里是否已经包含某段文本。
//
// 对应 `result.output not in job.output`：工具的最后一段输出可能
// 已经通过行回调进过日志了，重复追加会让同一段错误出现两遍。
func (r *DepsJobs) containsOutput(jobID, text string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, ok := r.jobs[jobID]
	if !ok || text == "" {
		return true
	}
	return strings.Contains(job.Output, text)
}

// failJob 把作业置为失败。
func (r *DepsJobs) failJob(jobID, message string) {
	r.setProgress(jobID, depsProgress{Status: "failed", Message: message, Progress: 100})
}

// RunDepsInstallJob 执行一次安装作业。
//
// 对应 `_run_install_job`。**冲突预检在最前面**：当前环境已经坏了时，
// 装新包只会让它更坏，而用户拿到的第一句话应该是「先修冲突」。
func (r *DepsJobs) RunDepsInstallJob(jobID, spec string, rt DepsRuntime) {
	defer r.Finish(jobID)
	ctx := context.Background()

	r.setProgress(jobID, depsProgress{Status: "running", Progress: 5,
		Message: "checking dependency conflicts"})

	conflicts := CheckDepsConflicts(ctx)
	if !conflicts.OK {
		r.update(jobID, func(job *DepsJob) {
			job.Status = "failed"
			job.Progress = 100
			job.Message = "dependency conflicts detected; run pip check and resolve them first"
			job.Output = conflicts.Output
		})
		return
	}
	switch {
	case conflicts.TimedOut:
		r.AppendOutput(jobID, "dependency pre-check timed out; continuing with install")
	case conflicts.Skipped && conflicts.Note != "":
		r.AppendOutput(jobID, "dependency pre-check skipped: "+conflicts.Note)
	}

	r.setProgress(jobID, depsProgress{Message: "creating pre-install snapshot", Progress: 10})
	depsSnapshotBeforeMutation(rt, r, jobID, "install:"+spec, "", time.Now())
	r.setProgress(jobID, depsProgress{Progress: 10})

	run := depsRunTool(ctx, "install", []string{spec}, DepsInstallTimeout, func(line string) {
		r.AppendOutput(jobID, line)
	})
	if !run.Ran() {
		r.failJob(jobID, run.SkippedReason)
		return
	}
	r.setProgress(jobID, depsProgress{Message: "running " + run.Tool.Kind + " install"})

	result := *run.Result
	r.setReturnCode(jobID, result.ReturnCode)
	if result.OK {
		r.setProgress(jobID, depsProgress{Status: "succeeded", Message: "installed", Progress: 100})
		r.markRestartRequired(jobID)
	} else {
		message := fmt.Sprintf("%s install exited with code %d", run.Tool.Kind, result.ReturnCode)
		if result.TimedOut {
			message = fmt.Sprintf("%s install timed out after %ds",
				run.Tool.Kind, int(DepsInstallTimeout.Seconds()))
		}
		r.failJob(jobID, message)
	}
	if result.Output != "" && !r.containsOutput(jobID, depsTailBytes(result.Output, DepsOutputTailChars)) {
		r.AppendOutput(jobID, depsTailBytes(result.Output, DepsOutputTailChars))
	}
}

// RunDepsRestoreJob 执行一次恢复作业。
//
// 对应 `_run_restore_job`。**先卸后装**：先卸掉快照里没有的包，
// 再按 `name==version` 钉版本装。反过来的话，装的过程中解析器
// 会看到「多余包还在」，依赖图与最终状态不一致。
func (r *DepsJobs) RunDepsRestoreJob(
	jobID string,
	snapshotID string,
	diff DepsRestoreDiff,
	rt DepsRuntime,
) {
	defer r.Finish(jobID)
	ctx := context.Background()

	r.setProgress(jobID, depsProgress{Status: "running", Progress: 5,
		Message: "creating pre-restore snapshot"})
	depsSnapshotBeforeMutation(rt, r, jobID,
		"restore:"+snapshotID, "pre-restore "+snapshotID, time.Now())

	extras := make([]string, 0, len(diff.Extra))
	for _, pkg := range diff.Extra {
		extras = append(extras, pkg.Name)
	}
	if len(extras) > 0 {
		r.setProgress(jobID, depsProgress{Progress: 20,
			Message: fmt.Sprintf("uninstalling %d package(s)", len(extras))})
		run := depsRunTool(ctx, "uninstall", extras, DepsUninstallTimeout, func(line string) {
			r.AppendOutput(jobID, line)
		})
		if !run.Ran() {
			r.failJob(jobID, run.SkippedReason)
			return
		}
		result := *run.Result
		if !result.OK {
			message := fmt.Sprintf("%s uninstall exited with code %d", run.Tool.Kind, result.ReturnCode)
			if result.TimedOut {
				message = fmt.Sprintf("%s uninstall timed out after %ds",
					run.Tool.Kind, int(DepsUninstallTimeout.Seconds()))
			}
			r.failJob(jobID, message)
			return
		}
	}

	pinned := make([]string, 0, len(diff.Missing)+len(diff.Changed))
	for _, pkg := range diff.Missing {
		pinned = append(pinned, pkg.Name+"=="+pkg.Version)
	}
	for _, change := range diff.Changed {
		pinned = append(pinned, change.Name+"=="+change.To)
	}
	if len(pinned) > 0 {
		r.setProgress(jobID, depsProgress{Progress: 50,
			Message: fmt.Sprintf("installing %d package(s)", len(pinned))})
		run := depsRunTool(ctx, "install", pinned, DepsRestoreInstallTimeout, func(line string) {
			r.AppendOutput(jobID, line)
		})
		if !run.Ran() {
			r.failJob(jobID, run.SkippedReason)
			return
		}
		result := *run.Result
		if !result.OK {
			message := fmt.Sprintf("%s install exited with code %d", run.Tool.Kind, result.ReturnCode)
			if result.TimedOut {
				message = fmt.Sprintf("%s install timed out after %ds",
					run.Tool.Kind, int(DepsRestoreInstallTimeout.Seconds()))
			}
			r.failJob(jobID, message)
			return
		}
	}

	r.setProgress(jobID, depsProgress{Status: "succeeded", Progress: 100,
		Message: "restored to snapshot " + snapshotID})
	r.markRestartRequired(jobID)
}

// DepsToolUnavailableError 表示当前工具不能改环境。
//
// 对应 `tool_unavailable_exception`（503 + 一段可执行的提示：
// 装 uv 或设 `CHIRON_UV_BIN`）。
type DepsToolUnavailableError struct {
	Tool   DepsTool
	Action string
}

func (e *DepsToolUnavailableError) Error() string { return DepsNoMutationToolMessage }

// depsUninstallHint 是不可用时的提示文案。
func depsUninstallHint() string {
	return "the desktop runtime venv may have been created without pip; " +
		"install uv (bundled at resources/uv/<platform>/uv) or point CHIRON_UV_BIN at it"
}

// DepsUninstallResult 是一次卸载的结果。
type DepsUninstallResult struct {
	Name            string
	Output          string
	Tool            string
	RestartRequired bool
}

// DepsToolFailure 是「工具跑了但失败」。
//
// 对应 502 那一支：`error` 加上输出尾部与工具名。
type DepsToolFailure struct {
	Message string
	Output  string
	Tool    string
}

func (e *DepsToolFailure) Error() string { return e.Message }

// UninstallDepsPackage 同步卸载一个包。
//
// 对应 `uninstall_package`。**它是同步的**（不像 install 那样开作业）：
// 卸一个包通常几秒，而把它变成作业只会让用户多轮一次接口。
//
// 名额占用用一次性 marker：Python 侧也是这么做的——它没有作业对象，
// 但需要在「预检 + 快照 + 卸载」这段时间里挡住别的任务。
func UninstallDepsPackage(ctx context.Context, jobs *DepsJobs, name string, rt DepsRuntime) (DepsUninstallResult, error) {
	tool := depsResolveTool()
	if !tool.CanMutate() {
		return DepsUninstallResult{}, &DepsToolUnavailableError{Tool: tool, Action: "uninstall"}
	}

	marker := "uninstall-" + depsRandomHex(8)
	if !jobs.Claim(marker) {
		return DepsUninstallResult{}, depsBusyError(jobs.Running())
	}
	defer jobs.Release(marker)

	// 快照失败只记日志：与作业里的处理一致。
	if _, snapshotErr := CaptureDepsSnapshot(rt, "uninstall:"+name, "", time.Now()); snapshotErr != nil {
		slog.Warn("deps pre-uninstall snapshot failed", "package", name, "error", snapshotErr)
	}

	run := depsRunTool(ctx, "uninstall", []string{name}, DepsUninstallTimeout, nil)
	if !run.Ran() {
		return DepsUninstallResult{}, &DepsToolUnavailableError{Tool: run.Tool, Action: "uninstall"}
	}
	result := *run.Result
	if !result.OK {
		message := fmt.Sprintf("%s uninstall exited with code %d", run.Tool.Kind, result.ReturnCode)
		if result.TimedOut {
			message = fmt.Sprintf("%s uninstall timed out after %ds",
				run.Tool.Kind, int(DepsUninstallTimeout.Seconds()))
		}
		return DepsUninstallResult{}, &DepsToolFailure{
			Message: message,
			Output:  depsTailBytes(RedactDepsOutput(result.Output), DepsOutputTailChars),
			Tool:    run.Tool.Kind,
		}
	}
	return DepsUninstallResult{
		Name:            name,
		Output:          depsTailBytes(result.Output, DepsOutputTailChars),
		Tool:            run.Tool.Kind,
		RestartRequired: true,
	}, nil
}

// DepsBusyError 表示已有变更任务在跑。
//
// 对应 409 + `job_id` 参数：用户能看到「谁在跑」，而不是只看到「忙」。
type DepsBusyError struct {
	JobID string
}

func (e *DepsBusyError) Error() string { return "another dependency task is already running" }

func depsBusyError(jobID string) error { return &DepsBusyError{JobID: jobID} }
