package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// execute_command：在工作区里跑一条命令。
//
// 与 Python `core.execute_command` + `sandbox.run_in_sandbox` 的对齐点：
//
//	结果形状   {exit_code, stdout, stderr, truncated}，落盘时多 stdout_log/stderr_log/log_note
//	超时       {error:"timeout", timeout:N}
//	输出上限   512 KiB；超出时头部 8 KiB + 尾部 2 KiB，并把完整输出落到
//	           `.chiron/exec/exec-<stamp>-<pid>-<kind>.log`，提示里给出相对路径
//	环境       `SandboxedEnv`：白名单变量、剔除 PYTHON* 与代理、
//	           把 HOME/TEMP 指向工作区
//
// **尚未接的一层**：操作系统级隔离（Job Object 的 CPU/内存/写入上限、
// 受限令牌）在 `internal/isolation`，本工具目前只做「环境净化 + 输出约束」。
// 对本地单机使用足够；要做多租户强隔离时需要把 isolation 接上。
const (
	// ExecuteCommandDefaultTimeout 是默认超时（秒）。
	ExecuteCommandDefaultTimeout = 30
	// ExecuteCommandMaxTimeout 是允许的最大超时（秒）。
	ExecuteCommandMaxTimeout = 120
)

// commandEnvironment 组装子进程环境，并在绑定运行时后注入受管 PATH。
//
// fail-closed：注入失败返回 error，调用方拒绝执行，而不是让命令在
// 半个环境里跑（agent 会把「环境缺东西」误读成「命令写错了」）。
func (e *Executor) commandEnvironment(extra map[string]string) (map[string]string, map[string]any, error) {
	env := e.sandboxedEnvironment(extra)
	if e.RuntimeEnv == nil {
		return env, nil, nil
	}
	injected, summary, err := e.RuntimeEnv(env, e.Root)
	if err != nil {
		return nil, nil, err
	}
	if injected != nil {
		env = injected
	}
	return env, summary, nil
}

// executeCommand 执行命令并收集输出。
func (e *Executor) executeCommand(command string, timeoutSeconds int) (map[string]any, error) {
	if strings.TrimSpace(command) == "" {
		return nil, errors.New("command is required")
	}
	timeout := timeoutSeconds
	if timeout <= 0 {
		timeout = ExecuteCommandDefaultTimeout
	}
	if timeout > ExecuteCommandMaxTimeout {
		timeout = ExecuteCommandMaxTimeout
	}

	name, args := shellCommand(command)

	finalEnv, runtimeSummary, envErr := e.commandEnvironment(nil)
	if envErr != nil {
		// fail-closed（R2）：注入失败就不执行命令。
		// 让命令在半个环境里跑，agent 只会把「环境缺东西」读成「命令写错了」。
		return map[string]any{
			"error":            "runtime unavailable: " + envErr.Error(),
			"runtime_required": true,
		}, nil
	}
	run := isolation.RunSandboxed(isolation.SandboxRunOptions{
		Argv:       append([]string{name}, args...),
		Cwd:        e.Root,
		Env:        finalEnv,
		Timeout:    time.Duration(timeout) * time.Second,
		MaxOutput:  1 << 20,
		Level:      e.SandboxLevel,
		AllowWrite: e.SandboxAllowWrite,
	})
	sandboxInfo := map[string]any{
		"level":   string(run.Level),
		"pid":     run.PID,
		"network": run.Network,
	}
	if len(run.Degraded) > 0 {
		sandboxInfo["degraded"] = run.Degraded
	}
	if !run.Started() {
		return map[string]any{"error": run.SpawnError, "sandbox": sandboxInfo}, nil
	}
	if run.ExitCode != nil && *run.ExitCode == 124 {
		return map[string]any{"error": "timeout", "timeout": timeout, "sandbox": sandboxInfo}, nil
	}
	exitCode := 0
	if run.ExitCode != nil {
		exitCode = *run.ExitCode
	}

	stamp := FormatExecuteOffloadStamp(time.Now())
	pid := run.PID
	folder := filepath.Join(e.Root, filepath.FromSlash(ExecOffloadDir))
	writeLog := func(kind string, payload []byte) (string, error) {
		if mkErr := os.MkdirAll(folder, 0o755); mkErr != nil {
			return "", mkErr
		}
		fileName := BuildExecuteOffloadFileName(stamp, pid, kind, func(candidate string) bool {
			_, statErr := os.Stat(filepath.Join(folder, candidate))
			return statErr == nil
		})
		if writeErr := os.WriteFile(filepath.Join(folder, fileName), payload, 0o644); writeErr != nil {
			return "", writeErr
		}
		return FormatExecuteOffloadRelativePath(fileName), nil
	}

	outOffload := OffloadExecuteOutput(run.Stdout, "stdout", stamp, pid, writeLog)
	errOffload := OffloadExecuteOutput(run.Stderr, "stderr", stamp, pid, writeLog)

	// 落盘目录按 mtime 保留最近 40 个，避免长会话堆满。
	PruneExecuteLogs(folder, ExecOffloadKeep)

	payload := map[string]any{
		"exit_code": exitCode,
		"stdout":    outOffload.Text,
		"stderr":    errOffload.Text,
		"truncated": outOffload.Truncated || errOffload.Truncated,
		"sandbox":   sandboxInfo,
	}
	AttachExecuteLogPaths(payload, outOffload.RelPath, errOffload.RelPath)
	// R6：把「实际用了哪个解释器 / 哪个 profile」回灌给 agent。
	// 没有它，`ModuleNotFoundError` 无法区分「没装」与「装到另一个 venv」。
	if len(runtimeSummary) > 0 {
		payload["runtime"] = runtimeSummary
	}
	return payload, nil
}

// shellCommand 返回平台 shell 的调用方式（与 internal/sandbox 保持一致）。
func shellCommand(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/c", command}
	}
	return "sh", []string{"-c", command}
}

// environMap 把 os.Environ 转成 map（SandboxedEnv 的输入形态）。
func environMap() map[string]string {
	out := make(map[string]string, 64)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		out[key] = value
	}
	return out
}

// envMapToSlice 把 map 转回 KEY=VALUE 列表（exec.Cmd 要的形式）。
func envMapToSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

// executeCommandSummary 生成一行可读摘要（供日志/诊断复用）。
func executeCommandSummary(payload map[string]any) string {
	if errText, ok := payload["error"].(string); ok && errText != "" {
		return "执行失败：" + errText
	}
	exitCode, _ := payload["exit_code"].(int)
	truncated, _ := payload["truncated"].(bool)
	note := ""
	if truncated {
		note = "（输出已截断）"
	}
	return "exit=" + strconv.Itoa(exitCode) + note
}

// formatExecuteCommandResult 是给人类看的多行描述（排障用）。
func formatExecuteCommandResult(payload map[string]any) string {
	var b strings.Builder
	b.WriteString(executeCommandSummary(payload))
	if logPath, ok := payload["stdout_log"].(string); ok && logPath != "" {
		b.WriteString(fmt.Sprintf("\nstdout 落盘：%s", logPath))
	}
	if logPath, ok := payload["stderr_log"].(string); ok && logPath != "" {
		b.WriteString(fmt.Sprintf("\nstderr 落盘：%s", logPath))
	}
	return b.String()
}
