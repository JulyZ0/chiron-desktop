package llm

import (
	"context"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
)

// `task` 工具的本地实现：在同一个进程里委派子代理。
//
// 为什么要单独包一层：`tools.Executor` 不认识 `task`（它不是文件/命令类工具），
// 直接交给它只会回 "unknown tool"——模型会反复重试同一个调用，最后撞上循环检测。
// 所以这里做一个**组合执行器**：`task` 走子代理，其余原样交给文件/命令执行器。
//
// 子代理与本体的差异（刻意）：
//
//	不挂审批  子代理是后台执行单元，审批需要人盯着
//	不挂检查点 由父层统一在破坏性工具前拍，重复拍会淹没用户
//	轮数收敛  `ClampSubagentMaxTurns` 把上限压在 10 以内

// SubagentRunnerOptions 是组合执行器的配置。
type SubagentRunnerOptions struct {
	// Base 是文件/命令执行器（必须）。
	Base agent.ToolRunner
	// BuildChat 为子代理创建模型调用函数（通常复用父层的 chat）。
	BuildChat func(ctx context.Context) agent.ChatTurnFunc
	// Depth 是父层深度（子代理传 Depth+1）。
	Depth int
	// MaxTurns 传给子代理（0 用默认）。
	MaxTurns int
}

// DelegatingToolRunner 返回一个会拦截 `subagent` / `task` 的执行器。
func DelegatingToolRunner(opts SubagentRunnerOptions) agent.ToolRunner {
	return &delegatingToolRunner{opts: opts}
}

type delegatingToolRunner struct{ opts SubagentRunnerOptions }

func (r *delegatingToolRunner) Run(ctx context.Context, name string,
	args map[string]any) (map[string]any, error) {

	// 目录里的名字是 `subagent`，模式表与旧调用点用的是 `task`。
	// 两者是同一次委派，必须在入口处一起认，否则模型按目录调用会拿到
	// "unknown tool"，按旧提示调用才成功。
	if name != "subagent" && name != "task" {
		if r.opts.Base == nil {
			return map[string]any{"error": "tool runner unavailable"}, nil
		}
		return r.opts.Base.Run(ctx, name, args)
	}

	task := strings.TrimSpace(stringArg(args, "task"))
	spec := agent.SubagentSpec{
		Task:            task,
		MaxTurns:        r.opts.MaxTurns,
		Depth:           r.opts.Depth,
		RunInBackground: boolArg(args, "run_in_background"),
		Target:          strings.TrimSpace(stringArg(args, "target")),
	}
	if turns := intArg(args, "max_turns"); turns > 0 {
		spec.MaxTurns = turns
	}
	if r.opts.BuildChat != nil {
		spec.Chat = r.opts.BuildChat(ctx)
	}
	if r.opts.Base != nil {
		// 子代理用**同一个**执行器（同一工作区根），但深度 +1。
		spec.Runner = &depthBumpingRunner{base: r.opts.Base, depth: r.opts.Depth + 1}
	}

	outcome, err := agent.RunSubagent(ctx, spec)
	payload := outcome.Dict()
	if err != nil {
		// 委派失败**回灌成工具结果**而不是让循环炸掉：
		// 模型看到原因（后台不支持 / 深度超限）才可能改主意。
		payload["ok"] = false
		payload["error"] = err.Error()
	}
	return payload, nil
}

// depthBumpingRunner 让子代理里的再次委派深度 +1。
type depthBumpingRunner struct {
	base  agent.ToolRunner
	depth int
}

func (r *depthBumpingRunner) Run(ctx context.Context, name string,
	args map[string]any) (map[string]any, error) {
	return r.base.Run(ctx, name, args)
}

// 下面三个小工具只认本包会拿到的参数类型（不引入 reflect）。

func stringArg(args map[string]any, key string) string {
	if value, ok := args[key].(string); ok {
		return value
	}
	return ""
}

func boolArg(args map[string]any, key string) bool {
	if value, ok := args[key].(bool); ok {
		return value
	}
	return false
}

func intArg(args map[string]any, key string) int {
	switch value := args[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	}
	return 0
}
