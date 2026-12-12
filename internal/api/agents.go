package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/id"
)

type AgentHandler struct {
	authenticator  *auth.Authenticator
	upstreamClient *engine.UpstreamClient
	sem            *SharedSemaphore
}

func NewAgentHandler(a *auth.Authenticator, pc *engine.UpstreamClient, sem *SharedSemaphore) *AgentHandler {
	h := &AgentHandler{authenticator: a, upstreamClient: pc, sem: sem}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Warn("seed preset agents failed", "panic", r)
			}
		}()
		h.seedPresetAgents()
	}()
	return h
}

type Agent struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	SystemPrompt   string          `json:"system_prompt,omitempty"`
	Tools          json.RawMessage `json:"tools,omitempty"`
	LLMConfig      json.RawMessage `json:"llm_config,omitempty"`
	MaxTurns       int             `json:"max_turns"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	Enabled        bool            `json:"enabled"`
	KbID           string          `json:"kb_id,omitempty"`
	Skills         json.RawMessage `json:"skills,omitempty"`
	Plugins        json.RawMessage `json:"plugins,omitempty"`
	UserID         string          `json:"user_id,omitempty"`
	Visibility     string          `json:"visibility,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	TenantID       int16           `json:"-"`
}

type AgentSession struct {
	ID        string    `json:"id"`
	AgentID   string    `json:"agent_id,omitempty"`
	AgentName string    `json:"agent_name,omitempty"`
	Task      string    `json:"task"`
	Status    string    `json:"status"`
	Result    string    `json:"result,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type presetAgent struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Prompt      string           `json:"prompt"`
	Tools       []map[string]any `json:"tools"`
	LLM         map[string]any   `json:"llm"`
	Turns       int              `json:"turns"`
}

func loadPresetAgents() []presetAgent {
	candidates := []string{
		"configs/preset_agents.json",
		"/etc/chiron/preset_agents.json",
	}
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var presets []presetAgent
		if err := json.Unmarshal(data, &presets); err != nil {
			slog.Warn("parse preset agents config failed", "path", path, "error", err)
			return nil
		}
		slog.Info("loaded preset agents from config", "path", path, "count", len(presets))
		return presets
	}
	slog.Warn("preset agents config not found — no preset agents will be seeded")
	return nil
}

func (h *AgentHandler) seedPresetAgents() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ownerTenantID, err := h.resolveOwnerTenantID(ctx)
	if err != nil {
		slog.Warn("seed preset agents: resolve owner tenant failed", "error", err)
		return
	}

	var n int
	if err := db.GlobalDBManager.QueryRow(ctx, `SELECT COUNT(*) FROM agents WHERE tenant_id = $1 AND (kind IS NULL OR kind = 'chat')`, ownerTenantID).Scan(&n); err != nil || n > 0 {
		return
	}
	var ownerUserID string
	if err := db.GlobalDBManager.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND role = 'owner' ORDER BY created_at LIMIT 1`, ownerTenantID).Scan(&ownerUserID); err != nil || ownerUserID == "" {
		slog.Warn("seed preset agents: no owner user", "tenant", ownerTenantID)
		return
	}

	presets := loadPresetAgents()
	if len(presets) == 0 {
		return
	}

	for _, p := range presets {
		agentID, err := id.UUID()
		if err != nil {
			slog.Warn("seed preset agent: generate id", "name", p.Name, "error", err)
			continue
		}
		toolsJSON, err := json.Marshal(p.Tools)
		if err != nil {
			slog.Warn("seed preset agent: marshal tools", "name", p.Name, "error", err)
			continue
		}
		llmJSON, err := json.Marshal(p.LLM)
		if err != nil {
			slog.Warn("seed preset agent: marshal llm", "name", p.Name, "error", err)
			continue
		}
		if _, err := db.GlobalDBManager.Exec(ctx,
			`INSERT INTO agents (id, tenant_id, user_id, name, description, system_prompt, tools, llm_config, max_turns, timeout_seconds, enabled, visibility, kind, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, true, 'private', 'chat', NOW(), NOW())`,
			agentID, ownerTenantID, ownerUserID, p.Name, p.Description, p.Prompt,
			string(toolsJSON), string(llmJSON), p.Turns, 120); err != nil {
			slog.Warn("seed preset agent", "name", p.Name, "error", err)
		}
	}
}

