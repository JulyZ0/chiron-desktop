package isolation

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRequireOrRaiseAcceptsHealthyDecision(t *testing.T) {
	decision := IsolationDecision{Requested: LevelLowIL, Effective: LevelLowIL}
	if err := RequireOrRaise(decision); err != nil {
		t.Fatalf("健康决策不应被拒：%v", err)
	}
}

// 没有隔离时无论如何都拒绝——ALLOW_DOWNGRADE 不影响这一条。
func TestRequireOrRaiseRejectsNoIsolation(t *testing.T) {
	t.Setenv(AllowDowngradeEnv, "true") // 即使允许降级也要拒
	decision := IsolationDecision{
		Requested:    LevelLowIL,
		Effective:    LevelNone,
		BelowFloor:   true,
		UserSelected: false,
	}
	err := RequireOrRaise(decision)
	if err == nil {
		t.Fatal("没有隔离时必须拒绝，即使 ALLOW_DOWNGRADE=true")
	}
	if !strings.Contains(err.Error(), "不放宽") {
		t.Fatalf("错误信息应解释开关的边界，实际：%v", err)
	}
}

// 用户显式选择的低档位不算「没有隔离」，但降级仍受开关约束。
func TestRequireOrRaiseAllowsUserSelected(t *testing.T) {
	t.Setenv(AllowDowngradeEnv, "")
	decision := IsolationDecision{
		Requested:    LevelNone,
		Effective:    LevelNone,
		BelowFloor:   true,
		UserSelected: true,
	}
	// 用户显式选择 + 没有降级（requested == effective）→ 放行
	if err := RequireOrRaise(decision); err != nil {
		t.Fatalf("用户显式选择应放行：%v", err)
	}
}

// 降级但仍有隔离时，取决于 ALLOW_DOWNGRADE。
func TestRequireOrRaiseDegradedGate(t *testing.T) {
	decision := IsolationDecision{
		Requested:  LevelLowIL,
		Effective:  LevelJob,
		Reasons:    []string{"低完整性不可设"},
		BelowFloor: false,
	}

	t.Setenv(AllowDowngradeEnv, "")
	if err := RequireOrRaise(decision); err == nil {
		t.Fatal("未允许降级时应拒绝")
	}

	t.Setenv(AllowDowngradeEnv, "true")
	if err := RequireOrRaise(decision); err != nil {
		t.Fatalf("允许降级后应放行：%v", err)
	}
}

func TestApplyInChildSkipsBelowLowIL(t *testing.T) {
	// job / none 档位不需要降完整性：直接返回 nil。
	for _, level := range []Level{LevelNone, LevelJob} {
		if err := ApplyInChild(level); err != nil {
			t.Fatalf("%s 档位不应错误：%v", level, err)
		}
	}
}

func TestApplyInChildOnNonWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("这条断言非 Windows 行为")
	}
	// 非 Windows 上没有完整性级别，返回 nil（与源实现的 `not win.IS_WINDOWS` 分支一致）。
	if err := ApplyInChild(LevelLowIL); err != nil {
		t.Fatalf("非 Windows 上应为 no-op，实际 %v", err)
	}
}

func TestResourceLimitsConstants(t *testing.T) {
	// 与 __init__.py:337-348 逐字一致。CPU 给 0 是刻意的：命令/会话的耗时取决于
	// 用户输入，硬上限会误杀正常任务。
	if CommandLimits.MemoryBytes != 2*1024*1024*1024 {
		t.Fatalf("CommandLimits 内存应为 2GiB，实际 %d", CommandLimits.MemoryBytes)
	}
	if CommandLimits.CPUSeconds != 0 {
		t.Fatalf("CommandLimits 不限 CPU 时间，实际 %d", CommandLimits.CPUSeconds)
	}
	if CommandLimits.ActiveProcesses != 64 {
		t.Fatalf("CommandLimits 进程数应为 64，实际 %d", CommandLimits.ActiveProcesses)
	}
	if ShellLimits.MemoryBytes != 4*1024*1024*1024 {
		t.Fatalf("ShellLimits 内存应为 4GiB，实际 %d", ShellLimits.MemoryBytes)
	}
	if ShellLimits.ActiveProcesses != 64 {
		t.Fatalf("ShellLimits 进程数应为 64，实际 %d", ShellLimits.ActiveProcesses)
	}
}

func TestWrapProcessRespectsLevel(t *testing.T) {
	// 低于 job 档位时不应挂 Job：返回 nil 表示「这次没有资源隔离」。
	for _, level := range []Level{LevelNone} {
		decision := IsolationDecision{Requested: level, Effective: level}
		if job := WrapProcess(decision, os.Getpid(), CommandLimits); job != nil {
			_ = job.Close()
			t.Fatalf("%s 档位不应挂 Job", level)
		}
	}
}

// 挂到**子进程**上，不挂自己：给测试进程本身挂内存限制会让后续用例
// 在分配到一半时被系统掐掉，表现为「测试诡异中断」而不是失败。
func TestAttachJobOnChildProcess(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Job Object 只在 Windows 上")
	}
	cmd := exec.Command("cmd", "/c", "ping -n 20 127.0.0.1 > nul")
	if err := cmd.Start(); err != nil {
		t.Skipf("起子进程失败：%v", err)
	}
	pid := cmd.Process.Pid
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	job := AttachJob(pid, ResourceLimits{MemoryBytes: 1 << 30})
	if job == nil {
		_ = cmd.Process.Kill()
		t.Skip("无法给子进程挂 Job")
	}
	if got := job.Assigned(); len(got) != 1 || got[0] != pid {
		_ = job.Close()
		t.Fatalf("应记录子进程 pid %d，实际 %v", pid, got)
	}
	// Close 触发 KILL_ON_JOB_CLOSE：子进程应当结束。
	if err := job.Close(); err != nil {
		t.Fatalf("Close 失败：%v", err)
	}
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("Close 后子进程仍存活")
	}
}

func TestAttachJobRejectsBadPID(t *testing.T) {
	if AttachJob(0, DefaultLimits()) != nil {
		t.Fatal("pid=0 应返回 nil")
	}
}

// 工作区打标：Settings 失败时整套流程的每一步都要给明确原因。
func TestEnsureWorkspaceLowLabelCreatesDir(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("完整性标签只在 Windows 上")
	}
	ResetWorkspaceLabelsForTest()
	t.Cleanup(ResetWorkspaceLabelsForTest)

	dir := filepath.Join(t.TempDir(), "sandbox-workspace")
	err := EnsureWorkspaceLowLabel(dir)
	if err != nil {
		t.Skipf("打标失败（可能权限不足）：%v", err)
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Fatalf("目录应被创建：%v", statErr)
	}
	if !WorkspaceLabeled(dir) {
		t.Fatal("成功后应记入已打标集合")
	}

	// 幂等：第二次直接命中缓存。
	if err := EnsureWorkspaceLowLabel(dir); err != nil {
		t.Fatalf("重复打标失败：%v", err)
	}
}

func TestEnsureWorkspaceLowLabelRejectsEmpty(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	if err := EnsureWorkspaceLowLabel(""); err == nil {
		t.Fatal("空路径必须报错")
	}
}
