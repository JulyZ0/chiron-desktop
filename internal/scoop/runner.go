package scoop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// LowIntegrityEnv 显式关闭低完整性执行的开关（默认开启）。
//
// 只在确有兼容问题（例如企业策略禁止受限令牌建进程）时用；关闭后状态页会
// 明确写"执行档位：medium（低完整性执行已关闭…）"，不会静默降级。
const LowIntegrityEnv = "CHIRON_SCOOP_LOW_IL"

// Runner 执行 Scoop 的 PowerShell 脚本。
//
// 子进程环境完全由调用方构造（私有 SCOOP 根 + 最小系统变量），
// 不继承上一轮残留的 JAVA_HOME / VIRTUAL_ENV 等，避免作用域之间串环境。
//
// 隔离：默认以**低完整性**（low_il）执行。降级链是显式的——
//
//	low_il → Job Object（medium，只有资源限制）→ 才允许 medium 直接跑
//
// 每一档降级都记进 Result.Degraded / ExecutionTier，并写进状态页与日志，
// 不允许"以为隔离了其实没有"。
type Runner struct {
	// PowerShell 为空时按 powershell.exe → pwsh.exe 顺序探测。
	PowerShell string
	Timeout    time.Duration
	// MaxOutputBytes 限制返回的 stdout/stderr，默认 8192；超出保留尾部。
	MaxOutputBytes int
	// LowIntegrity 打开后子进程走低完整性；默认开启，见 sharedScoopService。
	LowIntegrity bool
	// AllowWrite 是低完整性进程必须能写的目录（Scoop 根、apps、cache、tmp…）。
	// 这些目录会被贴低完整性标签并授权给受限令牌的 SID，否则安装阶段
	// 一定在解包/写盘处失败（用户看到的就是"装不上"）。
	AllowWrite []string
	// Cwd 是子进程工作目录；空时取 AllowWrite[0]。
	Cwd string
	// Limits 是 Job Object 的资源上限；零值时用 isolation.CommandLimits。
	Limits isolation.ResourceLimits

	mu   sync.Mutex
	last *ExecutionTier

	// 下面几个是注入点，测试用它们模拟隔离失败/目录不可写，不需要真提权。
	sandbox    func(isolation.SandboxRunOptions) isolation.SandboxRunResult
	runPlain   func(mediumRun) mediumResult
	probeWrite func(dir string) error
	labelLow   func(dir string) error
}

// Result 是一次脚本执行的结果。
type Result struct {
	Stdout   string        `json:"stdout"`
	Stderr   string        `json:"stderr"`
	ExitCode int           `json:"exit_code"`
	Duration time.Duration `json:"duration"`
	// Level 是实际生效的执行档位；RequestedLevel 是计划档位。
	Level          string   `json:"level"`
	RequestedLevel string   `json:"requested_level"`
	Isolation      string   `json:"isolation,omitempty"`
	Degraded       []string `json:"degraded,omitempty"`
}

const defaultMaxOutputBytes = 8 << 10

// lowILDisabledReason 是"配置关掉了低完整性"的固定说法，状态页据此给建议。
const lowILDisabledReason = "低完整性执行已关闭（" + LowIntegrityEnv + "=0）"

// mediumRun / mediumResult 是退回 medium 档时的一次执行。
type mediumRun struct {
	Argv      []string
	Cwd       string
	Env       map[string]string
	Timeout   time.Duration
	MaxOutput int
	Limits    isolation.ResourceLimits
	// Tap 非空时，子进程输出被实时回调（管道由本包排空，能拿到增量）。
	Tap TapFunc
}

type mediumResult struct {
	Stdout     string
	Stderr     string
	ExitCode   *int
	TimedOut   bool
	SpawnError string
}

// Exec 执行一段 PowerShell 脚本。非零退出码会返回 error，
// 且 error 文本里带 stderr 尾部（截断到 MaxOutputBytes）。
func (r *Runner) Exec(ctx context.Context, script string, env map[string]string) (Result, error) {
	return r.exec(ctx, script, env, nil)
}

