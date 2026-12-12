package stack

import "github.com/JulyZ0/chiron-desktop/internal/isolation"

// attachKillOnCloseLease 把子进程收进一个 KILL_ON_JOB_CLOSE 的作业对象。
//
// 这是父进程崩溃时的兜底：正常退出会调用 Stop；崩溃/被强杀时 Stop 不会
// 执行，但进程退出会关闭 job 句柄，操作系统随即杀掉作业内的全部子进程
// （PG/Redis 不会变成孤儿）。
//
// 非 Windows 或系统拒绝（例如作业嵌套限制）时返回 nil，回退到显式 Stop。
func attachKillOnCloseLease(pid int) *isolation.Job {
	job, err := isolation.OpenJob(isolation.ResourceLimits{})
	if err != nil {
		return nil
	}
	if err := job.Assign(pid); err != nil {
		_ = job.Close()
		return nil
	}
	return job
}
