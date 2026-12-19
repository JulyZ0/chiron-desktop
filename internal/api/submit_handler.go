package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/agentgoal"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/evidence"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/session"
	"github.com/redis/go-redis/v9"
)

func (h *SubmitHandler) agentDefaults() (int, int) {
	maxOutputTokens, defaultMaxTurns := DefaultMaxOutputTokens, DefaultMaxTurns
	if h.agentCfg != nil {
		if h.agentCfg.AgentMaxOutputTokens > 0 {
			maxOutputTokens = h.agentCfg.AgentMaxOutputTokens
		}
		if h.agentCfg.AgentDefaultMaxTurns > 0 {
			defaultMaxTurns = h.agentCfg.AgentDefaultMaxTurns
		}
	}
	return maxOutputTokens, defaultMaxTurns
}

func (h *SubmitHandler) turnTimeout() time.Duration {
	if h.agentCfg != nil && h.agentCfg.AgentSubmitTimeout > 0 {
		return h.agentCfg.AgentSubmitTimeout
	}
	return DefaultAgentTimeout
}

func (h *SubmitHandler) goalTimeout() time.Duration {
	if h.agentCfg != nil && h.agentCfg.AgentGoalTimeout > 0 {
		return h.agentCfg.AgentGoalTimeout
	}
	return DefaultAgentTimeout
}

func submitChainTimeout(turnLimit, goalLimit time.Duration) time.Duration {
	if turnLimit < DefaultAgentTimeout {
		turnLimit = DefaultAgentTimeout
	}
	if goalLimit < turnLimit {
		return turnLimit
	}
	return goalLimit
}

func applyMaxOutputDefault(llmConfig map[string]interface{}, maxOutputTokens int) {
	if llmConfig == nil {
		return
	}
	if _, ok := llmConfig["max_tokens"]; ok {
		return
	}
	llmConfig["max_tokens"] = maxOutputTokens
}

type SubmitHandler struct {
	python     *engine.UpstreamClient
	sessionMgr *session.Manager
	eventHub   *broadcast.Hub
	agentCfg   *config.Config
	// titleChat 为 nil 时标题走引擎；接上 `(*gateway.Orchestrator).Chat` 后走本地。
	titleChat gateway.TitleChatFunc
	// titleModel 提供默认模型名（Go 侧 provider 目录构建出来后注入）。
	titleModel func() string
	// steer 是插话队列：本进程有活动运行时才用它（见 HandleSteerLocally）。
	steer *agent.SteerQueue
	// localChat 为测试/自检注入的编排器替身；生产中为 nil（走真实编排器）。
	localChat llm.ChatCaller
}

func NewSubmitHandler(python *engine.UpstreamClient, sessionMgr *session.Manager, eventHub *broadcast.Hub, agentCfg *config.Config) *SubmitHandler {
	return &SubmitHandler{
		python:     python,
		sessionMgr: sessionMgr,
		eventHub:   eventHub,
		agentCfg:   agentCfg,
		steer:      agent.NewSteerQueue(),
	}
}

// failTurnWithoutUpstream 在没有上游可用时收尾一轮：落库 + 告诉用户原因。
//
// 三条都要，缺一条就会让用户困惑：
//   - FinishTurn 记失败原因（管理面/审计能看到）
//   - SaveAssistantMessage 把原因写成一条助手消息（刷新后仍然可见，历史不丢）
//   - publish text 事件（当轮就能看到，不用等刷新）
func (h *SubmitHandler) failTurnWithoutUpstream(ctx context.Context, sessionID, turnID, reason string) {
	if h.sessionMgr != nil {
		storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if turnID != "" {
			h.sessionMgr.FinishTurn(storeCtx, turnID, "failed", reason, "", 0, 0, 0)
		}
		h.sessionMgr.SaveAssistantMessage(storeCtx, sessionID, reason, "", turnID)
		cancelStore()
	}
	h.publish(broadcast.Event{
		Type: "text", SessionID: sessionID,
		Data: engine.Event{Type: "text", Content: reason},
	})
}