// ExecTapped 与 Exec 相同，但把子进程输出回调给 tap。
//
// 实时性取决于实际执行档位，调用方不要据此判断进度：
//   - medium 路径逐块回调（管道由本包自己排空）；
//   - low_il 沙箱路径的输出由隔离层在 helper 进程里排空（走 JSON 协议），
//     拿不到增量，只能在结束时回调整段输出。
//
// 两条路径都保证"产生的全部输出最终都会回调节流一遍"。
func (r *Runner) ExecTapped(ctx context.Context, script string, env map[string]string, tap TapFunc) (Result, error) {
	return r.exec(ctx, script, env, tap)
}

func (r *Runner) exec(ctx context.Context, script string, env map[string]string, tap TapFunc) (Result, error) {
	started := time.Now()
	ps, err := r.powerShell()
	if err != nil {
		return Result{}, err
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Result{}, ctxErr
		}
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	limit := r.MaxOutputBytes
	if limit <= 0 {
		limit = defaultMaxOutputBytes
	}
	requested := r.requestLevel()

	run := mediumRun{
		Argv: []string{ps,
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script},
		Cwd:       r.workDir(),
		Env:       mergeEnvironment(env),
		Timeout:   timeout,
		MaxOutput: limit,
		Limits:    r.limits(),
		Tap:       tap,
	}

	var degraded []string
	var out mediumResult
	// 初始值在"完全不走隔离路径"时就是最终值（下面那段赋值在条件分支里），
	// 所以保留初始化而不是改成零值——换成零值会让 tierOf 把挡位报错。
	// ineffassign 看不到条件分支的另一侧，这里显式说明。
	actual := isolation.LevelJob //nolint:ineffassign // 见上：条件分支下这个值确实会被读到
	// medium 路径边跑边回调，若走过它就已经把输出给过 tap 了，
	// 结束时不要再用整段输出重复一份。
	mediumTapped := false

	// 想走低完整性但前置条件不满足时，先记原因，再落 medium，不静默。
	blocked := ""
	if requested.Rank() >= isolation.LevelLowIL.Rank() {
		blocked = r.prepareLowIL()
	} else {
		blocked = lowILDisabledReason
	}

	if blocked == "" {
		result := r.runSandboxed(isolation.SandboxRunOptions{
			Argv:       run.Argv,
			Cwd:        run.Cwd,
			Env:        run.Env,
			Timeout:    timeout,
			MaxOutput:  limit,
			Level:      isolation.LevelLowIL,
			AllowWrite: r.writeDirs(),
			Limits:     run.Limits,
		})
		degraded = append(degraded, result.Degraded...)
		actual = result.Level
		out = mediumResult{
			Stdout:     result.Stdout,
			Stderr:     result.Stderr,
			ExitCode:   result.ExitCode,
			SpawnError: result.SpawnError,
		}
		if result.SpawnError != "" {
			// isolation 内部的 low_il → job 兜底也没能起进程：再自己试一次 medium。
			degraded = append(degraded, "隔离路径启动失败："+result.SpawnError+"，退回 medium")
			out = r.runMedium(run)
			mediumTapped = true
			actual = isolation.LevelJob
		} else if reason := accessDeniedReason(out); reason != "" {
			// 低完整性跑起来了但写不动（目录标签/ACL 没覆盖到的旧文件）：
			// 退回 medium 再跑一次，避免用户只看到一条"装不上"。
			degraded = append(degraded, "low_il 下命令失败（"+reason+"），退回 medium 重试")
			retry := r.runMedium(run)
			mediumTapped = true
			if retry.SpawnError == "" && exitOK(retry) {
				out = retry
				actual = isolation.LevelJob
			} else {
				degraded = append(degraded, "medium 重试未成功")
			}
		}
	} else {
		degraded = append(degraded, blocked)
		out = r.runMedium(run)
		mediumTapped = true
		actual = isolation.LevelJob
	}

	// 沙箱路径的管道在 helper 进程里排空，拿不到增量：结束时整段回调一次。
	if tap != nil && !mediumTapped {
		if out.Stdout != "" {
			tap(LogStdout, out.Stdout)
		}
		if out.Stderr != "" {
			tap(LogStderr, out.Stderr)
		}
	}

	result := Result{
		Stdout:         tail(out.Stdout, limit),
		Stderr:         tail(out.Stderr, limit),
		Duration:       time.Since(started),
		Level:          tierOf(actual),
		RequestedLevel: tierOf(requested),
		Isolation:      string(actual),
		Degraded:       dedupeStrings(degraded),
	}
	if out.ExitCode != nil {
		result.ExitCode = *out.ExitCode
	}
	tier := r.recordTier(ExecutionTier{
		Requested: result.RequestedLevel,
		Actual:    result.Level,
		Isolation: result.Isolation,
		Degraded:  result.Degraded,
	})
	slog.Info("scoop exec",
		"requested_level", tier.Requested, "actual_level", tier.Actual,
		"isolation", tier.Isolation, "degraded", tier.Degraded,
		"exit_code", result.ExitCode, "duration_ms", result.Duration.Milliseconds())

	if out.SpawnError != "" {
		return result, fmt.Errorf("启动 PowerShell 失败：%s", out.SpawnError)
	}
	if out.TimedOut || result.ExitCode == 124 {
		return result, fmt.Errorf("scoop 命令超时（%s）：%s", timeout, result.Stderr)
	}
	if result.ExitCode != 0 {
		return result, fmt.Errorf("%w: 退出码 %d：%s", ErrInstallFailed, result.ExitCode, result.Stderr)
	}
	return result, nil
}

