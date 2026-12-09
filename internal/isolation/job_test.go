package isolation

import (
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestDefaultLimitsMatchSource(t *testing.T) {
	limits := DefaultLimits()
	if limits.MemoryBytes != 512*1024*1024 {
		t.Fatalf("内存上限应为 512MiB，实际 %d", limits.MemoryBytes)
	}
	if limits.CPUSeconds != 60 {
		t.Fatalf("CPU 上限应为 60 秒，实际 %d", limits.CPUSeconds)
	}
	if limits.ActiveProcesses != 16 {
		t.Fatalf("进程数上限应为 16，实际 %d", limits.ActiveProcesses)
	}
}

func TestOpenJobOnUnsupportedPlatform(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上走 TestJobLifecycle")
	}
	if _, err := OpenJob(DefaultLimits()); err == nil {
		t.Fatal("非 Windows 平台上 OpenJob 必须失败，不能假装有沙箱能力")
	}
}

func TestJobLifecycle(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Job Object 只在 Windows 上存在")
	}

	job, err := OpenJob(DefaultLimits())
	if err != nil {
		t.Fatalf("OpenJob 失败：%v", err)
	}
	defer func() { _ = job.Close() }()

	if got := job.Assigned(); len(got) != 0 {
		t.Fatalf("新建作业不应有已接纳进程，实际 %v", got)
	}

	// 起一个长命子进程再收进作业：验证 Assign 真的能用。
	cmd := exec.Command("cmd", "/c", "ping -n 30 127.0.0.1 > nul")
	if err := cmd.Start(); err != nil {
		t.Fatalf("起子进程失败：%v", err)
	}
	pid := cmd.Process.Pid
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	if err := job.Assign(pid); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("Assign(%d) 失败：%v", pid, err)
	}
	if got := job.Assigned(); len(got) != 1 || got[0] != pid {
		t.Fatalf("Assigned 应记录 %d，实际 %v", pid, got)
	}

	// Close 触发 KILL_ON_JOB_CLOSE：子进程应当被杀掉，Wait 必须返回。
	if err := job.Close(); err != nil {
		t.Fatalf("Close 失败：%v", err)
	}

	select {
	case <-waitErr:
		// 进程已终止，符合 KILL_ON_JOB_CLOSE 语义。
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("Close 之后子进程仍未被杀掉——KILL_ON_JOB_CLOSE 没生效")
	}

	// 幂等
	if err := job.Close(); err != nil {
		t.Fatalf("重复 Close 应返回 nil，实际 %v", err)
	}
}

func TestAssignAfterClose(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Job Object 只在 Windows 上存在")
	}

	job, err := OpenJob(ResourceLimits{})
	if err != nil {
		t.Fatalf("OpenJob 失败：%v", err)
	}
	if err := job.Close(); err != nil {
		t.Fatalf("Close 失败：%v", err)
	}
	if err := job.Assign(1); err == nil {
		t.Fatal("作业关闭后 Assign 必须失败")
	}
}

// 零限制表示「不施加这一项」，仍要能建起来（对应源实现里那三个 `if` 分支都不进）。
func TestOpenJobWithoutLimits(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Job Object 只在 Windows 上存在")
	}
	job, err := OpenJob(ResourceLimits{})
	if err != nil {
		t.Fatalf("无限制时 OpenJob 失败：%v", err)
	}
	if err := job.Close(); err != nil {
		t.Fatalf("Close 失败：%v", err)
	}
}
