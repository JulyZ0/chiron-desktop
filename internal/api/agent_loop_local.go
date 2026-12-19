package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/agentgoal"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	ctxcondense "github.com/JulyZ0/chiron-desktop/internal/context"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/evidence"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// 本地代理循环执行（P7-4）。
//
// **默认关闭**，由 `CHIRON_GO_AGENT_LOOP=1` 打开。理由：
//
//	引擎侧的代理运行时还带着大量能力（事件细粒度、上下文压缩、检查点钩子、
//	子代理、目标续跑……）。Go 侧现在能跑通"模型 ↔ 工具"的基本闭环，但**不是
//	功能等价的替代**。默认开启等于把这些能力悄悄换掉。
//
// 所以先做成可灰度开关：能验证链路、能出问题立刻关掉，产品行为不变。

// 本地编排器由 local_orchestrator.go 按配置指纹缓存；这里不再持有 sync.Once。

// GoAgentLoopEnv 是启用开关的变量名。
const GoAgentLoopEnv = "CHIRON_GO_AGENT_LOOP"

// LocalLoopOutcome 是一次本地循环的结果。
type LocalLoopOutcome struct {
	Content    string
	Turns      int
	ToolCalls  int
	StopReason string
	// Items 是从 todo_write 结果里解析出的清单（目标续跑要用）。
	Items []agentgoal.SubGoalItem
}

// RunLocalAgentTurn 用 Go 循环跑一轮对话。
//
// 不负责：落库、事件订阅、目标续跑——那些留在 `submitOnce` 里。
// 这里只做「把内容跑完，把过程推出去」，让调用方决定怎么记账。
func (h *SubmitHandler) RunLocalAgentTurn(ctx context.Context, userID, sessionID, content,
	root string, history []map[string]string, llmConfig map[string]interface{},
	chat agent.ChatTurnFunc) (LocalLoopOutcome, error) {
	return h.RunLocalAgentTurnDetailed(ctx, userID, sessionID, content, root, history,
		llmConfig, chat, nil)
}

