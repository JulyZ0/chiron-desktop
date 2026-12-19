//go:build windows

package isolation

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// RunSandboxed 按 ResolveLevel 的决策执行一次命令。
//
// 降级链是显式的：AppContainer 启动失败 → 低完整性 → Job Object。每一次降级
// 都写进 Degraded，绝不静默换级。拒绝系统目录/盘根发生在启动之前，失败时
// 返回 sandbox.denied_*，不会先执行再收拾。
func RunSandboxed(opts SandboxRunOptions) SandboxRunResult {
	if opts.MaxOutput <= 0 {
		opts.MaxOutput = 1_000_000
	}
	decision := ResolveLevel(opts.Level)
	res := SandboxRunResult{
		Level:    decision.Effective,
		Degraded: append([]string(nil), decision.Reasons...),
		Network:  "not_enforced",
	}
	if len(opts.Argv) == 0 {
		res.SpawnError = "sandbox.spawn_failed: empty argv"
		return res
	}
	if strings.TrimSpace(opts.Cwd) == "" {
		opts.Cwd, _ = os.Getwd()
	}
	if opts.Env == nil {
		opts.Env = environFromOS()
	}
	if msg := deniedSystemPath(opts.Cwd); msg != "" {
		res.SpawnError = "sandbox.denied_cwd: " + msg
		return res
	}
	for _, dir := range opts.AllowWrite {
		if msg := deniedSystemPath(dir); msg != "" {
			res.SpawnError = "sandbox.denied_write: " + msg
			return res
		}
	}

	limits := opts.Limits
	if limits == (ResourceLimits{}) {
		limits = DefaultLimits()
	}
	timeout := opts.Timeout.Seconds()

	if decision.Effective == LevelContainer {
		r := LaunchAppContainer(AppContainerLaunchOptions{
			Argv:           opts.Argv,
			Cwd:            opts.Cwd,
			Env:            opts.Env,
			TimeoutSeconds: timeout,
			MaxOutput:      opts.MaxOutput,
			JobLimits:      &limits,
			Suspended:      true,
			AllowWrite:     opts.AllowWrite,
		})
		if r.SpawnError == "" {
			return sandboxFromLaunch(r, LevelContainer, res.Degraded)
		}
		res.Degraded = append(res.Degraded, "AppContainer 启动失败: "+r.SpawnError)
		res.Level = LevelLowIL
	}

	if res.Level == LevelLowIL {
		r := LaunchRestricted(LaunchOptions{
			Argv:           opts.Argv,
			Cwd:            opts.Cwd,
			Env:            opts.Env,
			TimeoutSeconds: timeout,
			MaxOutput:      opts.MaxOutput,
			JobLimits:      &limits,
			Suspended:      true,
			AllowWrite:     opts.AllowWrite,
		})
		if r.SpawnError == "" {
			return sandboxFromLaunch(r, LevelLowIL, res.Degraded)
		}
		res.Degraded = append(res.Degraded, "低完整性启动失败: "+r.SpawnError)
		res.Level = LevelJob
	}

	r := runWithJob(opts, limits)
	r.Level = res.Level
	r.Degraded = append(res.Degraded, r.Degraded...)
	return r
}

func sandboxFromLaunch(r LaunchResult, level Level, degraded []string) SandboxRunResult {
	if r.DegradeReason != "" {
		degraded = append(degraded, r.DegradeReason)
	}
	network := "not_enforced"
	if level == LevelContainer {
		// AppContainer profile 不授予 internetClient；这是容器的默认网络边界。
		network = "denied"
	}
	return SandboxRunResult{
		ExitCode:   r.ExitCode,
		Stdout:     r.Stdout,
		Stderr:     r.Stderr,
		PID:        r.PID,
		Level:      level,
		Degraded:   degraded,
		SpawnError: r.SpawnError,
		Network:    network,
	}
}

// runWithJob 是最后的兜底：普通进程 + Job Object。Job 挂不上时仍能跑，
// 但进程树回收与资源限制会失效（Degraded 由上层已有的原因说明）。
func runWithJob(opts SandboxRunOptions, limits ResourceLimits) SandboxRunResult {
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if opts.Timeout > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), opts.Timeout)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()

	cmd := execwin.Hide(exec.CommandContext(ctx, opts.Argv[0], opts.Argv[1:]...))
	cmd.Dir = opts.Cwd
	cmd.Env = envMapToSlice(opts.Env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return SandboxRunResult{SpawnError: "sandbox.spawn_failed: " + err.Error()}
	}
	pid := cmd.Process.Pid
	job := AttachJob(pid, limits)
	runErr := cmd.Wait()
	if job != nil {
		_ = job.Close()
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		code := 124
		return SandboxRunResult{
			ExitCode: &code,
			Stdout:   truncateText(stdout.String(), opts.MaxOutput),
			Stderr:   truncateText(stderr.String(), opts.MaxOutput),
			PID:      pid,
		}
	}
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return SandboxRunResult{
				SpawnError: "sandbox.wait_failed: " + runErr.Error(),
				Stdout:     truncateText(stdout.String(), opts.MaxOutput),
				Stderr:     truncateText(stderr.String(), opts.MaxOutput),
				PID:        pid,
			}
		}
		exitCode = exitErr.ExitCode()
	}
	return SandboxRunResult{
		ExitCode: &exitCode,
		Stdout:   truncateText(stdout.String(), opts.MaxOutput),
		Stderr:   truncateText(stderr.String(), opts.MaxOutput),
		PID:      pid,
	}
}

// deniedSystemPath 拒绝盘根与系统目录作为可写目录。
// 这是 P0 的硬拒绝：AppContainer 的写白名单是后续档位要加强的地方，
// 但「不要往 C:\Windows 里写」现在就必须成立。
func deniedSystemPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err.Error()
	}
	abs = filepath.Clean(abs)
	volume := filepath.VolumeName(abs)
	if volume != "" && (strings.EqualFold(abs, volume) || strings.EqualFold(abs, volume+string(filepath.Separator))) {
		return "盘根不能作为可写目录: " + abs
	}
	for _, key := range []string{"WINDIR", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		base := strings.TrimSpace(os.Getenv(key))
		if base == "" {
			continue
		}
		base = filepath.Clean(base)
		if strings.EqualFold(abs, base) ||
			strings.HasPrefix(strings.ToLower(abs), strings.ToLower(base)+string(filepath.Separator)) {
			return "系统目录不可写: " + base
		}
	}
	return ""
}
