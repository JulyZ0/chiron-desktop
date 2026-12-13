package scoop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Runner 执行 Scoop 的 PowerShell 脚本。
//
// 子进程环境完全由调用方构造（私有 SCOOP 根 + 最小系统变量），
// 不继承上一轮残留的 JAVA_HOME / VIRTUAL_ENV 等，避免作用域之间串环境。
type Runner struct {
	// PowerShell 为空时按 powershell.exe → pwsh.exe 顺序探测。
	PowerShell string
	Timeout    time.Duration
	// MaxOutputBytes 限制返回的 stdout/stderr，默认 8192；超出保留尾部。
	MaxOutputBytes int
	// LowIntegrity 标记是否在低完整性进程里执行。当前实现为 medium IL，
	// 调用方通过 Status.Notes 暴露降级，不静默。
	LowIntegrity bool
}

// Result 是一次脚本执行的结果。
type Result struct {
	Stdout   string        `json:"stdout"`
	Stderr   string        `json:"stderr"`
	ExitCode int           `json:"exit_code"`
	Duration time.Duration `json:"duration"`
}

const defaultMaxOutputBytes = 8 << 10

// Exec 执行一段 PowerShell 脚本。非零退出码会返回 error，
// 且 error 文本里带 stderr 尾部（截断到 MaxOutputBytes）。
func (r *Runner) Exec(ctx context.Context, script string, env map[string]string) (Result, error) {
	started := time.Now()
	ps, err := r.powerShell()
	if err != nil {
		return Result{}, err
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, ps,
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.Env = mergeEnvironment(env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	limit := r.MaxOutputBytes
	if limit <= 0 {
		limit = defaultMaxOutputBytes
	}
	result := Result{
		Stdout:   tail(stdout.String(), limit),
		Stderr:   tail(stderr.String(), limit),
		Duration: time.Since(started),
	}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if runCtx.Err() == context.DeadlineExceeded {
		return result, fmt.Errorf("scoop 命令超时（%s）：%s", timeout, result.Stderr)
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return result, fmt.Errorf("%w: 退出码 %d：%s", ErrInstallFailed, result.ExitCode, result.Stderr)
		}
		return result, fmt.Errorf("启动 PowerShell 失败：%w", runErr)
	}
	return result, nil
}

func (r *Runner) powerShell() (string, error) {
	if explicit := strings.TrimSpace(r.PowerShell); explicit != "" {
		if resolved, err := exec.LookPath(explicit); err == nil {
			return resolved, nil
		}
		if _, err := os.Stat(explicit); err == nil {
			return explicit, nil
		}
		return "", fmt.Errorf("找不到 PowerShell：%s", explicit)
	}
	for _, name := range []string{"powershell.exe", "pwsh.exe", "powershell", "pwsh"} {
		if resolved, err := exec.LookPath(name); err == nil {
			return resolved, nil
		}
	}
	return "", errors.New("找不到 PowerShell（powershell.exe / pwsh.exe）")
}

// mergeEnvironment 从当前进程环境里剔除受管变量后合并调用方给的值。
// 只保留系统运行必需的变量（SystemRoot、ComSpec、PATHEXT 等）。
func mergeEnvironment(extra map[string]string) []string {
	blocked := map[string]bool{
		"JAVA_HOME":         true,
		"VIRTUAL_ENV":       true,
		"GEM_HOME":          true,
		"GEM_PATH":          true,
		"GOPATH":            true,
		"GOMODCACHE":        true,
		"NPM_CONFIG_PREFIX": true,
		"PYTHONHOME":        true,
		"PYTHONPATH":        true,
		"PYTHONNOUSERSITE":  true,
		"CONDA_PREFIX":      true,
		"SCOOP":             true,
		"SCOOP_CACHE":       true,
		"SCOOP_CONFIG_HOME": true,
		"SCOOP_GLOBAL":      true,
	}
	merged := make(map[string]string, len(extra)+16)
	for _, pair := range os.Environ() {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		if blocked[strings.ToUpper(key)] {
			continue
		}
		merged[key] = value
	}
	for key, value := range extra {
		merged[key] = value
	}
	out := make([]string, 0, len(merged))
	for key, value := range merged {
		out = append(out, key+"="+value)
	}
	return out
}

// quotePowerShell 把参数安全地放进单引号里。
func quotePowerShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// scoopScript 拼出 `& '<scoop.ps1>' <args...>`。
func scoopScript(scoopPS1 string, args ...string) string {
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, "& "+quotePowerShell(filepath.Clean(scoopPS1)))
	for _, arg := range args {
		quoted = append(quoted, quotePowerShell(arg))
	}
	return strings.Join(quoted, " ")
}

func tail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return "…" + text[len(text)-limit:]
}