// RunLocalAgentTurnDetailed 与 RunLocalAgentTurn 相同，但允许调用方预置证据收集器
// 并拿到工具明细（目标续跑需要）。
func (h *SubmitHandler) RunLocalAgentTurnDetailed(ctx context.Context, userID, sessionID,
	content, root string, history []map[string]string, llmConfig map[string]interface{},
	chat agent.ChatTurnFunc, collector *evidence.Collector) (LocalLoopOutcome, error) {

	outcome := LocalLoopOutcome{}
	if strings.TrimSpace(root) == "" {
		return outcome, errLocalLoopNoRoot
	}
	if chat == nil {
		return outcome, errLocalLoopNoChat
	}

	executor, err := tools.NewExecutor(root)
	if err != nil {
		return outcome, err
	}
	// 搜索后端每轮读取一次：管理员改配置后下一轮生效。
	executor.SetSearchConfig(loadSearchRuntimeConfig(ctx))

	// 网络策略每轮读取一次。全局 DB 不可用时**保持空**——执行器会
	// fail-closed 到 offline，而不是在配置读不到时把网络放开。
	if db.GlobalDBManager != nil {
		iso := effectiveIsolation(ctx, auth.GetClaims(ctx), "", sessionID)
		executor.NetworkPolicy = iso.NetworkPolicy
	}

	toolsMode := ""
	planPhase := ""
	if llmConfig != nil {
		toolsMode, _ = llmConfig["tools_mode"].(string)
		planPhase, _ = llmConfig["plan_phase"].(string)
	}

	// **登记运行**：控制接口（approval/answer/interrupt）靠它找到这次运行。
	registry := agent.DefaultRunRegistry()
	handle, regErr := registry.Register(ctx, sessionID, userID)
	if regErr != nil {
		return outcome, regErr
	}
	defer registry.Release(sessionID)

	// 会话归属 + 可选能力装配：必须在注册运行之后（ask_user 需要 handle）。
	executor.SetSession(sessionID, kbTenantString(auth.GetClaims(ctx)))

	// 技能目录：只列 auto_inject 的技能（正文由 skill_run 按需加载）。
	// 扫描失败不阻断本轮——技能是增强，不是前提。
	skillCatalog := ""
	if root != "" {
		store := &skillToolStore{root: root, tenant: subagentTenant(auth.GetClaims(ctx)), userID: userID}
		if listed, err := store.List(ctx); err == nil {
			skillCatalog = tools.BuildSkillCatalog(listed, tools.SkillBuildOptions{})
		}
	}
	messages := buildLoopMessagesWithSystem(history, content, localSystemPrompt(llmConfig, root, skillCatalog))
	model := ""
	if llmConfig != nil {
		if value, ok := llmConfig["model"].(string); ok {
			model = strings.TrimSpace(value)
		}
	}
	// 工具声明由调用方在构造 chat 时注入（见 BuildLocalChatFunc）。

	// 上下文压缩：`internal/context` 的逻辑包成 Compactor 注入循环。
	// 摘要函数为空时走**抽取式**压缩——仍能阻止历史无限膨胀，且不花模型调用。
	var summarizer ctxcondense.CondenseSummaryFunc
	if orchestrator, ok := h.localChat.(*gateway.Orchestrator); ok && orchestrator != nil {
		if modelFn := h.modelFn(); modelFn != nil {
			summarizer = llm.CondenseSummarizer(orchestrator, modelFn)
		}
	}
	compactor := llm.ContextCompactor(summarizer, llm.ContextCompactorOptions{})

	// 组合执行器：`task` 走子代理，其余交给文件/命令执行器。
	// 不包这一层的话，模型调 `task` 只会得到 "unknown tool" 并反复重试。
	runner := llm.DelegatingToolRunner(llm.SubagentRunnerOptions{
		Base: llm.ExecutorToolRunner(executor),
		BuildChat: func(ctx context.Context) agent.ChatTurnFunc {
			return chat
		},
	})

	// 受管运行时：清单缺失或 DB 不可用时静默跳过，回落系统解释器。
	if runtimeService := sharedRuntimeService(); runtimeService != nil {
		executor.RuntimeEnv = runtimeService.EnvProvider
		executor.Interpreters = runtimeService
	}

	executor.Deps = buildToolDeps(ctx, root, sessionID, userID, subagentTenant(auth.GetClaims(ctx)),
		handle, chat, h.localChat, runner, model)

	result := agent.RunLoop(ctx, chat, runner, agent.LoopOptions{
		Messages:  messages,
		MaxTurns:  h.loopMaxTurns(llmConfig),
		Approvals: handle,
		Compactor: compactor,
		// 结果落盘：超长工具输出存工作区，模型用 read_tool_result 翻页。
		SessionID: sessionID,
		// 用户/父代理的中途插话：每轮模型调用前消费一次。
		Steer: h.steer,
		Spill: func(spillSession, callID, text string) (string, bool) {
			return spillToolResult(root, spillSession, callID, text)
		},
		Archive: func(archiveSession, text string) (string, bool) {
			return archiveToolHistory(root, archiveSession, text)
		},
		// 检查点：破坏性工具执行前拍快照（可回滚）。
		Checkpoints: newLoopCheckpointHook(checkpointsEnabledForLoop(), sessionID,
			workspaceIDForRoot(ctx, root), kbTenantString(auth.GetClaims(ctx)), userID, root),
		OnCheckpoint: func(toolName string, err error) {
			if err != nil {
				slog.Warn("agent loop: checkpoint failed", "session", sessionID,
					"tool", toolName, "error", err)
				h.publish(broadcast.Event{
					Type: "notice", SessionID: sessionID,
					Data: map[string]any{
						"kind": "checkpoint_failed", "tool": toolName, "error": err.Error(),
					},
				})
				return
			}
			slog.Info("agent loop: checkpoint taken", "session", sessionID, "tool", toolName)
		},
		OnCompact: func(detail string) {
			slog.Info("agent loop: history compacted", "session", sessionID, "detail", detail)
			// 前端按 `compaction` + `saved_tokens` 显示"已压缩"提示；
			// 没有 saved_tokens 时它什么都不做（见 projectCompaction）。
			h.publish(broadcast.Event{
				Type: "compaction", SessionID: sessionID,
				Data: map[string]any{"detail": detail},
			})
		},
		// 工具事件：与前端 `useChatSse` 的契约逐字段对齐
		// （tool_call: id/name/arguments；tool_result: tool_call_id/content/error）。
		OnToolCall: func(call agent.ToolCallRequest, args map[string]any) {
			if collector != nil {
				collector.ObserveToolCall(call.ID, call.Name, call.Arguments)
			}
			h.publish(broadcast.Event{
				Type: "tool_call", SessionID: sessionID,
				Data: map[string]any{
					"id":        call.ID,
					"name":      call.Name,
					"arguments": call.Arguments,
				},
			})
		},
		OnToolResult: func(call agent.ToolCallRequest, payload string, failed bool) {
			if collector != nil {
				collector.ObserveToolResult(call.ID, call.Name, payload)
			}
			// todo_write 的结果里带完整清单 → 记下来交给目标判定。
			if call.Name == "todo_write" {
				if items, ok := parseTodoItems(payload); ok {
					outcome.Items = items
				}
			}
			event := map[string]any{
				"tool_call_id": call.ID,
				"content":      payload,
			}
			if failed {
				event["error"] = true
			}
			h.publish(broadcast.Event{
				Type: "tool_result", SessionID: sessionID, Data: event,
			})
		},
		OnTurn: func(turn int, reply agent.ChatTurn) {
			if strings.TrimSpace(reply.Content) == "" {
				return
			}
			h.publish(broadcast.Event{
				Type: "text", SessionID: sessionID,
				Data: engine.Event{Type: "text", Content: reply.Content},
			})
		},
		ToolGuard: localToolGuardFor(toolsMode, planPhase, root),
	})
	_ = model

	outcome.Content = result.Content
	outcome.Turns = result.Turns
	outcome.ToolCalls = result.ToolCalls
	outcome.StopReason = result.StopReason
	return outcome, result.Err
}

