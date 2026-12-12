package agent

import (
	"os"
	"strings"
	"testing"
)

func TestSubagentDelegateConstants(t *testing.T) {
	if SubagentMaxTurnsCap != 10 {
		t.Fatalf("轮数上限应为 10，实际 %d", SubagentMaxTurnsCap)
	}
	if SubagentMaxDepth != 3 {
		t.Fatalf("深度上限应为 3，实际 %d", SubagentMaxDepth)
	}
	if SubagentDefaultSyncSeconds != 300 {
		t.Fatalf("默认同步上限应为 300，实际 %d", SubagentDefaultSyncSeconds)
	}
	if SubagentDefaultMaxTurns != 5 {
		t.Fatalf("默认轮数应为 5，实际 %d", SubagentDefaultMaxTurns)
	}
	if SubagentSyncSecondsEnv != "SUBAGENT_SYNC_MAX_SECONDS" {
		t.Fatalf("环境变量名不对：%q", SubagentSyncSecondsEnv)
	}
}

// ---------- 委派校验 ----------

// **四道检查，顺序不可换**。
func TestValidateDelegation(t *testing.T) {
	// 全部通过
	if err := ValidateDelegation("做件事", true, 0, "", false); err != nil {
		t.Fatalf("不该拒绝：%+v", err)
	}
}

// 任务为空。
func TestValidateDelegationEmptyTask(t *testing.T) {
	for _, task := range []string{"", "   ", "\t"} {
		err := ValidateDelegation(task, true, 0, "", false)
		if err == nil {
			t.Errorf("%q 应拒绝", task)
			continue
		}
		if err.Message != SubagentTaskRequiredError {
			t.Errorf("消息不对：%q", err.Message)
		}
	}
}

// 没有运行时。
func TestValidateDelegationNoGateway(t *testing.T) {
	err := ValidateDelegation("任务", false, 0, "", false)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if err.Message != SubagentNoRuntimeError {
		t.Fatalf("消息不对：%q", err.Message)
	}
}

// **深度超限要给出指引**。
func TestValidateDelegationDepthExceeded(t *testing.T) {
	err := ValidateDelegation("任务", true, SubagentMaxDepth, "", false)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Message, "depth exceeded") {
		t.Fatalf("应说明：%q", err.Message)
	}
	// **应给出替代方案**
	if err.Guidance == "" {
		t.Fatal("应给出指引")
	}
	if !strings.Contains(err.Guidance, "直接自己完成") {
		t.Fatalf("指引应可操作：%q", err.Guidance)
	}
	if err.Delegated {
		t.Fatal("拒绝时 delegated 应是 false")
	}
}

// 深度刚好在上限下可以委派。
func TestValidateDelegationDepthBoundary(t *testing.T) {
	// 深度 2 < 3 可以
	if err := ValidateDelegation("任务", true, 2, "", false); err != nil {
		t.Fatalf("深度 2 应允许：%+v", err)
	}
	// 深度 3 不行
	if err := ValidateDelegation("任务", true, 3, "", false); err == nil {
		t.Fatal("深度 3 应拒绝")
	}
}

// **target 与后台运行冲突**。
func TestValidateDelegationTargetBackground(t *testing.T) {
	err := ValidateDelegation("任务", true, 0, "my-target", true)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Message, "synchronous delegation only") {
		t.Fatalf("应说明：%q", err.Message)
	}
	// 应给出替代
	if !strings.Contains(err.Message, "profile=") {
		t.Fatalf("应给出替代方案：%q", err.Message)
	}
}

// target + 同步运行可以。
func TestValidateDelegationTargetSync(t *testing.T) {
	if err := ValidateDelegation("任务", true, 0, "my-target", false); err != nil {
		t.Fatalf("应允许：%+v", err)
	}
}

// ---------- 同步墙钟 ----------

// **分支语义：后台或显式给值原样返回**。
func TestSubagentSyncSeconds(t *testing.T) {
	// 后台运行：原样返回
	if got := SubagentSyncSeconds(true, 0); got != 0 {
		t.Fatalf("后台应返回 0：%d", got)
	}
	if got := SubagentSyncSeconds(true, 100); got != 100 {
		t.Fatalf("后台应原样返回：%d", got)
	}

	// 同步 + 显式给值：原样返回
	if got := SubagentSyncSeconds(false, 60); got != 60 {
		t.Fatalf("应原样返回：%d", got)
	}

	// 同步 + 未指定：走环境变量或默认值
	_ = os.Unsetenv(SubagentSyncSecondsEnv)
	if got := SubagentSyncSeconds(false, 0); got != SubagentDefaultSyncSeconds {
		t.Fatalf("应用默认：%d", got)
	}
}

// 环境变量覆盖。
func TestSubagentSyncSecondsEnv(t *testing.T) {
	// 正常值
	_ = os.Setenv(SubagentSyncSecondsEnv, "120")
	if got := SubagentSyncSeconds(false, 0); got != 120 {
		t.Fatalf("应用环境变量：%d", got)
	}

	// 非法值回落默认
	_ = os.Setenv(SubagentSyncSecondsEnv, "abc")
	if got := SubagentSyncSeconds(false, 0); got != SubagentDefaultSyncSeconds {
		t.Fatalf("非法值应回落默认：%d", got)
	}

	// 负数夹到 0
	_ = os.Setenv(SubagentSyncSecondsEnv, "-50")
	if got := SubagentSyncSeconds(false, 0); got != 0 {
		t.Fatalf("负数应夹到 0：%d", got)
	}

	// 空值回落默认
	_ = os.Setenv(SubagentSyncSecondsEnv, "   ")
	if got := SubagentSyncSeconds(false, 0); got != SubagentDefaultSyncSeconds {
		t.Fatalf("空值应回落默认：%d", got)
	}

	_ = os.Unsetenv(SubagentSyncSecondsEnv)
}