func (h *SubmitHandler) SubmitApproval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID  string `json:"session_id"`
		ToolCallID string `json:"tool_call_id"`
		Approved   bool   `json:"approved"`
		Decision   string `json:"decision,omitempty"`
		Arguments  string `json:"arguments,omitempty"`
		Reason     string `json:"reason"`
		UserID     string `json:"user_id,omitempty"`
		RunToken   string `json:"run_token,omitempty"`
	}
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	if req.SessionID == "" || req.ToolCallID == "" {
		BadRequest(w, "session_id and tool_call_id are required")
		return
	}
	switch req.Decision {
	case "", "approve", "reject":
	case "edit":
		if strings.TrimSpace(req.Arguments) == "" {
			BadRequest(w, "decision=edit requires 'arguments'")
			return
		}
	default:
		BadRequest(w, "unknown decision: "+req.Decision)
		return
	}
	// **本地优先**（P7-4）：本进程持有该会话运行就直接投递，不再绕引擎；
	// 没有本地运行时才转发——引擎可能仍持有该会话的 runtime。
	if local := HandleApprovalLocally(req.SessionID, req.ToolCallID, req.UserID,
		req.RunToken, req.Decision, parseApprovalArguments(req.Arguments), req.Reason); local.Handled {
		JSON(w, local.Status, APIResponse{Success: true, Data: local.Payload})
		return
	}
	var out map[string]any
	if claims := auth.GetClaims(r.Context()); claims != nil {
		req.UserID = claims.UserID
	}
	routeCtx := engine.WithRunAffinity(r.Context(), req.SessionID)
	if rec, ok := engine.RunOwner(routeCtx, req.SessionID); ok {
		req.RunToken = rec.RunToken
	}
	if err := h.python.PostJSON(routeCtx, "/v1/agent/approval", req, &out); err != nil {
		slog.Error("approval: python proxy failed", "session", req.SessionID, "error", err)
		InternalError(w, "approval proxy failed")
		return
	}
	JSON(w, http.StatusOK, APIResponse{Success: true, Data: out})
}

func (h *SubmitHandler) SubmitAnswer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID  string `json:"session_id"`
		ToolCallID string `json:"tool_call_id"`
		Answer     string `json:"answer"`
		UserID     string `json:"user_id,omitempty"`
		RunToken   string `json:"run_token,omitempty"`
	}
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	if req.SessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	if req.ToolCallID == "" {
		BadRequest(w, "tool_call_id is required")
		return
	}
	if strings.TrimSpace(req.Answer) == "" {
		BadRequest(w, "answer is required")
		return
	}
	if local := HandleAnswerLocally(req.SessionID, req.ToolCallID, req.UserID,
		req.RunToken, req.Answer); local.Handled {
		JSON(w, local.Status, APIResponse{Success: true, Data: local.Payload})
		return
	}
	var out map[string]any
	if claims := auth.GetClaims(r.Context()); claims != nil {
		req.UserID = claims.UserID
	}
	routeCtx := engine.WithRunAffinity(r.Context(), req.SessionID)
	if rec, ok := engine.RunOwner(routeCtx, req.SessionID); ok {
		req.RunToken = rec.RunToken
	}
	if err := h.python.PostJSON(routeCtx, "/v1/agent/answer", req, &out); err != nil {
		slog.Error("answer: python proxy failed", "session", req.SessionID, "error", err)
		InternalError(w, "answer proxy failed")
		return
	}
	JSON(w, http.StatusOK, APIResponse{Success: true, Data: out})
}

func (h *SubmitHandler) SubmitInterrupt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"session_id"`
		UserID    string `json:"user_id,omitempty"`
		RunToken  string `json:"run_token,omitempty"`
	}
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	if req.SessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	if claims := auth.GetClaims(r.Context()); claims != nil {
		req.UserID = claims.UserID
	}
	// **本地优先**（P7-4）：本进程持有运行就直接中止并摘册。
	if local := HandleInterruptLocally(req.SessionID, req.UserID, req.RunToken); local.Handled {
		JSON(w, local.Status, APIResponse{Success: true, Data: local.Payload})
		return
	}
	routeCtx := engine.WithRunAffinity(r.Context(), req.SessionID)
	if rec, ok := engine.RunOwner(routeCtx, req.SessionID); ok {
		req.RunToken = rec.RunToken
	}
	var out map[string]any
	if err := h.python.PostJSON(routeCtx, "/v1/agent/interrupt", req, &out); err != nil {
		slog.Error("interrupt: python proxy failed", "session", req.SessionID, "error", err)
		InternalError(w, "interrupt proxy failed")
		return
	}
	JSON(w, http.StatusOK, APIResponse{Success: true, Data: out})
}

func (h *SubmitHandler) SubmitSteer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"session_id"`
		UserID    string `json:"user_id,omitempty"`
		RunToken  string `json:"run_token,omitempty"`
		Text      string `json:"text"`
	}
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	if req.SessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		BadRequest(w, "text is required")
		return
	}
	if claims := auth.GetClaims(r.Context()); claims != nil {
		req.UserID = claims.UserID
	}
	// 本地插话：**仅当本进程持有该会话运行**（由 HandleSteerLocally 判定）。
	if local := HandleSteerLocally(h.steer, req.SessionID, req.Text, "user"); local.Handled {
		JSON(w, local.Status, APIResponse{Success: true, Data: local.Payload})
		return
	}
	routeCtx := engine.WithRunAffinity(r.Context(), req.SessionID)
	if rec, ok := engine.RunOwner(routeCtx, req.SessionID); ok {
		req.RunToken = rec.RunToken
	}
	var out map[string]any
	if err := h.python.PostJSON(routeCtx, "/v1/agent/steer", req, &out); err != nil {
		slog.Error("steer: python proxy failed", "session", req.SessionID, "error", err)
		InternalError(w, "steer proxy failed")
		return
	}
	if ok, _ := out["ok"].(bool); !ok {
		reason, _ := out["error"].(string)
		JSON(w, steerStatus(reason), APIResponse{Success: false, Error: reason})
		return
	}
	JSON(w, http.StatusOK, APIResponse{Success: true, Data: out})
}