// localToolGuardFor 构造工具守卫：静态判定 + 按 tools_mode 决定确认。
//
// 判定顺序（不能被 mode 短路）：
//
//  1. 命令文本检查（逃逸/语法/路径/内置）——命中直接 block，
//     连 yolo 也不放行；
//  2. `agent.EvaluateTool`：密钥、路径逃逸、计划阶段、风险等级；
//  3. yolo 不再确认（用户明确选了最松的模式）。
//
// 之前这里只有一份写死的 4 个工具名单，完全不看 mode：
// `ask` 不会更严，`yolo` 也不会更松，用户改设置等于没改。
func localToolGuardFor(toolsMode, planPhase, root string) func(string, map[string]any) agent.ToolVerdict {
	mode := normalizeToolsMode(toolsMode)
	return func(name string, args map[string]any) agent.ToolVerdict {
		if reason := checkCommandTextForTool(name, args, root); reason != "" {
			return agent.ToolVerdict{
				Action:    agent.VerdictBlock,
				Reason:    reason,
				RiskLevel: agent.RiskHigh,
			}
		}
		verdict := agent.EvaluateTool(name, args, mode, planPhase, agent.DefaultToolPolicy{})
		if mode == ModeYOLO && verdict.Action == agent.VerdictConfirm {
			verdict.Action = agent.VerdictAllow
			verdict.Reason = ""
			verdict.RiskLevel = agent.RiskLow
		}
		return verdict
	}
}

