package scoop

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// 这些测试只验证"计划档位 → 实际档位"的映射与降级原因，不需要真提权：
// 隔离执行与 medium 兜底都是可注入的。

func newTestRunner(t *testing.T) *Runner {
	t.Helper()
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		t.Skip("没有 powershell.exe，跳过执行档位测试")
	}
	return &Runner{
		PowerShell:   "powershell.exe",
		LowIntegrity: true,
		AllowWrite:   []string{t.TempDir()},
		probeWrite:   func(string) error { return nil },
		labelLow:     func(string) error { return nil },
	}
}

func TestRunnerRunsLowILWhenAvailable(t *testing.T) {
	runner := newTestRunner(t)
	var requested isolation.Level
	runner.sandbox = func(opts isolation.SandboxRunOptions) isolation.SandboxRunResult {
		requested = opts.Level
		code := 0
		return isolation.SandboxRunResult{
			ExitCode: &code,
			Stdout:   "v1.0.0",
			Level:    isolation.LevelLowIL,
		}
	}

	result, err := runner.Exec(context.Background(), "scoop --version", nil)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if requested != isolation.LevelLowIL {
		t.Fatalf("请求档位 = %q，期望 low_il", requested)
	}
	if result.RequestedLevel != TierLowIL || result.Level != TierLowIL {
		t.Fatalf("requested/actual = %q/%q，期望 low_il/low_il", result.RequestedLevel, result.Level)
	}
	if len(result.Degraded) != 0 {
		t.Fatalf("没有降级时不应有原因：%v", result.Degraded)
	}
	tier, ok := runner.LastTier()
	if !ok || tier.Actual != TierLowIL || tier.Runs != 1 {
		t.Fatalf("LastTier = %+v", tier)
	}
	if note := runner.TierNote(); !strings.Contains(note, "执行档位：low_il（已隔离）") {
		t.Fatalf("状态 note = %q", note)
	}
}

// 低完整性起不来时，isolation 会退回 Job Object；状态里必须出现 medium + 原因。
func TestRunnerDegradesToMediumWithReason(t *testing.T) {
	runner := newTestRunner(t)
	runner.sandbox = func(isolation.SandboxRunOptions) isolation.SandboxRunResult {
		code := 0
		return isolation.SandboxRunResult{
			ExitCode: &code,
			Stdout:   "ok",
			Level:    isolation.LevelJob,
			Degraded: []string{"低完整性启动失败: 无法创建受限令牌（SeAssignPrimaryTokenPrivilege 未生效）"},
		}
	}

	result, err := runner.Exec(context.Background(), "scoop --version", nil)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if result.RequestedLevel != TierLowIL {
		t.Fatalf("请求档位 = %q，期望 low_il", result.RequestedLevel)
	}
	if result.Level != TierMedium {
		t.Fatalf("实际档位 = %q，期望 medium", result.Level)
	}
	joined := strings.Join(result.Degraded, "；")
	if !strings.Contains(joined, "低完整性启动失败") {
		t.Fatalf("降级原因丢失：%v", result.Degraded)
	}
	note := runner.TierNote()
	if !strings.HasPrefix(note, "执行档位：medium（低完整性不可用：") {
		t.Fatalf("状态 note = %q", note)
	}
	if !strings.Contains(note, "处理建议") {
		t.Fatalf("降级后必须给可执行建议：%q", note)
	}
}

// Scoop 根不可写：不去碰隔离路径，直接 medium，并说明原因。
func TestRunnerDegradesWhenRootNotWritable(t *testing.T) {
	runner := newTestRunner(t)
	runner.probeWrite = func(dir string) error {
		return errors.New("Access is denied")
	}
	runner.sandbox = func(isolation.SandboxRunOptions) isolation.SandboxRunResult {
		t.Fatal("目录不可写时不应尝试低完整性执行")
		return isolation.SandboxRunResult{}
	}
	runner.runPlain = func(run mediumRun) mediumResult {
		code := 0
		return mediumResult{ExitCode: &code, Stdout: "ok"}
	}

	result, err := runner.Exec(context.Background(), "scoop --version", nil)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if result.Level != TierMedium {
		t.Fatalf("实际档位 = %q，期望 medium", result.Level)
	}
	joined := strings.Join(result.Degraded, "；")
	if !strings.Contains(joined, "Scoop 目录不可写") {
		t.Fatalf("降级原因必须写明目录不可写：%v", result.Degraded)
	}
	if !strings.Contains(runner.TierNote(), "Scoop 目录不可写") {
		t.Fatalf("状态 note 丢了原因：%q", runner.TierNote())
	}
}

