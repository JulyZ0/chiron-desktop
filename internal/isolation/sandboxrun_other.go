//go:build !windows

package isolation

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
)

// RunSandboxed 在非 Windows 上退化为普通进程：没有 Job Object，也没有
// AppContainer，ResolveLevel 已经把级别降成 none 并给出原因。
func RunSandboxed(opts SandboxRunOptions) SandboxRunResult {
	decision := ResolveLevel(opts.Level)
	res := SandboxRunResult{
		Level:    decision.Effective,
		Degraded: append([]string(nil), decision.Reasons...),
		Network:  "not_enforced",
	}
	if opts.MaxOutput <= 0 {
		opts.MaxOutput = 1_000_000
	}
	if len(opts.Argv) == 0 {
		res.SpawnError = "sandbox.spawn_failed: empty argv"
		return res
	}
	if opts.Cwd == "" {
		opts.Cwd, _ = os.Getwd()
	}
	if opts.Env == nil {
		opts.Env = environFromOS()
	}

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

	cmd := exec.CommandContext(ctx, opts.Argv[0], opts.Argv[1:]...)
	cmd.Dir = opts.Cwd
	cmd.Env = envMapToSlice(opts.Env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		res.SpawnError = "sandbox.spawn_failed: " + err.Error()
		return res
	}
	pid := cmd.Process.Pid
	runErr := cmd.Wait()
	res.PID = pid
	res.Stdout = truncateText(stdout.String(), opts.MaxOutput)
	res.Stderr = truncateText(stderr.String(), opts.MaxOutput)

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		code := 124
		res.ExitCode = &code
		return res
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			res.SpawnError = "sandbox.wait_failed: " + runErr.Error()
			return res
		}
		code := exitErr.ExitCode()
		res.ExitCode = &code
		return res
	}
	code := 0
	res.ExitCode = &code
	return res
}