// checkCommandTextForTool 对命令类工具做静态文本检查。
//
// 覆盖所有会执行 shell 的工具（CommandTools）；`run_in_background`
// 同样执行命令，只是不等待结果，不能漏掉。
func checkCommandTextForTool(name string, args map[string]any, root string) string {
	if _, isCommand := agent.CommandTools[name]; !isCommand {
		return ""
	}
	command := agent.CommandText(args)
	if strings.TrimSpace(command) == "" {
		return ""
	}
	reason := tools.CheckCommandText(tools.CheckCommandTextInput{
		Command: command,
		Dialect: tools.DialectOf(),
		CheckEscape: func(text string) string {
			check := tools.CheckEscape(text)
			if check.Blocked {
				return check.Reason
			}
			return ""
		},
		Reason: tools.CommandTextInput{
			SafeJoin: func(target string) error {
				_, err := tools.SafeJoin(root, target)
				return err
			},
		},
	})
	if reason != "" {
		return "command rejected: " + reason
	}
	return ""
}

// localSystemPrompt 组装本地循环的系统提示。
//
// 输入全部来自 llmConfig（模式、审批模式、计划阶段）与工作区根；
// `persona_prompt` 是 submitOnce 从租户 persona 注入的可选字段。
func localSystemPrompt(llmConfig map[string]interface{}, root, skillCatalog string) string {
	mode := ""
	persona := ""
	toolsMode := ""
	planPhase := ""
	if llmConfig != nil {
		mode, _ = llmConfig["mode"].(string)
		persona, _ = llmConfig["persona_prompt"].(string)
		toolsMode, _ = llmConfig["tools_mode"].(string)
		planPhase, _ = llmConfig["plan_phase"].(string)
	}
	tools := agent.DefaultModeConfig(mode).AllTools()
	prompt := agent.BuildSystemPrompt(agent.SystemPromptInput{
		Mode:       mode,
		Persona:    persona,
		WorkingDir: root,
		Tools:      tools,
		ToolsMode:  toolsMode,
		PlanPhase:  planPhase,
	})
	// 技能目录放在系统提示末尾：它随技能安装/禁用变化，不应挤占
	// 角色与工具规则的位置。空目录不产生任何文本。
	if strings.TrimSpace(skillCatalog) != "" {
		prompt += "\n\n" + skillCatalog
	}
	return prompt
}

// buildLoopMessages 拼起始消息：历史（截断）+ 本轮内容。
func buildLoopMessages(history []map[string]string, content string) []map[string]any {
	return buildLoopMessagesWithSystem(history, content, "")
}

// buildLoopMessagesWithSystem 在历史之前插入 system 消息。
//
// system 为空时行为与旧版一致（仅历史 + 本轮），便于裁剪构建与测试。
func buildLoopMessagesWithSystem(history []map[string]string, content, system string) []map[string]any {
	const maxHistory = 8
	start := 0
	if len(history) > maxHistory {
		start = len(history) - maxHistory
	}
	messages := make([]map[string]any, 0, len(history)-start+2)
	if strings.TrimSpace(system) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": system})
	}
	for _, item := range history[start:] {
		role := strings.TrimSpace(item["role"])
		text := item["content"]
		if role == "" || strings.TrimSpace(text) == "" {
			continue
		}
		if role != "user" && role != "assistant" && role != "tool" {
			continue
		}
		messages = append(messages, map[string]any{"role": role, "content": text})
	}
	messages = append(messages, map[string]any{"role": "user", "content": content})
	return messages
}

// 本地循环的前置错误。
var (
	errLocalLoopNoRoot = errors.New("workspace root is required for the local agent loop")
	errLocalLoopNoChat = errors.New("chat function is required for the local agent loop")
)