func (h *AgentHandler) List(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	rows, err := db.GlobalDBManager.Query(r.Context(), agentListQuery,
		claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list agents failed")
		return
	}
	defer rows.Close()

	agents := make([]Agent, 0, 8)
	for rows.Next() {
		var a Agent
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.SystemPrompt, &a.Tools, &a.LLMConfig,
			&a.MaxTurns, &a.TimeoutSeconds, &a.Enabled, &a.KbID, &a.Skills, &a.Plugins,
			&a.UserID, &a.Visibility, &a.CreatedAt, &a.UpdatedAt, &a.TenantID); err != nil {
			slog.Warn("scan agent", "error", err)
			continue
		}
		if !agentRowVisible(claims.TenantID, claims.UserID, &a) {
			continue
		}
		agents = append(agents, a)
	}
	OK(w, agents)
}

const agentListQuery = `
SELECT id::text, name, COALESCE(description,''), COALESCE(system_prompt,''),
       COALESCE(tools,'[]'::json), COALESCE(llm_config,'{}'::json),
       max_turns, timeout_seconds, enabled, COALESCE(kb_id,''),
       COALESCE(skills,'[]'::json), COALESCE(plugins,'[]'::json),
       user_id::text, COALESCE(visibility,'private'),
       COALESCE(created_at, updated_at, TIMESTAMP '1970-01-01') AS created_at,
       COALESCE(updated_at, created_at, TIMESTAMP '1970-01-01') AS updated_at,
       tenant_id
  FROM agents
 WHERE tenant_id = $1
   AND (user_id = $2 OR visibility = 'tenant')
   AND (kind IS NULL OR kind = 'chat')  -- 子 Agent Profile（kind='subagent'）不进入对话 Agent 列表
 ORDER BY COALESCE(created_at, TIMESTAMP '1970-01-01') DESC, id`

func agentRowVisible(tenantID int16, userID string, a *Agent) bool {
	if a == nil || a.TenantID != tenantID {
		return false
	}
	if a.UserID != "" && a.UserID == userID {
		return true
	}
	return a.Visibility == "tenant"
}

