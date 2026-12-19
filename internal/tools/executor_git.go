package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// git 类工具：`git_status` / `git_diff` / `git_log` / `git_commit` / `git_branch`。
//
// 与 Python `git_tools.py` 的对齐点：
//
//	结果形状   status → {exit_code,count,files[{status,path}],raw}
//	           diff   → {exit_code,diff,staged}
//	           log    → {exit_code,count,commits[{hash,message}]}
//	           commit → {exit_code,message,output}
//	           branch → {exit_code,current,branches}
//	超时       {error:"timeout", timeout:N}
//	仓库校验   `git rev-parse --show-toplevel` 必须等于工作区根，
//	           否则返回 {error:"git repository root does not match workspace: X != Y"}
//
// 安全性上有一条 Python 没有显式写在工具里、但必须有的约束：
// **工作目录固定为工作区根**，且用 `-c safe.directory=<root>` 绕开
// 「dubious ownership」——否则在用户机器上 git 会因属主不一致直接拒绝执行。
const (
	// GitDefaultTimeout 是单次 git 调用的超时。
	GitDefaultTimeout = 30 * time.Second
	// GitLogDefaultLimit 是默认提交条数。
	GitLogDefaultLimit = 10
)

// gitResult 是一次 git 调用的原始产物。
type gitResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// runGit 在工作区根执行 git。
func (e *Executor) runGit(args ...string) (gitResult, map[string]any) {
	full := append([]string{"-c", "safe.directory=" + e.Root}, args...)
	ctx, cancel := context.WithTimeout(context.Background(), GitDefaultTimeout)
	defer cancel()

	cmd := execwin.Hide(exec.CommandContext(ctx, "git", full...))
	cmd.Dir = e.Root
	cmd.WaitDelay = 5 * time.Second
	// 禁掉分页器与交互提示：非交互进程里它们会让命令挂住。
	cmd.Env = append(cmd.Environ(),
		"GIT_PAGER=cat", "PAGER=cat", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return gitResult{}, map[string]any{
			"error":   "timeout",
			"timeout": int(GitDefaultTimeout / time.Second),
		}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return gitResult{}, map[string]any{"error": "git process unavailable: " + err.Error()}
		}
	}
	return gitResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: cmd.ProcessState.ExitCode(),
	}, nil
}

// ensureRepo 校验工作区确实是 git 仓库根。
//
// 不是仓库、或仓库根与工作区不一致时返回错误结果；通过返回 nil。
func (e *Executor) ensureRepo() map[string]any {
	result, failure := e.runGit("rev-parse", "--show-toplevel")
	if failure != nil {
		return failure
	}
	if result.ExitCode != 0 {
		message := strings.TrimSpace(result.Stderr)
		if message == "" {
			message = "unknown git error"
		}
		return map[string]any{"error": "git repository probe failed: " + message}
	}
	top := strings.TrimSpace(result.Stdout)
	if top == "" {
		return map[string]any{"error": "git repository probe failed: invalid repository root"}
	}
	resolvedTop, err := filepath.Abs(top)
	if err != nil {
		return map[string]any{"error": "git repository probe failed: invalid repository root"}
	}
	if !samePath(resolvedTop, e.Root) {
		return map[string]any{
			"error": fmt.Sprintf("git repository root does not match workspace: %s != %s",
				filepathSlash(resolvedTop), filepathSlash(e.Root)),
		}
	}
	return nil
}

// samePath 比较两个绝对路径（Windows 下大小写不敏感）。
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// gitStatus 对应 `git_status`。
func (e *Executor) gitStatus() (map[string]any, error) {
	if failure := e.ensureRepo(); failure != nil {
		return failure, nil
	}
	result, failure := e.runGit("status", "--porcelain")
	if failure != nil {
		return failure, nil
	}
	files := make([]map[string]any, 0)
	for _, line := range splitLines(result.Stdout) {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" || len(line) < 4 {
			continue
		}
		files = append(files, map[string]any{
			"status": strings.TrimSpace(line[:2]),
			"path":   line[3:],
		})
	}
	return map[string]any{
		"exit_code": result.ExitCode,
		"count":     len(files),
		"files":     files,
		"raw":       strings.TrimSpace(result.Stdout),
	}, nil
}

// gitDiff 对应 `git_diff`。
func (e *Executor) gitDiff(staged bool) (map[string]any, error) {
	if failure := e.ensureRepo(); failure != nil {
		return failure, nil
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv"}
	if staged {
		args = append(args, "--cached")
	}
	result, failure := e.runGit(args...)
	if failure != nil {
		return failure, nil
	}
	return map[string]any{
		"exit_code": result.ExitCode,
		"diff":      result.Stdout,
		"staged":    staged,
	}, nil
}

// gitLog 对应 `git_log`。
func (e *Executor) gitLog(limit int) (map[string]any, error) {
	if failure := e.ensureRepo(); failure != nil {
		return failure, nil
	}
	if limit <= 0 {
		limit = GitLogDefaultLimit
	}
	result, failure := e.runGit("log", "--oneline", fmt.Sprintf("-%d", limit))
	if failure != nil {
		return failure, nil
	}
	commits := make([]map[string]any, 0)
	for _, line := range splitLines(result.Stdout) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		hash, message, _ := strings.Cut(line, " ")
		commits = append(commits, map[string]any{"hash": hash, "message": message})
	}
	return map[string]any{
		"exit_code": result.ExitCode,
		"count":     len(commits),
		"commits":   commits,
	}, nil
}

// gitCommit 对应 `git_commit`：先 `add -A` 再 `commit -m`。
func (e *Executor) gitCommit(message string) (map[string]any, error) {
	if failure := e.ensureRepo(); failure != nil {
		return failure, nil
	}
	stage, failure := e.runGit("add", "-A")
	if failure != nil {
		return failure, nil
	}
	if stage.ExitCode != 0 {
		return map[string]any{
			"error":     strings.TrimSpace(stage.Stderr),
			"exit_code": stage.ExitCode,
		}, nil
	}
	result, failure := e.runGit("commit", "-m", message)
	if failure != nil {
		return failure, nil
	}
	return map[string]any{
		"exit_code": result.ExitCode,
		"message":   message,
		"output":    strings.TrimSpace(result.Stdout + result.Stderr),
	}, nil
}

// gitBranch 对应 `git_branch`。
func (e *Executor) gitBranch() (map[string]any, error) {
	if failure := e.ensureRepo(); failure != nil {
		return failure, nil
	}
	result, failure := e.runGit("branch")
	if failure != nil {
		return failure, nil
	}
	branches := make([]string, 0)
	current := ""
	for _, line := range splitLines(result.Stdout) {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if strings.HasPrefix(name, "* ") {
			name = strings.TrimSpace(name[2:])
			current = name
		}
		branches = append(branches, name)
	}
	return map[string]any{
		"exit_code": result.ExitCode,
		"current":   current,
		"branches":  branches,
	}, nil
}