// requestLevel 返回计划档位：默认 low_il，显式关闭时 medium(=job)。
func (r *Runner) requestLevel() isolation.Level {
	if r.LowIntegrity {
		return isolation.LevelLowIL
	}
	return isolation.LevelJob
}

// prepareLowIL 做低完整性执行的前置检查，返回"不能走 low_il"的原因（空表示可以）。
//
// 两件事必须成立，否则 low_il 进程一定在写盘处失败：
//  1. 目录当前用户可写（不能把只读目录交给低完整性进程）；
//  2. 目录打了低完整性标签——低完整性进程只能写低标签对象，光有 ACL 不够。
func (r *Runner) prepareLowIL() string {
	dirs := r.writeDirs()
	if len(dirs) == 0 {
		return "没有可写的 Scoop 目录（AllowWrite 为空），低完整性进程无法安装"
	}
	probe := r.probeWrite
	if probe == nil {
		probe = probeWritableDir
	}
	for _, dir := range dirs {
		if err := probe(dir); err != nil {
			return "Scoop 目录不可写：" + err.Error()
		}
	}
	label := r.labelLow
	if label == nil {
		label = labelLowIntegrity
	}
	for _, dir := range dirs {
		if err := label(dir); err != nil {
			return "Scoop 目录无法标记低完整性：" + err.Error()
		}
	}
	return ""
}

// writeDirs 返回要授权/贴标签的目录（去重、去掉空值）。
func (r *Runner) writeDirs() []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(r.AllowWrite))
	for _, dir := range r.AllowWrite {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(dir))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, filepath.Clean(dir))
	}
	return out
}