func steerStatus(reason string) int {
	switch {
	case strings.Contains(reason, "not session owner"):
		return http.StatusForbidden
	case strings.Contains(reason, "rate limited"):
		return http.StatusTooManyRequests
	case strings.Contains(reason, "no active agent"), strings.Contains(reason, "stale run token"):
		return http.StatusConflict
	case strings.Contains(reason, "too long"), strings.Contains(reason, "is required"):
		return http.StatusBadRequest
	default:
		return http.StatusConflict
	}
}

const GoalEnforceKey = "goal_enforce"

const GoalEnforceSource = "goal_enforce"

type goalEnforceContext struct {
	Round      int    `json:"round"`
	BudgetAxis string `json:"budget_axis,omitempty"`
	Pending    int    `json:"pending,omitempty"`
}

const goalKeyPrefix = "goal:"

const goalTTL = 24 * time.Hour

func (h *SubmitHandler) HandleSubmit(ctx context.Context, userID, sessionID, content string, llmConfig, workbenchCtx map[string]interface{}, attachments []map[string]interface{}) {
	defer h.eventHub.Publish(broadcast.Event{
		Type:      "turn_done",
		SessionID: sessionID,
		Data:      map[string]string{"session_id": sessionID},
	})

	goal := h.loadGoal(ctx, sessionID)
	if goal == nil || goal.Terminal() {
		goalID, _ := id.UUID()
		g := agentgoal.NewGoal(goalID, sessionID, content, time.Now().Unix())
		goal = &g
	}
	// 新的用户提问 = 新的开始：跨轮残留的"连续无进展"计数不能带进来。
	fresh := goal.StartTurn()
	goal = &fresh

	msg := content
	engineMsg := expandFileRefs(ctx, sessionID, content)
	wb := workbenchCtx
	atts := attachments
	firstSegment := true
	for {
		res := h.submitOnce(ctx, userID, sessionID, msg, engineMsg, llmConfig, wb, atts, *goal)
		atts = nil
		engineMsg = ""
		if res == nil || res.Report == nil {
			return
		}
		if firstSegment {
			firstSegment = false
			model, _ := llmConfig["model"].(string)
			go h.maybeGenerateTitle(ctx, sessionID, userID, content, model)
		}
		*goal = goal.SetItems(res.Items)
		advanced, cont := agentgoal.Advance(*goal, *res.Report, time.Now().Unix())
		*goal = advanced
		h.saveGoal(ctx, *goal)
		if !cont || ctx.Err() != nil {
			// 循环停下时把目标的终态原因写进日志：用户只会看到最后一帧
			// 「本轮未完成」，"为什么不再重试"必须能在服务端查到。
			if goal.Terminal() && goal.LastReason != "" {
				slog.Info("goal loop stopped",
					"session", sessionID, "status", goal.Status,
					"rounds", goal.TotalRounds, "reason", goal.LastReason)
			}
			return
		}
		msg = goalEnforcePromptFor(*goal, res.Report)
		wb = withGoalEnforceContext(workbenchCtx, goalEnforceContext{
			Round:      goal.TotalRounds,
			BudgetAxis: res.Report.BudgetAxis,
			Pending:    len(res.Report.Pending),
		})
		h.eventHub.Publish(broadcast.Event{
			Type:      "goal_continuation",
			SessionID: sessionID,
			Data: map[string]interface{}{
				"round":       goal.TotalRounds,
				"pending":     len(res.Report.Pending),
				"budget_axis": res.Report.BudgetAxis,
			},
		})
	}
}

func (h *SubmitHandler) loadGoal(ctx context.Context, sessionID string) *agentgoal.Goal {
	if db.Redis == nil || sessionID == "" {
		return nil
	}
	res := db.Redis.Do(ctx, "GET", db.RedisKey(goalKeyPrefix+sessionID))
	if res.Err() != nil {
		return nil
	}
	raw, err := res.Text()
	if err != nil || raw == "" {
		return nil
	}
	var g agentgoal.Goal
	if json.Unmarshal([]byte(raw), &g) != nil {
		return nil
	}
	return &g
}

func (h *SubmitHandler) saveGoal(ctx context.Context, g agentgoal.Goal) {
	if db.Redis == nil || g.SessionID == "" {
		return
	}
	b, err := json.Marshal(g)
	if err != nil {
		return
	}
	if err := db.Redis.Do(
		ctx, "SET", db.RedisKey(goalKeyPrefix+g.SessionID), string(b),
		"EX", fmt.Sprintf("%d", int(goalTTL.Seconds())),
	).Err(); err != nil {
		slog.Warn("save goal state failed", "session", g.SessionID, "error", err)
	}
}

