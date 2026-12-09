package tools

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// 后台任务的常量。对应 job_runner.py:15-19。
const (
	// JobResultTTL 是任务结果的存活时间（24 小时）。
	JobResultTTL = 24 * 3600
	// JobKillTTL 是 kill 标记的存活时间（120 秒）。
	//
	// 120 秒：够覆盖最长的一次轮询间隔与进程退出时间。
	// 太长会让一个陈旧标记杀掉后来的同名任务。
	JobKillTTL = 120
	// KillPollInterval 是轮询 kill 标记的间隔（秒）。
	//
	// 0.5 秒：用户点了取消之后半秒内进程会被杀。再密会增加
	// Redis 压力，再疏会让取消显得迟钝。
	KillPollInterval = 0.5
	// JobTimeout 是任务的默认超时（1 小时）。
	JobTimeout = 3600
	// JobMaxOutputBytes 是输出上限（8MB）。
	//
	// 8MB：再大就不是「工具输出」而是数据了，应该走文件。
	JobMaxOutputBytes = 8 << 20
)

// 任务的状态。对应 _write_meta / _write_result 里的 status 值。
const (
	// JobStatusRunning 表示运行中。
	JobStatusRunning = "running"
	// JobStatusCompleted 表示正常完成。
	JobStatusCompleted = "completed"
	// JobStatusFailed 表示失败。
	JobStatusFailed = "failed"
	// JobStatusCancelled 表示被取消。
	JobStatusCancelled = "cancelled"
	// JobStatusBlocked 表示被策略拦截。
	JobStatusBlocked = "blocked"
)

// 任务的键前缀。
const (
	JobMetaKeyPrefix   = "job:meta:"
	JobResultKeyPrefix = "job:result:"
	JobKillKeyPrefix   = "job:kill:"
)

// JobMetaKey 返回任务元信息的键。
func JobMetaKey(jobID string) string {
	return JobMetaKeyPrefix + jobID
}

// JobResultKey 返回任务结果的键。
func JobResultKey(jobID string) string {
	return JobResultKeyPrefix + jobID
}

// JobKillKey 返回任务 kill 标记的键。
func JobKillKey(jobID string) string {
	return JobKillKeyPrefix + jobID
}

// ShellArgv 返回执行命令的 shell 前缀。
//
// 对应 _shell_cmd。ShellCommand 这个名字已被 shell.go 的结构体占用。Windows 用 COMSPEC（通常是 cmd.exe），
// 其他平台用 SHELL（通常是 /bin/bash）。
//
// **用环境变量而不是硬编码**：容器里的 shell 路径经常不是默认值。
func ShellArgv() []string {
	if runtime.GOOS == "windows" {
		shell := os.Getenv("COMSPEC")
		if shell == "" {
			shell = "cmd.exe"
		}
		return []string{shell, "/c"}
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}
	return []string{shell, "-c"}
}

// KillFlagSet 判断一个值是否表示「已请求取消」。
//
// 对应 `v in (b"1", "1", 1)`。要处理三种形态：
// 字节（Redis 原始返回）、字符串、整数。
func KillFlagSet(value any) bool {
	switch typed := value.(type) {
	case []byte:
		return string(typed) == "1"
	case string:
		return typed == "1"
	case int:
		return typed == 1
	case int64:
		return typed == 1
	default:
		return false
	}
}

// OverflowMessage 返回输出溢出的提示。
//
// 对应 `f"\n[output exceeded {JOB_MAX_OUTPUT_BYTES} bytes; process killed]"`。
func OverflowMessage(limitBytes int) string {
	if limitBytes <= 0 {
		limitBytes = JobMaxOutputBytes
	}
	return fmt.Sprintf("\n[output exceeded %d bytes; process killed]", limitBytes)
}

// TimeoutMessage 返回超时的提示。
//
// 对应 `f"[timed out after {timeout}s]"`。
func TimeoutMessage(timeoutSeconds float64) string {
	return fmt.Sprintf("[timed out after %gs]", timeoutSeconds)
}

// BlockedMessage 返回被拦截的提示。
//
// 对应 `f"[blocked: {blocked_reason}] command not allowed in sandbox"`。
func BlockedMessage(reason string) string {
	return fmt.Sprintf("[blocked: %s] command not allowed in sandbox", reason)
}

// IsolationUnavailableMessage 返回隔离不可用的提示。
//
// 对应 `f"[blocked: isolation unavailable] {exc}"`。
func IsolationUnavailableMessage(err error) string {
	if err == nil {
		return "[blocked: isolation unavailable]"
	}
	return fmt.Sprintf("[blocked: isolation unavailable] %v", err)
}

// JobResult 是一次任务执行的结果。对应 execute_tool_job 的返回。
type JobResult struct {
	JobID    string
	Status   string
	Output   string
	ExitCode int
}

// Dict 转成对外字典。
func (r JobResult) Dict() map[string]any {
	return map[string]any{
		"job_id":    r.JobID,
		"status":    r.Status,
		"output":    r.Output,
		"exit_code": r.ExitCode,
	}
}