// loopMaxTurns 取轮数上限（与引擎侧默认值对齐）。
func (h *SubmitHandler) loopMaxTurns(llmConfig map[string]interface{}) int {
	_, defaultTurns := h.agentDefaults()
	if llmConfig != nil {
		if value, ok := llmConfig["max_turns"].(float64); ok && value > 0 {
			return int(value)
		}
	}
	return defaultTurns
}

// openAIToolDicts 把工具目录转成协议要求的声明结构。
//
// `parameters` 是 `json.RawMessage`，必须解成对象再放进去：
// 直接把原始字节塞进 map 会让 JSON 编码变成字符串化的二次转义，
// 模型侧收到的是"参数字符串"而不是"参数 schema"，工具就永远调不对。
func openAIToolDicts(load func() ([]tools.OpenAITool, error)) []map[string]any {
	decls, err := load()
	if err != nil || len(decls) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(decls))
	for _, decl := range decls {
		parameters := map[string]any{"type": "object"}
		if len(decl.Function.Parameters) > 0 {
			var parsed map[string]any
			if json.Unmarshal(decl.Function.Parameters, &parsed) == nil && parsed != nil {
				parameters = parsed
			}
		}
		out = append(out, map[string]any{
			"type": decl.Type,
			"function": map[string]any{
				"name":        decl.Function.Name,
				"description": decl.Function.Description,
				"parameters":  parameters,
			},
		})
	}
	return out
}

// filterToolDictsByMode 只保留当前模式声明的工具。
//
// 工具目录是"能不能跑"，模式表是"这个模式该不该给"。两层都过，模型才
// 不会在编码会话里看到电脑控制，也不会在通用会话里看到被砍掉的能力。
func filterToolDictsByMode(dicts []map[string]any, mode string) []map[string]any {
	allowed := agent.DefaultModeConfig(mode).ToolSet()
	out := make([]map[string]any, 0, len(dicts))
	for _, dict := range dicts {
		function, _ := dict["function"].(map[string]any)
		name, _ := function["name"].(string)
		if _, ok := allowed[name]; ok {
			out = append(out, dict)
		}
	}
	return out
}