func (h *AgentHandler) Create(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	var body Agent
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	body.Name = trimSpace(body.Name)
	if body.Name == "" {
		BadRequest(w, "name is required")
		return
	}

	toolsJSON := body.Tools
	if len(toolsJSON) == 0 || string(toolsJSON) == "null" {
		toolsJSON = json.RawMessage("[]")
	}
	llmJSON := body.LLMConfig
	if len(llmJSON) == 0 || string(llmJSON) == "null" {
		llmJSON = json.RawMessage("{}")
	}
	if body.MaxTurns <= 0 {
		body.MaxTurns = 5
	}
	if body.TimeoutSeconds <= 0 {
		body.TimeoutSeconds = 120
	}

	id, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}
	if err := validateAgentKBID(r.Context(), kbStore(), body.KbID, claims.UserID, claims.TenantID); err != nil {
		BadRequest(w, err.Error())
		return
	}
	_, err = db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO agents (id, tenant_id, user_id, name, description, system_prompt, tools, llm_config, max_turns, timeout_seconds, enabled, kb_id, skills, plugins, visibility, kind, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 'private', 'chat', NOW(), NOW())`,
		id, claims.TenantID, claims.UserID, body.Name, body.Description, body.SystemPrompt,
		string(toolsJSON), string(llmJSON), body.MaxTurns, body.TimeoutSeconds, body.Enabled,
		body.KbID, jsonOrEmptyArray(body.Skills), jsonOrEmptyArray(body.Plugins))
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create agent failed")
		return
	}
	body.ID = id
	body.CreatedAt = time.Now()
	body.UpdatedAt = time.Now()
	OK(w, body)
}

func (h *AgentHandler) Get(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	agentID := r.PathValue("id")
	if agentID == "" {
		BadRequest(w, "id is required")
		return
	}
	a, err := h.queryAgent(r.Context(), claims.TenantID, claims.UserID, agentID)
	if err != nil {
		NotFound(w, "agent not found")
		return
	}
	OK(w, a)
}

func (h *AgentHandler) Update(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	agentID := r.PathValue("id")
	if agentID == "" {
		BadRequest(w, "id is required")
		return
	}
	var body struct {
		Name           *string         `json:"name"`
		Description    *string         `json:"description"`
		SystemPrompt   *string         `json:"system_prompt"`
		Tools          json.RawMessage `json:"tools"`
		LLMConfig      json.RawMessage `json:"llm_config"`
		MaxTurns       *int            `json:"max_turns"`
		TimeoutSeconds *int            `json:"timeout_seconds"`
		Enabled        *bool           `json:"enabled"`
		KbID           *string         `json:"kb_id"`
		Skills         json.RawMessage `json:"skills"`
		Plugins        json.RawMessage `json:"plugins"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	sets := []string{}
	args := []any{}
	push := func(expr string, v any) {
		sets = append(sets, expr)
		args = append(args, v)
	}
	if body.Name != nil {
		push("name = $"+itoa(len(args)+1), *body.Name)
	}
	if body.Description != nil {
		push("description = $"+itoa(len(args)+1), *body.Description)
	}
	if body.SystemPrompt != nil {
		push("system_prompt = $"+itoa(len(args)+1), *body.SystemPrompt)
	}
	if len(body.Tools) > 0 && string(body.Tools) != "null" {
		push("tools = $"+itoa(len(args)+1), string(body.Tools))
	}
	if len(body.LLMConfig) > 0 && string(body.LLMConfig) != "null" {
		push("llm_config = $"+itoa(len(args)+1), string(body.LLMConfig))
	}
	if body.MaxTurns != nil {
		push("max_turns = $"+itoa(len(args)+1), *body.MaxTurns)
	}
	if body.TimeoutSeconds != nil {
		push("timeout_seconds = $"+itoa(len(args)+1), *body.TimeoutSeconds)
	}
	if body.Enabled != nil {
		push("enabled = $"+itoa(len(args)+1), *body.Enabled)
	}
	if body.KbID != nil {
		if err := validateAgentKBID(r.Context(), kbStore(), *body.KbID, claims.UserID, claims.TenantID); err != nil {
			BadRequest(w, err.Error())
			return
		}
		push("kb_id = $"+itoa(len(args)+1), *body.KbID)
	}
	if len(body.Skills) > 0 && string(body.Skills) != "null" {
		push("skills = $"+itoa(len(args)+1), string(body.Skills))
	}
	if len(body.Plugins) > 0 && string(body.Plugins) != "null" {
		push("plugins = $"+itoa(len(args)+1), string(body.Plugins))
	}
	args = append(args, claims.TenantID, agentID)

	if len(sets) == 0 {
		BadRequest(w, "nothing to update")
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE agents SET `+joinComma(sets)+`, updated_at = NOW() WHERE tenant_id = $`+itoa(len(args)-1)+` AND id = $`+itoa(len(args))+" AND user_id = $"+itoa(len(args)+1), append(args, claims.UserID)...); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "update agent failed")
		return
	}
	a, err := h.queryAgent(r.Context(), claims.TenantID, claims.UserID, agentID)
	if err != nil {
		NotFound(w, "agent not found")
		return
	}
	OK(w, a)
}

func (h *AgentHandler) Delete(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	agentID := r.PathValue("id")
	if agentID == "" {
		BadRequest(w, "id is required")
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(), `DELETE FROM agents WHERE tenant_id = $1 AND id = $2 AND user_id = $3`, claims.TenantID, agentID, claims.UserID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "delete agent failed")
		return
	}
	OK(w, map[string]string{"status": "deleted"})
}

func (h *AgentHandler) Run(w http.ResponseWriter, r *http.Request) {
	agentID := r.PathValue("id")
	if agentID == "" {
		BadRequest(w, "id is required")
		return
	}
	claims := auth.GetClaims(r.Context())
	var body struct {
		Task string `json:"task"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.Task = trimSpace(body.Task)
	if body.Task == "" {
		BadRequest(w, "task is required")
		return
	}

	agent, err := h.queryAgent(r.Context(), claims.TenantID, claims.UserID, agentID)
	if err != nil {
		NotFound(w, "agent not found")
		return
	}
	if !agent.Enabled {
		BadRequest(w, "agent is disabled")
		return
	}

	sessionID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}
	now := time.Now()
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO agent_sessions (id, tenant_id, user_id, agent_id, name, task, status, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, 'pending', $7, $7)`,
		sessionID, claims.TenantID, claims.UserID, agent.ID, agent.Name, body.Task, now); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create session failed")
		return
	}

	timeout := time.Duration(agent.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = DefaultAgentTimeout
	}
	var releaseAgent func()
	if h.sem != nil {
		releaseAgent, _ = h.sem.Acquire(r.Context())
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("agent execution panic", "session", sessionID, "agent", agentID, "panic", r)
				updateCtx, updateCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer updateCancel()
				_, _ = db.GlobalDBManager.Exec(updateCtx,
					`UPDATE agent_sessions SET status = 'failed', result = $1, updated_at = NOW() WHERE id = $2`,
					fmt.Sprintf(`{"error":"agent execution panicked: %v"}`, r), sessionID)
			}
			if releaseAgent != nil {
				releaseAgent()
			}
		}()
		h.executeAgent(agent, body.Task, sessionID, claims.UserID, claims.TenantID, timeout)
	}()

	OK(w, AgentSession{
		ID:        sessionID,
		AgentID:   agent.ID,
		AgentName: agent.Name,
		Task:      body.Task,
		Status:    "pending",
		CreatedAt: now,
		UpdatedAt: now,
	})
}

func (h *AgentHandler) executeAgent(agent *Agent, task, sessionID, userID string, tenantID int16, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	_, _ = db.GlobalDBManager.Exec(ctx, `UPDATE agent_sessions SET status = 'running', updated_at = NOW() WHERE id = $1`, sessionID)

	var tools []map[string]any
	if len(agent.Tools) > 0 && string(agent.Tools) != "[]" {
		_ = json.Unmarshal(agent.Tools, &tools)
	}
	var llm map[string]any
	if len(agent.LLMConfig) > 0 && string(agent.LLMConfig) != "{}" {
		_ = json.Unmarshal(agent.LLMConfig, &llm)
	}

	body := map[string]any{
		"task":          task,
		"name":          agent.Name,
		"description":   agent.Description,
		"system_prompt": agent.SystemPrompt,
		"tools":         tools,
		"model":         llmString(llm, "model", "deepseek-chat"),
		"max_turns":     agent.MaxTurns,
		"max_tokens":    llmInt(llm, "max_tokens", 4096),
		"temperature":   llmFloat(llm, "temperature", 0.6),
		"tenant_id":     tenantID,
		"user_id":       userID,
		"session_id":    sessionID,
		"kb_id":         agent.KbID,
		"skills":        agentSkillNames(agent.Skills),
	}

	var result any
	if h.upstreamClient == nil {
		result = map[string]any{"success": false, "error": "python engine not available", "output": ""}
	} else if err := h.upstreamClient.PostJSON(ctx, "/v1/agents/dispatch", body, &result); err != nil {
		result = map[string]any{"success": false, "error": err.Error(), "output": ""}
	}

	resultJSON, _ := json.Marshal(result)
	status := "completed"
	if m, ok := result.(map[string]any); ok && !boolOf(m["success"]) {
		status = "failed"
	}
	_, _ = db.GlobalDBManager.Exec(ctx,
		`UPDATE agent_sessions SET status = $1, result = $2, updated_at = NOW() WHERE id = $3`,
		status, string(resultJSON), sessionID)
}

func (h *AgentHandler) SetVisibility(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}
	var body struct {
		Visibility string `json:"visibility"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Visibility != "private" && body.Visibility != "tenant" {
		BadRequest(w, "visibility must be private or tenant")
		return
	}
	tag, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE agents SET visibility = $1, updated_at = NOW() WHERE id = $2 AND tenant_id = $3 AND user_id = $4`,
		body.Visibility, r.PathValue("id"), claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "update visibility failed")
		return
	}
	if tag.RowsAffected() == 0 {
		Forbidden(w, "agent not found or not owned by you")
		return
	}
	OK(w, map[string]interface{}{"id": r.PathValue("id"), "visibility": body.Visibility})
}

func (h *AgentHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	rows, err := db.GlobalDBManager.Query(r.Context(),
		`SELECT s.id, COALESCE(s.agent_id::text,''), COALESCE(a.name,''), s.task, s.status, COALESCE(s.result,''), s.created_at, s.updated_at
		 FROM agent_sessions s LEFT JOIN agents a ON a.id = s.agent_id
		 WHERE s.user_id = $1 AND s.tenant_id = $2 ORDER BY s.created_at DESC LIMIT 100`, claims.UserID, claims.TenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list sessions failed")
		return
	}
	defer rows.Close()

	sessions := make([]AgentSession, 0, 16)
	for rows.Next() {
		var s AgentSession
		if err := rows.Scan(&s.ID, &s.AgentID, &s.AgentName, &s.Task, &s.Status, &s.Result, &s.CreatedAt, &s.UpdatedAt); err != nil {
			slog.Warn("scan agent session", "error", err)
			continue
		}
		sessions = append(sessions, s)
	}
	OK(w, sessions)
}

func (h *AgentHandler) GetSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if sessionID == "" {
		BadRequest(w, "id is required")
		return
	}
	claims := auth.GetClaims(r.Context())
	var s AgentSession
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT s.id, COALESCE(s.agent_id::text,''), COALESCE(a.name,''), s.task, s.status, COALESCE(s.result,''), s.created_at, s.updated_at
		 FROM agent_sessions s LEFT JOIN agents a ON a.id = s.agent_id
		 WHERE s.id = $1 AND s.user_id = $2 AND s.tenant_id = $3`, sessionID, claims.UserID, claims.TenantID).
		Scan(&s.ID, &s.AgentID, &s.AgentName, &s.Task, &s.Status, &s.Result, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		NotFound(w, "session not found")
		return
	}
	OK(w, s)
}