type turnResult struct {
	Report *agentgoal.Report
	Items  []agentgoal.SubGoalItem
}

type completionPayload struct {
	agentgoal.Report
	Acceptance agentgoal.AcceptanceReport `json:"acceptance"`
}

func (h *SubmitHandler) submitOnce(ctx context.Context, userID, sessionID, content, engineContent string, llmConfig, workbenchCtx map[string]interface{}, attachments []map[string]interface{}, goalBefore agentgoal.Goal) *turnResult {
	ctx, cancel := context.WithTimeout(ctx, h.turnTimeout())
	defer cancel()
	ctx = engine.WithSession(ctx, sessionID)

	const storeWriteTimeout = 10 * time.Second
	storeCtxFor := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.WithoutCancel(ctx), storeWriteTimeout)
	}

	clientMsgID := ""
	if v, ok := llmConfig["client_msg_id"].(string); ok {
		clientMsgID = strings.TrimSpace(v)
		delete(llmConfig, "client_msg_id")
	}
	if clientMsgID != "" && db.Redis != nil && sessionID != "" {
		dedupKey := db.RedisKey("submit:dedup:" + sessionID + ":" + clientMsgID)
		res := db.Redis.Do(ctx, "SET", dedupKey, "1", "NX", "EX", "300")
		if err := res.Err(); err != nil {
			if err == redis.Nil {
				slog.Info("submit deduplicated (already processing)",
					"session", sessionID, "client_msg_id", clientMsgID)
				return nil
			}
			slog.Warn("submit dedup unavailable, proceeding", "error", err)
		}
	}

	turnID, turnIDErr := id.UUID()
	if turnIDErr != nil {
		slog.Warn("turn: generate id failed, turn tracking disabled", "error", turnIDErr)
		turnID = ""
	}
	turnStarted := time.Now()
	msgSource := ""
	if _, ok := workbenchCtx[GoalEnforceKey]; ok {
		msgSource = GoalEnforceSource
	}
	{
		sctx, cancelStore := storeCtxFor()
		h.sessionMgr.SaveUserMessage(sctx, sessionID, userID, content, turnID, msgSource)
		if turnID != "" {
			h.sessionMgr.CreateTurn(sctx, turnID, sessionID, userID, msgSource)
		}
		cancelStore()
	}

	histMsgs := make([]map[string]string, 0)
	if hist, err := h.sessionMgr.GetMessages(ctx, sessionID, 50); err == nil && len(hist) > 0 {
		const maxHistory = 8
		start := 0
		if len(hist) > maxHistory {
			start = len(hist) - maxHistory
		}
		for _, m := range hist[start:] {
			if (m.Role == "user" || m.Role == "assistant" || m.Role == "tool") && m.Content != "" {
				content := m.Content
				if m.Role == "assistant" {
					content = stripThinkingBlocks(content)
					if content == "" {
						continue
					}
				}
				histMsgs = append(histMsgs, map[string]string{"role": m.Role, "content": content})
			}
		}
	}

	maxOutputTokens, defaultMaxTurns := h.agentDefaults()
	if llmConfig != nil {
		if mt, ok := llmConfig["max_turns"].(float64); ok && mt > 0 {
			defaultMaxTurns = int(mt)
		}
	}
	engineText := engineContent
	if engineText == "" {
		engineText = content
	}
	pythonReq := map[string]interface{}{
		"session_id":       sessionID,
		"user_id":          userID,
		"content":          engineText,
		"history":          histMsgs,
		"max_turns":        defaultMaxTurns,
		"turn_id":          turnID,
		"detach_on_cancel": false,
	}
	if len(attachments) > 0 {
		pythonReq["attachments"] = attachments
	}
	explicit := map[string]string{}
	if llmConfig != nil {
		if v, ok := llmConfig["mode"].(string); ok && v != "" {
			explicit["mode"] = v
		}
		if v, ok := llmConfig["tools_mode"].(string); ok && v != "" {
			explicit["tools_mode"] = normalizeToolsMode(v)
		}
		if v, ok := llmConfig["model"].(string); ok && v != "" {
			explicit["model"] = v
		}
	}
	var tenantID int16
	if claims := auth.GetClaims(ctx); claims != nil {
		tenantID = claims.TenantID
		if tenantID == 0 {
			tenantID = parseTenantID(claims.UserID)
		}
	}
	pythonReq["tenant_id"] = tenantID
	agentCfg := ResolveSessionAgentConfig(ctx, db.Redis, tenantStr(tenantID), userID, sessionID, explicit)
	if llmConfig == nil {
		llmConfig = map[string]interface{}{}
	}
	applyMaxOutputDefault(llmConfig, maxOutputTokens)
	applyResolvedLLMConfig(ctx, llmConfig, agentCfg)
	applyPlanEpoch(ctx, db.Redis, llmConfig, sessionID)
	pythonReq["llm_config"] = llmConfig
	projectClaims := auth.GetClaims(ctx)
	loc, hasLocatorRow := projectLocatorForSession(ctx, sessionID)
	root, hasRoot := projectRootFromLocator(projectClaims, loc, hasLocatorRow)
	projectID, hasProject := "", false
	if hasLocatorRow && loc.ID != "" {
		projectID, hasProject = loc.ID, true
	}
	hasLocator := hasLocatorRow && (loc.ID != "" || loc.RootPath != "")
	if hasLocator && loc.Provider == smProviderClient && projectClaims != nil {
		mirror, mirrErr := ensureProjectMirror(ctx, smTenant(projectClaims), projectClaims.UserID, loc)
		if mirrErr != nil {
			h.eventHub.Publish(broadcast.Event{
				Type: "text", SessionID: sessionID,
				Data: engine.Event{
					Type:    "text",
					Content: "无法读取设备上的项目文件：" + mirrErr.Error(),
				},
			})
			return nil
		}
		root = mirror
		hasRoot = true
		if deviceWriteAllowed(ctx, loc.ID) {
			defer func() {
				tctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				if err := syncProjectMirrorBack(tctx, smTenant(projectClaims), projectClaims.UserID, loc); err != nil {
					slog.Warn("project mirror sync failed", "session", sessionID, "error", err)
				}
			}()
		} else {
			h.eventHub.Publish(broadcast.Event{
				Type: "text", SessionID: sessionID,
				Data: engine.Event{
					Type:    "text",
					Content: "【只读项目】尚未授权写回设备，本轮的修改不会保存。请在项目侧栏点击「允许修改」后再试。",
				},
			})
		}
	}
	personaID, _ := workbenchCtx["persona_id"].(string)
	persona, hasPersona := personaForContext(ctx, tenantID, personaID)
	{
		wb := make(map[string]interface{}, len(workbenchCtx)+3)
		for k, v := range workbenchCtx {
			wb[k] = v
		}
		if hasRoot && root != "" {
			wb["root_path"] = root
		}
		if hasLocator {
			wb["project_locator"] = map[string]interface{}{
				"id":        loc.ID,
				"provider":  loc.Provider,
				"device_id": loc.DeviceID,
				"root":      root,
				"root_key":  loc.RootKey,
			}
		}
		if hasProject {
			wb["project"] = projectID
		} else {
			delete(wb, "project")
		}
		delete(wb, "persona_id")
		if hasPersona {
			wb["persona"] = persona
		} else {
			delete(wb, "persona")
		}
		iso := effectiveIsolation(ctx, projectClaims, projectID, sessionID)
		if !hasProject || !hasRoot || root == "" ||
			(hasLocatorRow && loc.Provider == smProviderClient) {
			iso.WorkspaceMode = WorkspaceModeNone
			iso.SourceWorkspace = "unavailable"
		}
		if iso.WorkspaceMode != WorkspaceModeShadow && iso.CredentialPolicy == CredentialPolicyIsolated {
			iso.CredentialPolicy = CredentialPolicyStandard
			iso.SourceCredentials = "downgraded:shadow_required"
		}
		wb["workspace_mode"] = iso.WorkspaceMode
		wb["isolation"] = isolationContext(iso)
		if iso.WorkspaceMode == WorkspaceModeShadow && iso.ShadowRoot != "" {
			wb["shadow_root"] = iso.ShadowRoot
		} else {
			delete(wb, "shadow_root")
		}
		workbenchCtx = wb
	}
	if len(workbenchCtx) > 0 {
		pythonReq["context"] = workbenchCtx
	}

	// **本地循环**（P7-4，默认关闭）：`CHIRON_GO_AGENT_LOOP=1` 时整轮由 Go 跑完。
	// 位置刻意放在这里——root / 历史 / llm_config 都已解析完，事件与落库也都有上下文。
	// 返回 handled 表示这一轮已经结束，不能再转发（否则用户会看到两份回复）。
	// 返回 non-nil 表示这一轮已由本地循环跑完；`turnResult` 里带着目标判定，
	// 交给上层既有的 goal 机制决定是否续跑——本地路径与引擎路径在这一点上一致。
	// 租户 persona 只服务本地循环：引擎侧从 context.persona 取。
	// 本地不接管时立刻清理，避免这个本地专用键被转发给引擎。
	if hasPersona {
		if prompt, ok := persona["prompt"].(string); ok && strings.TrimSpace(prompt) != "" {
			llmConfig["persona_prompt"] = prompt
		}
	}
	if res := h.TryLocalTurn(ctx, userID, sessionID, content, turnID, root, histMsgs,
		llmConfig, goalBefore); res != nil {
		return res
	}
	delete(llmConfig, "persona_prompt")

	// Python 引擎已经删除：`engine.UpstreamClient` 是兼容占位，RunSSE 永远返回
	// ErrEngineRemoved。本轮没能由本地代理循环接管时，不再"假装转发"给一个不存在
	// 的上游，也不再回一句看不出原因的 503——把缺的那一步直接写进会话。
	if h.python == nil || !h.python.IsConnected() {
		h.failTurnWithoutUpstream(ctx, sessionID, turnID, h.localChatUnavailableReason(ctx))
		return nil
	}

	events, err := h.python.RunSSE(ctx, "/v1/agent/submit", pythonReq,
		map[string]string{"X-User-ID": userID})
	if err != nil {
		slog.Error("submit: python proxy failed", "error", err)
		if turnID != "" {
			sctx, cancelStore := storeCtxFor()
			h.sessionMgr.FinishTurn(sctx, turnID, "failed", "engine unavailable: "+err.Error(), "", 0, 0, 0)
			cancelStore()
		}
		h.eventHub.Publish(broadcast.Event{Type: "text", SessionID: sessionID, Data: map[string]string{"content": "Service temporarily unavailable. Please try again."}})
		return nil
	}

	var finalContent string
	var streamErr string
	var usage usageTotals
	var ledger modelLedger
	var turnModel string
	turnToolCallIDs := []string{}
	ev := evidence.NewCollector()
	var items []agentgoal.SubGoalItem
	budgetAxis := ""

	const textFrameInterval = 50 * time.Millisecond
	var textBuf strings.Builder
	lastTextFlush := time.Now()
	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		payload := textBuf.String()
		textBuf.Reset()
		finalContent += payload
		h.eventHub.Publish(broadcast.Event{
			Type: "text", SessionID: sessionID,
			Data: engine.Event{Type: "text", Content: payload},
		})
		lastTextFlush = time.Now()
	}

	assistantMsgID, msgIDErr := id.UUID()
	if msgIDErr != nil {
		slog.Warn("submit: generate assistant message id failed", "error", msgIDErr)
		assistantMsgID = ""
	}
	const draftInterval = 3 * time.Second
	lastDraftAt := time.Now()
	saveDraft := func(force bool) {
		if assistantMsgID == "" {
			return
		}
		if !force && time.Since(lastDraftAt) < draftInterval {
			return
		}
		lastDraftAt = time.Now()
		tcJSON, _ := json.Marshal(turnToolCallIDs)
		sctx, cancelStore := storeCtxFor()
		h.sessionMgr.UpsertAssistantMessage(sctx, sessionID, assistantMsgID, finalContent, string(tcJSON), turnID)
		cancelStore()
	}

	for evt := range events {
		isThinking := strings.HasPrefix(evt.Content, "[thinking]")
		if evt.Type == "text" && evt.Content != "" && !isThinking {
			textBuf.WriteString(evt.Content)
			if time.Since(lastTextFlush) >= textFrameInterval {
				flushText()
			}
		} else {
			flushText()
			if evt.Type == "text" && isThinking {
				finalContent += evt.Content
			}
			if evt.Type == "thinking" && evt.Content != "" {
				finalContent += "[thinking]" + evt.Content + "[/thinking]"
			}
			h.eventHub.Publish(broadcast.Event{Type: evt.Type, SessionID: sessionID, Data: evt})
		}
		switch evt.Type {
		case "tool_call":
			{
				sctx, cancelStore := storeCtxFor()
				h.sessionMgr.SaveToolCall(sctx, sessionID, evt.ID, evt.Name, evt.Arguments, turnID)
				cancelStore()
			}
			if evt.ID != "" {
				turnToolCallIDs = append(turnToolCallIDs, evt.ID)
			}
			ev.ObserveToolCall(evt.ID, evt.Name, evt.Arguments)
		case "tool_result":
			{
				sctx, cancelStore := storeCtxFor()
				h.sessionMgr.UpdateToolCall(sctx, evt.ID, evt.Content, strings.Contains(evt.Content, `"error"`), turnID)
				cancelStore()
			}
			ev.ObserveToolResult(evt.ID, "", evt.Content)
		case "guardrail_blocked":
			{
				sctx, cancelStore := storeCtxFor()
				h.sessionMgr.SaveToolCall(sctx, sessionID,
					spillRecordID("guard"), "guardrail",
					fmt.Sprintf(`{"reason":%q}`, evt.Content), turnID)
				cancelStore()
			}
		case "compaction":
			{
				sctx, cancelStore := storeCtxFor()
				h.sessionMgr.SaveToolCall(sctx, sessionID,
					spillRecordID("compaction"), "compaction", evt.Content, turnID)
				cancelStore()
			}
		case "todo_updated":
			if parsed, ok := parseTodoItems(evt.Content); ok {
				items = parsed
			}
		case "error":
			streamErr = evt.Content
			budgetAxis = budgetAxisOf(evt.Content)
		}
		usage = usage.withEvent(evt.Type, evt.InputTokens, evt.OutputTokens, evt.CachedTokens)
		if evt.Type == usageEventType && !strings.HasPrefix(evt.Type, subagentEventPrefix) {
			attrModel := strings.TrimSpace(evt.Model)
			if attrModel == "" {
				attrModel = turnModel
			}
			ledger.add(attrModel, evt.InputTokens, evt.OutputTokens, evt.CachedTokens)
		}
		if evt.Model != "" && evt.Type != usageEventType {
			turnModel = evt.Model
		}
		saveDraft(evt.Type == "tool_call" || evt.Type == "tool_result" || evt.Type == "guardrail_blocked" || evt.Type == "compaction")
	}
	flushText()
	saveDraft(true)

	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			slog.Warn(
				"submit turn truncated by deadline; this session's sub-agents were cancelled, "+
					"so their conclusions will NOT reach the conversation",
				"session_id", sessionID,
			)
		} else {
			slog.Info("submit stream ended with cancellation",
				"session_id", sessionID, "error", err)
		}
	}

	storeCtx, storeCancel := storeCtxFor()
	defer storeCancel()

	if finalContent != "" || len(turnToolCallIDs) > 0 {
		toolCallsJSON, _ := json.Marshal(turnToolCallIDs)
		if assistantMsgID != "" {
			h.sessionMgr.UpsertAssistantMessage(storeCtx, sessionID, assistantMsgID, finalContent, string(toolCallsJSON), turnID)
		} else {
			h.sessionMgr.SaveAssistantMessage(storeCtx, sessionID, finalContent, string(toolCallsJSON), turnID)
		}
	}

	turnStatus := "completed"
	switch {
	case ctx.Err() != nil:
		turnStatus = "cancelled"
	case streamErr != "":
		turnStatus = "failed"
	}

	usage = usage.settled()

	rows := ledger.settle(usage, turnModel)
	if len(rows) == 0 {
		rows = []modelUsage{{Model: turnModel}}
	}

	turnCostUSD := 0.0
	costUnknown := false
	hasBillableRows := false
	for _, row := range rows {
		billable := row.input > 0 || row.output > 0
		var costCents *int
		if billable {
			costCents = usageCostCents(storeCtx, row.Model, row.input, row.output, row.cached)
			hasBillableRows = true
			if usd, ok := usageCostUSD(storeCtx, row.Model, row.input, row.output); ok {
				turnCostUSD += usd
			} else {
				costUnknown = true
			}
		}
		RecordUsageEvent(storeCtx, UsageEvent{
			TenantID:     tenantID,
			UserID:       userID,
			SessionID:    sessionID,
			TurnID:       turnID,
			Model:        row.Model,
			Provider:     agentCfg.provider.Value,
			InputTokens:  row.input,
			OutputTokens: row.output,
			CachedTokens: row.cached,
			CostCents:    costCents,
		})
	}
	costCents := aggregateCostCents(turnCostUSD, costUnknown, hasBillableRows)

	if turnID != "" {
		cost := 0
		if costCents != nil {
			cost = *costCents
		}
		RecordSessionMetrics(storeCtx, tenantID, sessionID, SessionTurnMetrics{
			TurnID:       turnID,
			Model:        turnModel,
			Status:       turnStatus,
			InputTokens:  usage.input,
			OutputTokens: usage.output,
			CachedTokens: usage.cached,
			CacheHit:     usage.cached > 0,
			CostCents:    cost,
			DurationMs:   time.Since(turnStarted).Milliseconds(),
		})
	}

	if turnID != "" {
		h.sessionMgr.FinishTurn(storeCtx, turnID, turnStatus, streamErr, turnModel, usage.input, usage.output, usage.cached)
	}
	if turnStatus == "cancelled" {
		reason := "cancelled"
		if ctx.Err() == context.DeadlineExceeded {
			reason = "timeout"
		}
		h.sessionMgr.SaveToolCall(storeCtx, sessionID,
			spillRecordID("interrupted"), "interrupted",
			fmt.Sprintf(`{"reason":%q}`, reason), turnID)
	}

	turnTruncated := ctx.Err() == context.DeadlineExceeded
	if len(items) == 0 {
		items = goalBefore.Items
	}
	goalReport := agentgoal.Evaluate(ev, agentgoal.Signals{
		HasError:     streamErr != "",
		ErrorMessage: streamErr,
		HasAnswer:    strings.TrimSpace(stripThinkingBlocks(finalContent)) != "",
		Cancelled:    ctx.Err() != nil && !turnTruncated,
		Truncated:    turnTruncated,
		BudgetAxis:   budgetAxis,
		Pending:      agentgoal.PendingOf(items),
	})
	acceptance := agentgoal.Acceptance(goalBefore, goalReport, ev)
	if b, err := json.Marshal(completionPayload{goalReport, acceptance}); err == nil {
		h.eventHub.Publish(broadcast.Event{
			Type:      "completion",
			SessionID: sessionID,
			Data:      engine.Event{Type: "completion", Content: string(b)},
		})
	}
	if !goalReport.Complete() && goalReport.Outcome != agentgoal.None {
		reasonsJSON, _ := json.Marshal(goalReport.Reasons)
		unverifiedJSON, _ := json.Marshal(goalReport.Unverified)
		h.sessionMgr.SaveToolCall(storeCtx, sessionID,
			spillRecordID("goal"), "goal_incomplete",
			fmt.Sprintf(`{"outcome":%q,"reasons":%s,"unverified":%s}`,
				goalReport.Outcome, reasonsJSON, unverifiedJSON), turnID)
		slog.Info("turn judged incomplete by host evidence",
			"session", sessionID, "outcome", goalReport.Outcome, "reasons", goalReport.Reasons)
	}

	return &turnResult{Report: &goalReport, Items: items}
}