// TryLocalTurn 在开关打开时用 Go 循环跑完这一轮，并负责落库与事件。
//
// 返回 handled=true 表示"这一轮已经跑完，调用方不要再转发引擎"。
// 落库三项与引擎路径对齐：用户消息（在 submitOnce 早已写过，这里只写助手消息）、
// `FinishTurn`（状态与 token）、以及结束事件。
//
// 失败策略：**不吞掉失败**——写回一条明确的错误文本并把 turn 标成 failed，
// 然后 handled=true。否则调用方会退回引擎路径再跑一遍，用户看到两份回复。
func (h *SubmitHandler) TryLocalTurn(ctx context.Context, userID, sessionID, content, turnID,
	root string, history []map[string]string, llmConfig map[string]interface{},
	goalBefore agentgoal.Goal) *turnResult {

	if !goAgentLoopEnabled() {
		return nil
	}
	caller, ok := h.localChatCaller(llmConfig)
	if !ok {
		// 没有编排器（一个 provider 都配不出来）→ 交给调用方给出可执行的提示。
		slog.Info("local agent loop: no orchestrator, no upstream to fall back to",
			"session", sessionID)
		return nil
	}
	if strings.TrimSpace(root) == "" {
		// 纯对话没有项目定位：给一个会话级工作目录，而不是直接放弃这一轮。
		// 历史上这里回退引擎，而引擎已经删了——等于每一轮空项目对话都失败。
		root = h.sessionWorkspaceRoot(sessionID)
	}
	if strings.TrimSpace(root) == "" {
		slog.Warn("local agent loop: workspace unavailable", "session", sessionID)
		return nil
	}

	model := ""
	mode := ""
	if llmConfig != nil {
		if value, ok := llmConfig["model"].(string); ok {
			model = strings.TrimSpace(value)
		}
		mode, _ = llmConfig["mode"].(string)
	}
	// 声明必须同时满足两件事：执行器能跑（ToOpenAITools 已过滤）+ 当前模式允许。
	// 少了第二层，code 模式也会看到桌面工具，normal 模式则没有理由不放行。
	declarations := filterToolDictsByMode(openAIToolDicts(tools.ToOpenAITools), mode)
	chat := llm.ChatTurnAdapter(caller, llm.ChatTurnOptions{
		Model:     model,
		TenantID:  int64(currentTenantID(ctx)),
		Tools:     declarations,
		MaxTokens: maxOutputTokensOf(llmConfig),
	})

	collector := evidence.NewCollector()
	outcome, runErr := h.RunLocalAgentTurnDetailed(ctx, userID, sessionID, content, root,
		history, llmConfig, chat, collector)

	storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancelStore()

	if runErr != nil {
		message := "本轮执行失败：" + runErr.Error()
		// **落库是增强，不是前提**：sessionMgr 缺失时（测试/裁剪构建）不能崩，
		// 事件照发、结论照回。
		if h.sessionMgr != nil {
			h.sessionMgr.SaveAssistantMessage(storeCtx, sessionID, message, "", turnID)
			if turnID != "" {
				h.sessionMgr.FinishTurn(storeCtx, turnID, "failed", runErr.Error(), model, 0, 0, 0)
			}
		}
		h.publish(broadcast.Event{
			Type: "text", SessionID: sessionID,
			Data: engine.Event{Type: "text", Content: message},
		})
		h.publishLoopDone(sessionID, outcome, "failed")
		// 失败不推进目标：让调用方停下，而不是带动 goal 继续跑。
		return nil
	}

	// 模型"成功"返回了空内容：既没有文本，也没有工具调用。
	//
	// 这条分支要单独处理，否则会掉进 host 证据判定：`answered` 判成 owed →
	// 续跑 → 又是空内容 → 再续跑……用户看到的就是刷屏的「本轮未完成」。
	// 重试同一个请求不可能得到不同结果，所以这里直接给结论并结束本轮。
	//
	// 返回 Outcome=None 是刻意的：结论已经用一条明确的助手消息告诉用户了，
	// 再让证据判定补一句「本轮未完成」只会重复同一件事。
	if strings.TrimSpace(outcome.Content) == "" && outcome.ToolCalls == 0 {
		message := emptyCompletionMessage(outcome.StopReason)
		if h.sessionMgr != nil {
			h.sessionMgr.SaveAssistantMessage(storeCtx, sessionID, message, "", turnID)
			if turnID != "" {
				h.sessionMgr.FinishTurn(storeCtx, turnID, "failed", message, model, 0, 0, 0)
			}
		}
		h.publish(broadcast.Event{
			Type: "text", SessionID: sessionID,
			Data: engine.Event{Type: "text", Content: message},
		})
		h.publishLoopDone(sessionID, outcome, "failed")
		slog.Warn("local agent loop: model returned an empty completion",
			"session", sessionID, "stop_reason", outcome.StopReason, "turns", outcome.Turns)
		return &turnResult{Report: &agentgoal.Report{Outcome: agentgoal.None}, Items: outcome.Items}
	}

	// 走到这里说明本轮确实产出了文本，可以正常落库。
	if h.sessionMgr != nil {
		h.sessionMgr.SaveAssistantMessage(storeCtx, sessionID, outcome.Content, "", turnID)
		if turnID != "" {
			h.sessionMgr.FinishTurn(storeCtx, turnID, "ok", "", model, 0, 0, 0)
		}
	}
	h.publishLoopDone(sessionID, outcome, "ok")

	items := outcome.Items
	if len(items) == 0 {
		items = goalBefore.Items
	}
	report := agentgoal.Evaluate(collector, agentgoal.Signals{
		HasError:  false,
		HasAnswer: strings.TrimSpace(outcome.Content) != "",
		Pending:   agentgoal.PendingOf(items),
		Cancelled: ctx.Err() != nil,
		// 本地循环没有 token 预算事件流，BudgetAxis 留空（引擎侧才有）。
	})
	acceptance := agentgoal.Acceptance(goalBefore, report, collector)
	if raw, marshalErr := json.Marshal(completionPayload{report, acceptance}); marshalErr == nil {
		h.publish(broadcast.Event{
			Type: "completion", SessionID: sessionID,
			Data: engine.Event{Type: "completion", Content: string(raw)},
		})
	}
	return &turnResult{Report: &report, Items: items}
}