func (r *Runner) workDir() string {
	if dir := strings.TrimSpace(r.Cwd); dir != "" {
		return dir
	}
	if dirs := r.writeDirs(); len(dirs) > 0 {
		return dirs[0]
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return cwd
}

func (r *Runner) limits() isolation.ResourceLimits {
	if r.Limits == (isolation.ResourceLimits{}) {
		// 安装要大内存与多进程：7z 解包 + git + PowerShell 会并行开子进程。
		return isolation.CommandLimits
	}
	return r.Limits
}

func (r *Runner) runSandboxed(opts isolation.SandboxRunOptions) isolation.SandboxRunResult {
	if r.sandbox != nil {
		return r.sandbox(opts)
	}
	return isolation.RunSandboxed(opts)
}

func (r *Runner) runMedium(run mediumRun) mediumResult {
	if r.runPlain != nil {
		return r.runPlain(run)
	}
	return runMediumProcess(run)
}

// runMediumProcess 是 Job Object + 普通进程的兜底实现。
//
// 不经过 isolation.RunSandboxed：那一层会把档位抬回安全底线（low_il），
// 而我们这里要的就是"明确记录的 medium"。
func runMediumProcess(run mediumRun) mediumResult {
	if len(run.Argv) == 0 {
		return mediumResult{SpawnError: "empty argv"}
	}
	timeout := run.Timeout
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), timeout)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()

	cmd := execwin.Hide(exec.CommandContext(ctx, run.Argv[0], run.Argv[1:]...))
	cmd.Dir = run.Cwd
	cmd.Env = envSlice(run.Env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if run.Tap != nil {
		// 同时写缓冲与回调：缓冲用于最终 Result，回调用于实时日志。
		cmd.Stdout = io.MultiWriter(&stdout, tapWriter{tap: run.Tap, stream: LogStdout})
		cmd.Stderr = io.MultiWriter(&stderr, tapWriter{tap: run.Tap, stream: LogStderr})
	}
	if err := cmd.Start(); err != nil {
		return mediumResult{SpawnError: err.Error(), Stdout: stdout.String(), Stderr: stderr.String()}
	}
	limits := run.Limits
	if limits == (isolation.ResourceLimits{}) {
		limits = isolation.CommandLimits
	}
	job := isolation.AttachJob(cmd.Process.Pid, limits)
	waitErr := cmd.Wait()
	if job != nil {
		_ = job.Close()
	}

	out := mediumResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		code := 124
		out.ExitCode = &code
		out.TimedOut = true
		return out
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code := exitErr.ExitCode()
			out.ExitCode = &code
			return out
		}
		out.SpawnError = waitErr.Error()
		return out
	}
	code := 0
	out.ExitCode = &code
	return out
}

// probeWritableDir 真的写一次，别用权限位推断：Windows 上 ACL 才是事实。
func probeWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("%s（%v）", dir, err)
	}
	file, err := os.CreateTemp(dir, ".write-probe-*")
	if err != nil {
		return fmt.Errorf("%s（%v）", dir, err)
	}
	name := file.Name()
	_ = file.Close()
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("%s（%v）", dir, err)
	}
	return nil
}

// labelLowIntegrity 给目录打低完整性标签（(OI)(CI)L，子对象继承）。
//
// 低完整性进程只能写"低标签"对象：只授 ACL 不给标签，安装阶段仍会在
// 解包处报 Access denied。非 Windows 平台没有这个概念，直接放行。
func labelLowIntegrity(dir string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	if err := isolation.SetPathIntegrity(dir, "(OI)(CI)L"); err != nil {
		return fmt.Errorf("%s（%v）", dir, err)
	}
	return nil
}

// accessDeniedReason 判断一次失败是否像"写不动"，用于决定要不要退回 medium 重试。
func accessDeniedReason(out mediumResult) string {
	if out.ExitCode == nil || *out.ExitCode == 0 || out.TimedOut {
		return ""
	}
	code := *out.ExitCode
	text := strings.ToLower(out.Stderr + "\n" + out.Stdout)
	for _, marker := range []string{
		"access is denied", "access denied", "unauthorizedaccess", "拒绝访问", "0x80070005",
	} {
		if strings.Contains(text, marker) {
			return fmt.Sprintf("退出码 %d，stderr 含 %q", code, marker)
		}
	}
	return ""
}

func exitOK(out mediumResult) bool {
	return out.SpawnError == "" && out.ExitCode != nil && *out.ExitCode == 0
}

// dedupeStrings 去掉重复的降级原因，保序。
func dedupeStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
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
func mergeEnvironment(extra map[string]string) map[string]string {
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
	merged := make(map[string]string, len(extra)+64)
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
	return merged
}

// envSlice 把环境变量摊平成 KEY=VALUE（顺序稳定，便于比对两次启动）。
func envSlice(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	sort.Strings(out)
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
