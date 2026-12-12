package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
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

// 本地编排器只构建一次：provider 目录 + key 的解析不该每轮重做。
var (
	localOrchestratorOnce sync.Once
	localOrchestrator     *gateway.Orchestrator
	localOrchestratorErr  error
)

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

	// **登记运行**：控制接口（approval/answer/interrupt）靠它找到这次运行。
	registry := agent.DefaultRunRegistry()
	handle, regErr := registry.Register(ctx, sessionID, userID)
	if regErr != nil {
		return outcome, regErr
	}
	defer registry.Release(sessionID)

	messages := buildLoopMessages(history, content)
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

	result := agent.RunLoop(ctx, chat, runner, agent.LoopOptions{
		Messages:  messages,
		MaxTurns:  h.loopMaxTurns(llmConfig),
		Approvals: handle,
		Compactor: compactor,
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
		ApprovalGate: localApprovalGate,
	})
	_ = model

	outcome.Content = result.Content
	outcome.Turns = result.Turns
	outcome.ToolCalls = result.ToolCalls
	outcome.StopReason = result.StopReason
	return outcome, result.Err
}

// localApprovalGate 决定哪些工具需要人工确认。
//
// 只拦**破坏性**工具：读文件、列目录、搜索这些让用户逐次点确认只会把体验毁掉，
// 而删除/执行命令一旦误操作不可逆。名单与前端"需要确认"的提示保持一致。
func localApprovalGate(name string, args map[string]any) bool {
	switch name {
	case "delete_file", "edit_file", "write_file", "execute_command":
		return true
	}
	return false
}

// buildLoopMessages 拼起始消息：历史（截断）+ 本轮内容。
func buildLoopMessages(history []map[string]string, content string) []map[string]any {
	const maxHistory = 8
	start := 0
	if len(history) > maxHistory {
		start = len(history) - maxHistory
	}
	messages := make([]map[string]any, 0, len(history)-start+1)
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
		// 没有编排器（未配 provider/key）→ 保持原路径，不做空实现。
		slog.Info("local agent loop: no orchestrator, falling back to engine",
			"session", sessionID)
		return nil
	}
	if strings.TrimSpace(root) == "" {
		slog.Info("local agent loop: no workspace root, falling back to engine",
			"session", sessionID)
		return nil
	}

	model := ""
	if llmConfig != nil {
		if value, ok := llmConfig["model"].(string); ok {
			model = strings.TrimSpace(value)
		}
	}
	declarations := openAIToolDicts(tools.ToOpenAITools)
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

	if h.sessionMgr != nil {
		if strings.TrimSpace(outcome.Content) != "" {
			h.sessionMgr.SaveAssistantMessage(storeCtx, sessionID, outcome.Content, "", turnID)
		}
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

// localChatCaller 取本地编排器（进程内复用；构建失败返回 false）。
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
	localOrchestratorOnce.Do(func() {
		built, buildErr := llm.BuildFromEnv(llm.EnvBuildOptions{AppSecret: h.agentCfg.AppSecret})
		if buildErr != nil {
			localOrchestratorErr = buildErr
			return
		}
		localOrchestrator = built.Orchestrator
	})
	if localOrchestratorErr != nil || localOrchestrator == nil {
		return nil, false
	}
	return localOrchestrator, true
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