func (h *AgentHandler) queryAgent(ctx context.Context, tenantID int16, userID, agentID string) (*Agent, error) {
	return loadAgent(ctx, tenantID, userID, agentID)
}

const agentGetQuery = `
SELECT id::text, name, COALESCE(description,''), COALESCE(system_prompt,''),
       COALESCE(tools,'[]'::json), COALESCE(llm_config,'{}'::json),
       max_turns, timeout_seconds, enabled, COALESCE(kb_id,''),
       COALESCE(skills,'[]'::json), COALESCE(plugins,'[]'::json),
       COALESCE(created_at, updated_at, TIMESTAMP '1970-01-01') AS created_at,
       COALESCE(updated_at, created_at, TIMESTAMP '1970-01-01') AS updated_at
  FROM agents WHERE tenant_id = $1 AND id = $2 AND (user_id = $3 OR (visibility = 'tenant' AND tenant_id = $1))
   AND (kind IS NULL OR kind = 'chat')  -- 子 Agent Profile 不可作为对话 Agent 运行`

func loadAgent(ctx context.Context, tenantID int16, userID, agentID string) (*Agent, error) {
	var a Agent
	err := db.GlobalDBManager.QueryRow(ctx, agentGetQuery, tenantID, agentID, userID).
		Scan(&a.ID, &a.Name, &a.Description, &a.SystemPrompt, &a.Tools, &a.LLMConfig,
			&a.MaxTurns, &a.TimeoutSeconds, &a.Enabled, &a.KbID, &a.Skills, &a.Plugins, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, err
	}
	a.TenantID = tenantID
	return &a, nil
}

func (h *AgentHandler) resolveOwnerTenantID(ctx context.Context) (string, error) {
	var tenantID string
	err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT tenant_id FROM users WHERE role = 'owner' ORDER BY created_at LIMIT 1`).Scan(&tenantID)
	if err != nil {
		return "", fmt.Errorf("no owner found: %w", err)
	}
	return tenantID, nil
}