// ---------- 专家提示 ----------

// **按名字精确匹配**。
func TestExpertSystemPrompt(t *testing.T) {
	experts := []map[string]any{
		{"name": "reviewer", "system_prompt": "你是审查员"},
		{"name": "coder", "system_prompt": "你是程序员"},
	}

	if got := ExpertSystemPrompt("reviewer", experts); got != "你是审查员" {
		t.Fatalf("应取到：%q", got)
	}

	// 去空白
	if got := ExpertSystemPrompt("  coder  ", experts); got != "你是程序员" {
		t.Fatalf("应去空白匹配：%q", got)
	}

	// **名字拼错返回空**
	if got := ExpertSystemPrompt("reviewerr", experts); got != "" {
		t.Fatalf("不该模糊匹配：%q", got)
	}

	// 空名字
	if got := ExpertSystemPrompt("", experts); got != "" {
		t.Fatalf("空名字应返回空：%q", got)
	}

	// nil 列表
	if got := ExpertSystemPrompt("reviewer", nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}

	// 缺 system_prompt
	experts = []map[string]any{{"name": "x"}}
	if got := ExpertSystemPrompt("x", experts); got != "" {
		t.Fatalf("缺失应返回空：%q", got)
	}
}

// ---------- 轮数夹取 ----------

// **0 或负数取默认值 5**。
func TestClampSubagentMaxTurns(t *testing.T) {
	if got := ClampSubagentMaxTurns(0); got != SubagentDefaultMaxTurns {
		t.Fatalf("0 应用默认：%d", got)
	}
	if got := ClampSubagentMaxTurns(-5); got != SubagentDefaultMaxTurns {
		t.Fatalf("负数应用默认：%d", got)
	}
	if got := ClampSubagentMaxTurns(3); got != 3 {
		t.Fatalf("3 应保留：%d", got)
	}
	if got := ClampSubagentMaxTurns(100); got != SubagentMaxTurnsCap {
		t.Fatalf("应夹到 %d：%d", SubagentMaxTurnsCap, got)
	}
	if got := ClampSubagentMaxTurns(SubagentMaxTurnsCap); got != SubagentMaxTurnsCap {
		t.Fatalf("恰好上限应保留：%d", got)
	}
}

// ---------- 结果字典 ----------

func TestSubagentDelegationErrorDict(t *testing.T) {
	// 带指引
	err := SubagentDelegationError{
		Message:  "深度超限",
		Guidance: "直接自己做",
	}
	dict := err.Dict()

	if dict["error"] != "深度超限" {
		t.Fatalf("error 不对：%v", dict)
	}
	if dict["delegated"] != false {
		t.Fatalf("delegated 应是 false：%v", dict)
	}
	if dict["guidance"] != "直接自己做" {
		t.Fatalf("guidance 不对：%v", dict)
	}

	// 无指引时不输出该键
	noGuidance := SubagentDelegationError{Message: "简单错误"}
	if _, exists := noGuidance.Dict()["guidance"]; exists {
		t.Fatal("不该有 guidance")
	}
}

func TestDescribeDelegationError(t *testing.T) {
	desc := DescribeDelegationError(SubagentDelegationError{Message: "出错了"})

	if !strings.Contains(desc, "refused") {
		t.Fatalf("应说明拒绝：%q", desc)
	}
	if !strings.Contains(desc, "出错了") {
		t.Fatalf("应含消息：%q", desc)
	}
}

// ---------- 端到端 ----------

// 委派的三层嵌套链路：主代理 → 子代理 → 孙代理 → 拒绝。
func TestDelegationChainEndToEnd(t *testing.T) {
	// 第 0 层（主代理）可以派
	if err := ValidateDelegation("任务", true, 0, "", false); err != nil {
		t.Fatalf("第 0 层应允许：%+v", err)
	}

	// 第 1 层可以派
	if err := ValidateDelegation("子任务", true, 1, "", false); err != nil {
		t.Fatalf("第 1 层应允许：%+v", err)
	}

	// 第 2 层可以派
	if err := ValidateDelegation("孙任务", true, 2, "", false); err != nil {
		t.Fatalf("第 2 层应允许：%+v", err)
	}

	// **第 3 层拒绝**
	err := ValidateDelegation("曾孙任务", true, 3, "", false)
	if err == nil {
		t.Fatal("第 3 层应拒绝")
	}

	// 拒绝时给出可操作指引
	dict := err.Dict()
	if dict["guidance"] == nil {
		t.Fatal("应含指引")
	}
}

// 同步委派的时限计算链路。
func TestDelegationSyncTimingEndToEnd(t *testing.T) {
	_ = os.Unsetenv(SubagentSyncSecondsEnv)

	// 1. 默认同步：300 秒
	syncSeconds := SubagentSyncSeconds(false, 0)
	if syncSeconds != SubagentDefaultSyncSeconds {
		t.Fatalf("默认应是 300：%d", syncSeconds)
	}

	// 2. 环境变量调成 120
	_ = os.Setenv(SubagentSyncSecondsEnv, "120")
	if got := SubagentSyncSeconds(false, 0); got != 120 {
		t.Fatalf("应是 120：%d", got)
	}

	// 3. 显式给 60 时环境变量不生效
	if got := SubagentSyncSeconds(false, 60); got != 60 {
		t.Fatalf("显式值应优先：%d", got)
	}

	// 4. 后台运行时是 0（不限时）
	if got := SubagentSyncSeconds(true, 0); got != 0 {
		t.Fatalf("后台应是 0：%d", got)
	}

	_ = os.Unsetenv(SubagentSyncSecondsEnv)
}