// BlockedResult 构造一个被拦截的结果。
//
// 对应两处 blocked 分支。**退出码用 -1**：不是正常的进程退出，
// 用 -1 与「程序自己返回 -1」区分不开，但那种情况极少。
func BlockedResult(jobID, reason string, isolationError bool) JobResult {
	message := BlockedMessage(reason)
	if isolationError {
		message = "[blocked: isolation unavailable] " + reason
	}
	return JobResult{
		JobID:    jobID,
		Status:   JobStatusBlocked,
		Output:   message,
		ExitCode: -1,
	}
}

// ClassifyJobOutcome 判定任务的最终状态。
//
// 对应 execute_tool_job 里 try 块尾部的状态判定。**顺序有意义**：
//
//  1. 超时 → failed（即使输出溢出了，超时是更根本的原因）
//  2. 溢出 → failed（进程被杀，输出不完整）
//  3. **退出码 < 0 且有 kill 标记 → cancelled**
//  4. 退出码 != 0 → failed
//  5. 其余 → completed
//
// 第 3 条的判据是「退出码 < 0」：POSIX 里负退出码表示被信号终止，
// 而正常退出码不可能是负数。**只看 kill 标记不够**：标记可能
// 是上一次运行残留的。
func ClassifyJobOutcome(exitCode int, killed, overflowed, timedOut bool) string {
	switch {
	case timedOut:
		return JobStatusFailed
	case overflowed:
		return JobStatusFailed
	case exitCode < 0 && killed:
		return JobStatusCancelled
	case exitCode != 0:
		return JobStatusFailed
	default:
		return JobStatusCompleted
	}
}

// AuditOutcomeFor 把任务状态映射成审计结果码。
//
// 对应 execute_tool_job 尾部的 outcome 判定。
// **timed_out 优先于 status**：超时的任务是 timeout，
// 不是「一个失败的 completed」。
func AuditOutcomeFor(status string, timedOut bool) string {
	if timedOut {
		return ExecOutcomeTimeout
	}
	switch status {
	case JobStatusCancelled:
		return ExecOutcomeCancelled
	case JobStatusCompleted:
		return ExecOutcomeOK
	case JobStatusBlocked:
		return ExecOutcomeBlocked
	default:
		return ExecOutcomeError
	}
}

// AuditReasonFor 返回审计里要记的原因。
//
// 对应 `reason=(output[:200] if outcome in (ERROR, TIMEOUT) else None)`。
// **只有失败与超时记原因**：成功的任务不需要原因，
// 记了只会让日志变长。
func AuditReasonFor(outcome, output string) string {
	if outcome != ExecOutcomeError && outcome != ExecOutcomeTimeout {
		return ""
	}
	return truncateRunes(output, 200)
}

// truncateRunes 按 rune 截断。
func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ReadChunkSize 是读取进程输出的块大小。
//
// 64KB：够大以摊薄系统调用，够小以免单次读取占用太多内存。
const ReadChunkSize = 64 * 1024

// CapOutput 模拟有上限的输出读取。
//
// 对应 _communicate_capped 的核心逻辑（不含进程管理）。
// 逐块累加，超限就停并标记溢出。
//
// 返回 (保留的内容, 是否溢出)。
func CapOutput(chunks [][]byte, limit int) ([]byte, bool) {
	if limit <= 0 {
		limit = JobMaxOutputBytes
	}

	total := 0
	out := make([]byte, 0, limit)

	for _, chunk := range chunks {
		remain := limit - total
		if remain <= 0 {
			return out, true
		}
		if len(chunk) > remain {
			out = append(out, chunk[:remain]...)
			return out, true
		}
		out = append(out, chunk...)
		total += len(chunk)
	}
	return out, false
}

// ReadCapped 从 reader 读有上限的内容。
//
// 返回 (内容, 是否溢出)。
func ReadCapped(reader interface{ Read([]byte) (int, error) }, limit int) ([]byte, bool) {
	if limit <= 0 {
		limit = JobMaxOutputBytes
	}

	buffer := make([]byte, ReadChunkSize)
	out := make([]byte, 0, limit)
	total := 0

	for {
		read, err := reader.Read(buffer)
		if read > 0 {
			remain := limit - total
			if remain <= 0 {
				return out, true
			}
			if read > remain {
				out = append(out, buffer[:remain]...)
				return out, true
			}
			out = append(out, buffer[:read]...)
			total += read
		}
		if err != nil {
			return out, false
		}
	}
}

// FormatJobSummary 返回任务结果的一行摘要。
func FormatJobSummary(result JobResult) string {
	output := result.Output
	if len([]rune(output)) > 80 {
		output = truncateRunes(output, 80) + "…"
	}
	return fmt.Sprintf("%s [%s] exit=%d %s",
		result.JobID, result.Status, result.ExitCode,
		strings.ReplaceAll(output, "\n", " "))
}
