package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
)

const subagentRerunPath = "/v1/internal/subagent/runs/"

type rerunTarget struct {
	Status    string
	SessionID string
}

func subagentRerunGuard(status string) string {
	s := strings.TrimSpace(strings.ToLower(status))
	if s == "" {
		return "run_status_unknown"
	}
	if terminalRunStatuses[s] {
		return ""
	}
	return "run_not_terminal"
}

func (h *SubagentHandler) rerunTargetFor(ctx context.Context, tenant, userID, runID string) (rerunTarget, bool) {
	var out rerunTarget
	if tenant == "" || runID == "" || h.store == nil {
		return out, false
	}
	row, err := h.store.FetchOne(ctx, `
SELECT status, COALESCE(root_session_id, '') AS root_session_id
  FROM subagent_runs
 WHERE id = $1 AND tenant_id = $2
   AND (user_id = $3 OR user_id IS NULL)`, runID, tenant, userID)
	if err != nil || row == nil {
		return out, false
	}
	out.Status, _ = row["status"].(string)
	out.SessionID, _ = row["root_session_id"].(string)
	return out, true
}

func tenantInt(claims *auth.Claims) int {
	if claims == nil {
		return 0
	}
	if claims.TenantID != 0 {
		return int(claims.TenantID)
	}
	n, err := strconv.Atoi(strings.TrimSpace(claims.UserID))
	if err != nil {
		return 0
	}
	return n
}

func (h *SubagentHandler) RerunRun(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	runID := strings.TrimSpace(r.PathValue("run_id"))
	if runID == "" {
		BadRequest(w, "run_id is required")
		return
	}
	tenantID := tenantInt(claims)
	if tenantID == 0 {
		NotFound(w, "subagent run not found")
		return
	}
	target, visible := h.rerunTargetFor(r.Context(), subagentTenant(claims), claims.UserID, runID)
	if !visible {
		NotFound(w, "subagent run not found")
		return
	}
	if target.SessionID != "" && !h.sessionOwnedByCaller(r.Context(), target.SessionID, claims.UserID, claims.TenantID) {
		NotFound(w, "subagent run not found")
		return
	}
	if reason := subagentRerunGuard(target.Status); reason != "" {
		JSON(w, http.StatusConflict, APIResponse{
			Success: false,
			Error:   "subagent run is " + target.Status + "; only finished runs can be rerun",
			Code:    reason,
		})
		return
	}
	if h.engine == nil {
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false, Error: "rerun unavailable", Code: CodeServiceUnavailable,
		})
		return
	}

	body, err := json.Marshal(map[string]any{
		"tenant_id":  tenantID,
		"user_id":    claims.UserID,
		"session_id": target.SessionID,
	})
	if err != nil {
		InternalError(w, "rerun unavailable")
		return
	}
	resp, err := h.engine.PostResponse(
		r.Context(), subagentRerunPath+url.PathEscape(runID)+"/rerun", body,
	)
	if err != nil {
		slog.Warn("subagent rerun forward failed", "run_id", runID, "error", err)
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false, Error: "rerun unavailable", Code: CodeServiceUnavailable,
		})
		return
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))

	switch {
	case resp.StatusCode == http.StatusNotFound:
		NotFound(w, "subagent run not found")
		return
	case resp.StatusCode == http.StatusConflict:
		JSON(w, http.StatusConflict, APIResponse{
			Success: false, Error: engineDetailError(raw, "subagent run cannot be rerun"),
			Code: engineDetailCode(raw, "run_not_terminal"),
		})
		return
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		slog.Warn("subagent rerun rejected by engine", "run_id", runID,
			"status", resp.StatusCode, "body", string(raw))
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false, Error: engineDetailError(raw, "rerun unavailable"),
			Code: CodeServiceUnavailable,
		})
		return
	}

	var parsed struct {
		OK      bool   `json:"ok"`
		RunID   string `json:"run_id"`
		RerunOf string `json:"rerun_of"`
		Status  string `json:"status"`
		Depth   int    `json:"depth"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || !parsed.OK || parsed.RunID == "" {
		slog.Error("subagent rerun returned no run id", "run_id", runID, "body", string(raw))
		JSON(w, http.StatusBadGateway, APIResponse{
			Success: false, Error: "rerun did not start a new run", Code: CodeRequestFailed,
		})
		return
	}

	slog.Info("subagent rerun accepted", "from", runID, "to", parsed.RunID,
		"user_id", claims.UserID, "session_id", target.SessionID)
	OK(w, map[string]any{
		"status":        "accepted",
		"run_id":        parsed.RunID,
		"rerun_of":      runID,
		"parent_run_id": runID,
		"depth":         parsed.Depth,
	})
}

func engineDetailError(raw []byte, fallback string) string {
	var body struct {
		Detail struct {
			Error string `json:"error"`
		} `json:"detail"`
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil {
		if body.Detail.Error != "" {
			return body.Detail.Error
		}
		if body.Error != "" {
			return body.Error
		}
	}
	return fallback
}

func engineDetailCode(raw []byte, fallback string) string {
	var body struct {
		Detail struct {
			Code string `json:"code"`
		} `json:"detail"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Detail.Code != "" {
		return body.Detail.Code
	}
	return fallback
}
