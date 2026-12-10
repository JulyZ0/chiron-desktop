package api

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
)

// 代理循环的**默认开关**（P7-5 第 0 步）。
//
// 背景：P7-5 的本意是删 python-engine，但盘点后发现原计划的顺序是错的——
// 管理面那些 "python-engine" 标签在此刻**是准确的**（引擎确实还在，因为灰度默认关）。
// 先删标签等于谎报现状。正确的前置是：**让 Go 成为默认路径**，再删。
//
// 现在提供三级判定，优先级从高到低：
//
//	1. `CHIRON_GO_AGENT_LOOP=1/0`  显式覆盖（运维/排查用，永远最高）
//	2. 启动期自检结论（`SetAgentLoopDefault`）——条件齐备才为 true
//	3. 缺省 false（保守：宁可走引擎，也不要半残地跑）
//
// 这样"切换默认"是一个**可验证的事件**而不是改一行常量：自检不过就不切，
// 日志里留下原因；自检过了就切，并且仍可用环境变量立刻退回。

// agentLoopDefault 记录启动期自检的结论。
var agentLoopDefault atomic.Bool

// agentLoopDefaultSet 标记默认值是否被显式设置过。
//
// 区分"没人设置"与"设置成 false"：前者应当走缺省 true（Go 是主路径），
// 后者必须尊重（自检判定不可用时的保守结论）。
var agentLoopDefaultSet atomic.Bool

// agentLoopDefaultReason 记录为什么是这个结论（进日志/排查）。
var agentLoopDefaultReason atomic.Value

// SetAgentLoopDefault 设置默认值并记录原因。
func SetAgentLoopDefault(enabled bool, reason string) {
	agentLoopDefault.Store(enabled)
	agentLoopDefaultReason.Store(reason)
	agentLoopDefaultSet.Store(true)
}

// AgentLoopDefault 返回当前默认值与原因。
func AgentLoopDefault() (bool, string) {
	enabled := agentLoopDefault.Load()
	reason, _ := agentLoopDefaultReason.Load().(string)
	return enabled, reason
}

// goAgentLoopEnabled 是唯一的判定入口（Loop、检查点、自检都走它）。
//
// **默认开启**（P7-5 收口）：Go 代理循环已是主路径，引擎仅作历史参照。
// 三级判定：
//
//  1. CHIRON_GO_AGENT_LOOP=1/0  显式覆盖（运维/排查，最高优先级）
//  2. 启动期自检结论             SetAgentLoopDefault(...)（若有人显式设置过）
//  3. 缺省 true                  没有引擎可回退时的唯一选择
//
// 注意第 2 级只在**显式设置过**时生效：`agentLoopDefaultSet` 标记这一点，
// 否则"没人设置"会被误读成"自检说不行"，与默认开启冲突。
func goAgentLoopEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(GoAgentLoopEnv))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	if agentLoopDefaultSet.Load() {
		return agentLoopDefault.Load()
	}
	return true
}

// goAgentLoopOverride 报告当前是否由环境变量显式控制（默认值不生效）。
func goAgentLoopOverride() (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(GoAgentLoopEnv))) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

// LogAgentLoopReadiness 跑一次自检并把结论写进日志（**不改变默认值**）。
//
// 为什么不自动切默认：自检只能验证"结构齐备"，验证不了 provider 是否真有 key；
// 编排器对象在无 key 时照样存在，真正的失败发生在第一次模型调用。
// 自动切会把首启用户的第一次对话变成报错——这个代价比"晚一步切"大得多。
//
// 返回自检报告供调用方决定（例如管理面展示）。
func (h *SubmitHandler) LogAgentLoopReadiness(root string) SelfCheckReport {
	report := h.RunAgentLoopSelfCheck(context.Background(), root)
	failed := make([]string, 0, 4)
	for _, step := range report.Steps {
		if !step.Skipped && !step.OK {
			failed = append(failed, step.Name)
		}
	}
	if len(failed) == 0 {
		slog.Info("agent loop: 结构就绪（如需切换请设 "+GoAgentLoopEnv+"=1）",
			"enabled", goAgentLoopEnabled(), "override", describeOverride())
	} else {
		slog.Info("agent loop: 未就绪，保持引擎路径",
			"failed", strings.Join(failed, ","), "override", describeOverride())
	}
	return report
}

// describeOverride 描述环境变量覆盖情况（进日志）。
func describeOverride() string {
	if value, ok := goAgentLoopOverride(); ok {
		if value {
			return "env=on"
		}
		return "env=off"
	}
	return "env unset"
}

// resetAgentLoopDefault 清空默认值状态（**仅供测试**使用）。
func resetAgentLoopDefault() {
	agentLoopDefault.Store(false)
	agentLoopDefaultReason.Store("")
	agentLoopDefaultSet.Store(false)
}