// publishLoopDone 推一条结束事件，前端据此收起"正在输入"。
func (h *SubmitHandler) publishLoopDone(sessionID string, outcome LocalLoopOutcome, status string) {
	h.publish(broadcast.Event{
		Type: "done", SessionID: sessionID,
		Data: map[string]any{
			"status":      status,
			"stop_reason": outcome.StopReason,
			"turns":       outcome.Turns,
			"tool_calls":  outcome.ToolCalls,
			"via":         "go-agent-loop",
		},
	})
}

// localChatCaller 取本地编排器（按当前配置缓存；构建失败返回 false）。
//
// 编排器必须能反映"管理端刚配的 key"：`localOrchestrator` 按配置指纹缓存，
// 加/换/禁用 key 或改端点后下一轮就会重建（历史实现是 sync.Once，永远用第一份）。
func (h *SubmitHandler) localChatCaller(llmConfig map[string]interface{}) (llm.ChatCaller, bool) {
	if h == nil {
		return nil, false
	}
	// 自检/测试可注入替身：这样"能不能跑"与"provider 配没配"可以分开验证。
	if h.localChat != nil {
		return h.localChat, true
	}
	if h.agentCfg == nil {
		return nil, false
	}
	orchestrator, err := localOrchestrator(context.Background(), h.agentCfg.AppSecret)
	if err != nil || orchestrator == nil {
		if err != nil {
			slog.Warn("local agent loop: orchestrator unavailable", "error", err)
		}
		return nil, false
	}
	return orchestrator, true
}

// localChatUnavailableReason 给出"本地循环跑不起来"的可执行原因。
//
// 为什么需要它：引擎已经删了，退回引擎的路径只剩一个 stub，用户看到的
// "Service temporarily unavailable" 完全指不到问题在哪。这里把缺的那一步说清楚。
func (h *SubmitHandler) localChatUnavailableReason(ctx context.Context) string {
	if h == nil || h.agentCfg == nil {
		return "服务未就绪（缺少运行时配置），请重启应用后重试。"
	}
	if _, err := localOrchestrator(ctx, h.agentCfg.AppSecret); err != nil {
		return "还没有可用的模型服务商：「后台管理 → 服务商管理」添加 API Key，" +
			"再到「模型配置」点「重新发现」或手动添加模型。（" + err.Error() + "）"
	}
	if enabled, reason := AgentLoopDefault(); !enabled && reason != "" {
		return "本地代理循环被关闭了：" + reason + "。清掉 CHIRON_GO_AGENT_LOOP 后重启应用。"
	}
	return "模型服务商已配置，但本轮未能启动执行环境，请重试；若持续失败请查看应用日志。"
}

// emptyCompletionMessage 给出"模型返回空内容"时用户真正能照做的动作。
//
// 只说"没有答复"没法指导任何人：这种情况唯一的出路是查服务商/模型配置，
// 或者把该模型的输出上限调大——推理型模型常把预算全花在思考上，正文为空。
func emptyCompletionMessage(stopReason string) string {
	var b strings.Builder
	b.WriteString("模型这次没有返回任何内容（既没有文本，也没有工具调用），所以这一轮没有答复。\n\n")
	b.WriteString("请依次检查：\n")
	b.WriteString("1) 「后台管理 → 服务商管理」里的 API Key 是否有效、额度是否用尽；\n")
	b.WriteString("2) 「模型配置」里该模型当前是否可用（换一个模型试最快）；\n")
	b.WriteString("3) 该模型的最大输出 tokens 是否过小——推理型模型会把预算全部用在思考上，正文为空。\n")
	if reason := strings.TrimSpace(stopReason); reason != "" {
		b.WriteString("\n（本轮停止原因：")
		b.WriteString(reason)
		b.WriteString("）")
	}
	return b.String()
}

