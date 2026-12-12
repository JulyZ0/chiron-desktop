package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/subagent"
)

const subagentDispatchPath = "/v1/internal/subagent/dispatch"

func (h *SubagentHandler) DispatchSubagent(w http.ResponseWriter, r *http.Request) {
	claims := authClaims(r)
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("session_id"))
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	var body struct {
		Task       string `json:"task"`
		Profile    string `json:"profile"`
		AllowWrite bool   `json:"allow_write"`
		MaxTurns   int    `json:"max_turns"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.Task = strings.TrimSpace(body.Task)
	if body.Task == "" {
		BadRequest(w, "task is required")
		return
	}
	if !h.sessionOwnedByCaller(r.Context(), sessionID, claims.UserID, claims.TenantID) {
		NotFound(w, "session not found")
		return
	}
	// 预算解析来自 internal/subagent：默认值/环境变量与引擎一致，
	// 只用于可观测，不改变转发给引擎的 payload。
	budget := subagent.ResolveTaskBudget(0, 0, 0, nil)
	slog.Info("subagent dispatch budget", "session", sessionID, "budget", subagent.DescribeTaskBudget(budget))
	if h.engine == nil {
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false, Error: "dispatch unavailable", Code: CodeServiceUnavailable,
		})
		return
	}
	payload, err := json.Marshal(map[string]any{
		"task":        body.Task,
		"session_id":  sessionID,
		"tenant_id":   claims.TenantID,
		"user_id":     claims.UserID,
		"profile":     strings.TrimSpace(body.Profile),
		"allow_write": body.AllowWrite,
		"max_turns":   body.MaxTurns,
	})
	if err != nil {
		InternalError(w, "dispatch unavailable")
		return
	}
	resp, err := h.engine.PostResponse(r.Context(), subagentDispatchPath, payload)
	if err != nil {
		slog.Warn("subagent dispatch forward failed", "session", sessionID, "error", err)
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false, Error: "dispatch unavailable", Code: CodeServiceUnavailable,
		})
		return
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		redacted, _ := subagent.RedactText(string(raw), nil, nil)
		slog.Warn("subagent dispatch rejected by engine", "session", sessionID,
			"status", resp.StatusCode, "body", redacted)
		code := engineDetailCode(raw, "dispatch_refused")
		status := http.StatusConflict
		if resp.StatusCode == http.StatusServiceUnavailable {
			status = http.StatusServiceUnavailable
			code = CodeServiceUnavailable
		}
		JSON(w, status, APIResponse{
			Success: false, Error: engineDetailError(raw, "subagent dispatch refused"), Code: code,
		})
		return
	}
	var parsed struct {
		OK    bool   `json:"ok"`
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || !parsed.OK || parsed.RunID == "" {
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false, Error: "dispatch unavailable", Code: CodeServiceUnavailable,
		})
		return
	}
	OK(w, map[string]any{"run_id": parsed.RunID, "status": "running"})
}

func authClaims(r *http.Request) *auth.Claims { return auth.GetClaims(r.Context()) }