// 低完整性跑起来但写不动（旧文件没贴低标签）：退回 medium 重试一次。
func TestRunnerRetriesAtMediumOnAccessDenied(t *testing.T) {
	runner := newTestRunner(t)
	runner.sandbox = func(isolation.SandboxRunOptions) isolation.SandboxRunResult {
		code := 5
		return isolation.SandboxRunResult{
			ExitCode: &code,
			Stderr:   "Extraction failed: Access is denied.",
			Level:    isolation.LevelLowIL,
		}
	}
	retried := 0
	runner.runPlain = func(run mediumRun) mediumResult {
		retried++
		code := 0
		return mediumResult{ExitCode: &code, Stdout: "installed"}
	}

	result, err := runner.Exec(context.Background(), "scoop install git", nil)
	if err != nil {
		t.Fatalf("重试成功后不应报错：%v", err)
	}
	if retried != 1 {
		t.Fatalf("应恰好重试一次 medium，实际 %d", retried)
	}
	if result.Level != TierMedium || result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(strings.Join(result.Degraded, "；"), "退回 medium 重试") {
		t.Fatalf("降级原因丢失：%v", result.Degraded)
	}

	tier, _ := runner.LastTier()
	if tier.Actual != TierMedium || tier.Runs != 1 {
		t.Fatalf("LastTier = %+v", tier)
	}
}

// 状态页只能出现事实描述：不允许内部阶段编号（P0/P1/P5…）。
func TestStatusNotesHaveNoStageCodes(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	runner := &Runner{
		LowIntegrity: true,
		AllowWrite:   []string{cfg.Root()},
		probeWrite:   func(string) error { return nil },
		labelLow:     func(string) error { return nil },
	}
	service := NewService(cfg, runner, nil, nil)

	status, err := service.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Execution == nil {
		t.Fatal("状态里必须带 execution（计划/实际档位）")
	}
	if status.Execution.Requested != TierLowIL {
		t.Fatalf("requested = %q，期望 low_il", status.Execution.Requested)
	}
	joined := strings.Join(status.Notes, "\n")
	for _, banned := range []string{"P0", "P1", "P2", "P3", "P4", "P5", "尚未启用"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("状态 note 里不应出现 %q：\n%s", banned, joined)
		}
	}
	// 档位说明只走结构化 execution，**不再**塞进 Notes：前端要按语言渲染这句话，
	// 靠"执行档位："这种文案前缀去重/过滤太脆（换个措辞或换个语言就漏）。
	// Notes 只留"缺什么、怎么办"这类附加提示。
	if strings.Contains(joined, "执行档位") {
		t.Fatalf("档位说明应只在 status.Execution 里，Notes 里不该重复：\n%s", joined)
	}
	if !strings.Contains(status.Execution.Actual, "low_il") && !strings.Contains(status.Execution.Actual, "medium") {
		t.Fatalf("actual = %q", status.Execution.Actual)
	}
}

// 显式关掉低完整性时要写明"已关闭"，而不是含糊的降级描述。
func TestTierNoteWhenLowILDisabled(t *testing.T) {
	runner := &Runner{LowIntegrity: false, AllowWrite: []string{t.TempDir()}}
	note := runner.TierNote()
	if !strings.Contains(note, "执行档位：medium") {
		t.Fatalf("note = %q", note)
	}
	if !strings.Contains(note, LowIntegrityEnv) {
		t.Fatalf("note 必须点名关闭开关：%q", note)
	}
	if !strings.Contains(note, "处理建议") {
		t.Fatalf("note 必须给处理建议：%q", note)
	}
}