func budgetAxisOf(errContent string) string {
	const marker = "budget_exceeded:"
	text := strings.TrimSpace(errContent)
	if !strings.HasPrefix(text, marker) {
		return ""
	}
	axis := text[len(marker):]
	if i := strings.IndexAny(axis, " \t\r\n,;。，；"); i >= 0 {
		axis = axis[:i]
	}
	return strings.TrimSpace(axis)
}

func parseTodoItems(raw string) ([]agentgoal.SubGoalItem, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var entries []struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, false
	}
	if len(entries) == 0 {
		return nil, false
	}
	items := make([]agentgoal.SubGoalItem, 0, len(entries))
	for _, e := range entries {
		items = append(items, agentgoal.SubGoalItem{Content: e.Content, Status: e.Status})
	}
	return items, true
}

func goalEnforcePromptFor(g agentgoal.Goal, prev *agentgoal.Report) string {
	var b strings.Builder
	b.WriteString("继续完成上一轮未满足的义务 —— 这是系统自动续跑，不是用户的新提问。\n")

	if prev != nil && prev.BudgetAxis != "" {
		b.WriteString("\n本段是因为 **")
		b.WriteString(prev.BudgetAxis)
		b.WriteString("** 这一档额度用完而中止的，不是失败，也不是被取消。\n")
		b.WriteString("已完成的改动和工具结果都已保存；续跑会继承已用额度，所以这一段的额度同样有限。\n")
		b.WriteString("请在有限额度内**优先收尾**：先做能直接补上欠项的那几步，不要重做已完成的部分，也不要重读整个仓库。\n")
	}

	if prev != nil && len(prev.Reasons) > 0 {
		b.WriteString("\n未满足项：\n")
		for _, r := range prev.Reasons {
			b.WriteString("- ")
			b.WriteString(r)
			b.WriteString("\n")
		}
	}

	if prev != nil && len(prev.Pending) > 0 {
		b.WriteString("\n你的任务清单里还没完成的是：\n")
		for _, p := range prev.Pending {
			b.WriteString("- ")
			b.WriteString(p)
			b.WriteString("\n")
		}
		b.WriteString("推进这些条目时，每完成一条就把它的 `status` 改成 `completed`；全部完成才算这一轮做完。\n")
	}

	if prev != nil && len(prev.Unverified) > 0 {
		b.WriteString("\n以下改动**还没有成功验证跟在后面**：\n")
		for _, u := range prev.Unverified {
			b.WriteString("- ")
			b.WriteString(u)
			b.WriteString("\n")
		}
		left := agentgoal.MaxVerifyFreezes - g.VerifyFrozen
		if left < 0 {
			left = 0
		}
		if left > 0 {
			fmt.Fprintf(&b, "先对上述改动运行验证命令并让它通过，不要先做新的改动。再有一轮未验证，这条任务就会被判为未完成并停止续跑（还剩 %d 次机会）。\n", left)
		} else {
			b.WriteString("先对上述改动运行验证命令并让它通过，不要先做新的改动。\n")
		}
	}

	if g.Status == agentgoal.GoalActive {
		left := g.EffectiveMaxRounds() - g.RoundsUsed
		if left < 0 {
			left = 0
		}
		leftTotal := g.EffectiveMaxTotalRounds() - g.TotalRounds
		if leftTotal < 0 {
			leftTotal = 0
		}
		fmt.Fprintf(&b, "\n续跑预算：当前小目标还剩 %d 轮，这条任务总共还剩 %d 轮。\n", left, leftTotal)
	}

	b.WriteString("\n请补上缺失的证据（例如对已改动运行验证命令并让它通过），然后给出简明结论。")
	return b.String()
}

func withGoalEnforceContext(workbenchCtx map[string]interface{}, ctx goalEnforceContext) map[string]interface{} {
	out := make(map[string]interface{}, len(workbenchCtx)+1)
	for k, v := range workbenchCtx {
		out[k] = v
	}
	out[GoalEnforceKey] = ctx
	return out
}

var thinkingBlockRe = regexp.MustCompile(`(?s)\[thinking\].*?\[/thinking\]`)

func stripThinkingBlocks(s string) string {
	if !strings.Contains(s, "thinking]") {
		return s
	}
	s = thinkingBlockRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "[thinking]", "")
	s = strings.ReplaceAll(s, "[/thinking]", "")
	return strings.TrimSpace(s)
}

func spillRecordID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}
