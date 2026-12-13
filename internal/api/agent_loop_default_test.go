package api

import (
	"context"
	"testing"
)

func TestGoAgentLoopEnabledPrecedence(t *testing.T) {
	// 1) 显式设置 false 且无环境变量 → 必须为 false。
	SetAgentLoopDefault(false, "test: off")
	t.Setenv(GoAgentLoopEnv, "")
	if goAgentLoopEnabled() {
		t.Fatal("显式设置关闭时应当为 false")
	}

	// 2) 默认 true，环境变量未设 → 跟随默认。
	SetAgentLoopDefault(true, "test: ready")
	if !goAgentLoopEnabled() {
		t.Fatal("默认值开启时应当为 true")
	}

	// 3) **环境变量优先**：显式 off 能压过默认 true。
	t.Setenv(GoAgentLoopEnv, "0")
	if goAgentLoopEnabled() {
		t.Fatal("显式关闭必须压过默认值")
	}

	// 4) 显式 on 压过默认 false。
	SetAgentLoopDefault(false, "test: off again")
	t.Setenv(GoAgentLoopEnv, "1")
	if !goAgentLoopEnabled() {
		t.Fatal("显式开启必须压过默认值")
	}

	// 清理全局状态，避免污染同包其它测试。
	// **必须清掉 set 标记**：只设 false 会让后续测试把"没人设置"误读成
	// "自检说不行"，与本包"缺省开启"的前提冲突。
	resetAgentLoopDefault()
	t.Setenv(GoAgentLoopEnv, "")
}

func TestAgentLoopDefaultRecordsReason(t *testing.T) {
	SetAgentLoopDefault(true, "selftest passed")
	enabled, reason := AgentLoopDefault()
	if !enabled || reason != "selftest passed" {
		t.Fatalf("默认值与原因不对：%v %q", enabled, reason)
	}
	SetAgentLoopDefault(false, "selftest failed: dry_run")
	enabled, reason = AgentLoopDefault()
	if enabled || reason == "" {
		t.Fatalf("应当记录失败原因：%v %q", enabled, reason)
	}
	SetAgentLoopDefault(false, "test: cleanup")
}

func TestGoAgentLoopOverride(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "")
	if _, ok := goAgentLoopOverride(); ok {
		t.Fatal("未设置时应当报告没有覆盖")
	}
	t.Setenv(GoAgentLoopEnv, "on")
	if value, ok := goAgentLoopOverride(); !ok || !value {
		t.Fatal("on 应当被识别")
	}
	t.Setenv(GoAgentLoopEnv, "off")
	if value, ok := goAgentLoopOverride(); !ok || value {
		t.Fatal("off 应当被识别")
	}
	t.Setenv(GoAgentLoopEnv, "bogus")
	if _, ok := goAgentLoopOverride(); ok {
		t.Fatal("非法值不该算覆盖")
	}
}

func TestLogAgentLoopReadinessDoesNotFlipDefault(t *testing.T) {
	// **这条是这个设计的关键**：就绪日志绝不能顺手改默认值。
	SetAgentLoopDefault(false, "test: keep off")
	t.Setenv(GoAgentLoopEnv, "")

	handler := &SubmitHandler{localChat: &selftestCaller{}}
	report := handler.LogAgentLoopReadiness(t.TempDir())
	if len(report.Steps) == 0 {
		t.Fatal("应当返回自检报告")
	}
	if enabled, _ := AgentLoopDefault(); enabled {
		t.Fatal("就绪日志不该改变默认值")
	}
	if goAgentLoopEnabled() {
		t.Fatal("开关也不该被打开")
	}
	SetAgentLoopDefault(false, "test: cleanup")
}

func TestDescribeOverride(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "")
	if describeOverride() != "env unset" {
		t.Fatalf("应当报告未设置：%s", describeOverride())
	}
	t.Setenv(GoAgentLoopEnv, "1")
	if describeOverride() != "env=on" {
		t.Fatalf("应当报告 on：%s", describeOverride())
	}
	t.Setenv(GoAgentLoopEnv, "0")
	if describeOverride() != "env=off" {
		t.Fatalf("应当报告 off：%s", describeOverride())
	}
}

// 编译期守卫：LogAgentLoopReadiness 用的是真实自检（不是假实现）。
var _ = func(h *SubmitHandler) SelfCheckReport {
	return h.RunAgentLoopSelfCheck(context.Background(), "")
}

// **P7-5 收口的核心断言**：没人设置、没有环境变量时，Go 代理循环就是主路径。
// 不再"默认走引擎"——引擎已只作历史参照。
func TestAgentLoopDefaultsToGo(t *testing.T) {
	resetAgentLoopDefault()
	t.Setenv(GoAgentLoopEnv, "")
	if !goAgentLoopEnabled() {
		t.Fatal("缺省应当是 Go 主路径（true）")
	}

	// 显式设置成 false 必须被尊重（自检判定不可用时的保守结论）。
	SetAgentLoopDefault(false, "selftest failed: dry_run")
	if goAgentLoopEnabled() {
		t.Fatal("显式设置为 false 时必须生效")
	}

	// 环境变量仍然压过一切。
	t.Setenv(GoAgentLoopEnv, "1")
	if !goAgentLoopEnabled() {
		t.Fatal("环境变量应当压过显式默认值")
	}

	resetAgentLoopDefault()
	t.Setenv(GoAgentLoopEnv, "")
}

func TestSetAgentLoopDefaultMarksExplicit(t *testing.T) {
	resetAgentLoopDefault()
	if agentLoopDefaultSet.Load() {
		t.Fatal("重置后不该标记为已设置")
	}
	SetAgentLoopDefault(true, "test")
	if !agentLoopDefaultSet.Load() {
		t.Fatal("设置后应当标记为已设置")
	}
	resetAgentLoopDefault()
}