// sessionWorkspaceRoot 给"没有项目的对话"一个可用的工作目录。
//
// 本地代理循环的工具都要在一个工作区根里跑；纯对话没有项目定位时 root 为空。
// 这里退回 `<StorageRoot>/workspaces/<session>`，按需创建、权限 0700——既保证
// 会话之间不串目录，也保证工具没有绝对路径逃逸到用户主目录。
func (h *SubmitHandler) sessionWorkspaceRoot(sessionID string) string {
	if h == nil || h.agentCfg == nil {
		return ""
	}
	base := strings.TrimSpace(h.agentCfg.StorageRoot)
	if base == "" {
		return ""
	}
	safe := safePathSegment(sessionID)
	if safe == "" {
		return ""
	}
	root := filepath.Join(base, "workspaces", safe)
	if err := os.MkdirAll(root, 0o700); err != nil {
		slog.Warn("local agent loop: create session workspace failed",
			"session", sessionID, "root", root, "error", err)
		return ""
	}
	return root
}

// safePathSegment 把会话 id 收敛成单层目录名（只留 [a-z0-9-_]）。
//
// 故意不放行 '.'：拼出来的名字要当作单个目录段用，".." 之类的段一旦被允许，
// 路径遍历就只差一个拼写。会话 id 是 UUID，不需要点。
func safePathSegment(raw string) string {
	lowered := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range lowered {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	return strings.Trim(b.String(), "-_")
}

// maxOutputTokensOf 从 llm_config 里取 max_tokens（缺省 0 表示用 provider 默认）。
func maxOutputTokensOf(llmConfig map[string]interface{}) int {
	if llmConfig == nil {
		return 0
	}
	switch value := llmConfig["max_tokens"].(type) {
	case float64:
		return int(value)
	case int:
		return value
	}
	return 0
}

// currentTenantID 取当前租户号（用于路由/限流；缺失为 0）。
func currentTenantID(ctx context.Context) int16 {
	if claims := auth.GetClaims(ctx); claims != nil {
		return claims.TenantID
	}
	return 0
}

// modelFn 提供默认模型名（与标题生成共用同一来源）。
func (h *SubmitHandler) modelFn() func() string {
	if h.titleModel != nil {
		return h.titleModel
	}
	return nil
}

// workspaceIDForRoot 由工作区根反查工作区 id（拍检查点行需要它）。
//
// 查不到就返回空串：`CreatePlainCheckpointLocal` 会因缺少 workspace 而拒绝，
// 钩子把失败报出来——**不猜一个 id**，那会写出指向别的项目的检查点。
func workspaceIDForRoot(ctx context.Context, root string) string {
	if db.GlobalDBManager == nil || strings.TrimSpace(root) == "" {
		return ""
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id FROM session_map_workspaces WHERE root_path = $1 LIMIT 1`, root)
	if err != nil || row == nil {
		return ""
	}
	return kbText(row["id"])
}

// publish 是 nil 安全的事件发布。
//
// 为什么要包一层：自检的干跑、裁剪构建、测试里 `eventHub` 都可能为空。
// 直接调 `h.eventHub.Publish` 会在 nil 上取锁 → panic，
// 而"没有事件总线"只是少了推送，不该把整轮跑挂掉。
func (h *SubmitHandler) publish(event broadcast.Event) {
	if h == nil || h.eventHub == nil {
		return
	}
	h.eventHub.Publish(event)
}
