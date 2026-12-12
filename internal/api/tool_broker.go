package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type flexTenantID string

func (f *flexTenantID) UnmarshalJSON(b []byte) error {
	raw := strings.TrimSpace(string(b))
	if raw == "" || raw == "null" {
		*f = ""
		return nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexTenantID(strings.TrimSpace(s))
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(b, &num); err != nil {
		return fmt.Errorf("tenant_id must be a string or a number")
	}
	if i, err := num.Int64(); err == nil {
		*f = flexTenantID(strconv.FormatInt(i, 10))
		return nil
	}
	fl, err := num.Float64()
	if err != nil || fl != math.Trunc(fl) || math.IsInf(fl, 0) {
		return fmt.Errorf("tenant_id must be a string or an integer")
	}
	*f = flexTenantID(strconv.FormatInt(int64(fl), 10))
	return nil
}

type toolAuthorizeRequest struct {
	TenantID   flexTenantID    `json:"tenant_id"`
	UserID     string          `json:"user_id"`
	SessionID  string          `json:"session_id"`
	ToolCallID string          `json:"tool_call_id"`
	ToolName   string          `json:"tool_name"`
	Arguments  json.RawMessage `json:"arguments"`
	ToolsMode  string          `json:"tools_mode"`
	PlanPhase  string          `json:"plan_phase"`
	PlanEpoch  int             `json:"plan_epoch"`
}

type toolAuthorizeResponse struct {
	Allowed              bool      `json:"allowed"`
	Level                ToolLevel `json:"level"`
	RequiresUserApproval bool      `json:"requires_user_approval"`
	RequiresSecondCheck  bool      `json:"requires_second_check"`
	Rollback             string    `json:"rollback"`
	Enforced             bool      `json:"enforced,omitempty"`
	Reason               string    `json:"reason,omitempty"`
}

func ToolAuthorizeHandler(w http.ResponseWriter, r *http.Request) {
	var body toolAuthorizeRequest
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	body.ToolName = strings.TrimSpace(body.ToolName)
	if body.ToolName == "" {
		BadRequest(w, "tool_name is required")
		return
	}

	level := ToolLevelOf(body.ToolName, toolArgsMap(body.Arguments))
	mode := strings.TrimSpace(body.ToolsMode)
	if mode == "" {
		mode = DefaultToolsMode
	}

	if verdict := checkPlanCredential(body.PlanPhase, level, body.PlanEpoch, body.SessionID, r.Context()); !verdict.Allowed {
		slog.Warn("plan credential rejected",
			"session", body.SessionID, "tool", body.ToolName,
			"engine_epoch", body.PlanEpoch, "reason", verdict.Reason)
		OK(w, toolAuthorizeResponse{
			Allowed:  false,
			Level:    level,
			Enforced: verdict.Enforced,
			Reason:   verdict.Reason,
		})
		return
	}

	resp := toolAuthorizeResponse{
		Allowed:              true,
		Level:                level,
		RequiresUserApproval: RequiresConfirmation(level, mode),
		RequiresSecondCheck:  RequiresSecondCheckFor(body.ToolName, level),
		Rollback:             ToolRollbackCapability(body.ToolName),
	}

	if resp.RequiresSecondCheck {
		detail := "level=" + string(level) + " mode=" + mode
		if resp.Enforced {
			detail += " enforced"
		}
		db.AuditLog(r.Context(), body.UserID, parseTenantID(string(body.TenantID)),
			"tool.authorize", "tool:"+body.ToolName, detail, remoteIP(r),
			map[string]interface{}{
				"tool":       body.ToolName,
				"level":      string(level),
				"mode":       mode,
				"tool_call":  body.ToolCallID,
				"session_id": body.SessionID,
				"rollback":   resp.Rollback,
				"enforced":   resp.Enforced,
			})
	}

	OK(w, resp)
}

type planCredentialVerdict struct {
	Allowed  bool
	Enforced bool
	Reason   string
}

func judgePlanCredential(phase string, level ToolLevel, engineEpoch int, plan *Plan, planErr error) planCredentialVerdict {
	if phase != PlanPhaseExecuting || level == ToolLevelRead {
		return planCredentialVerdict{Allowed: true}
	}
	switch {
	case planErr != nil && !errors.Is(planErr, errPlanNotFound):
		return planCredentialVerdict{Reason: "plan authorization unavailable, please retry"}
	case plan == nil || !plan.Approved:
		return planCredentialVerdict{Reason: "no approved plan for this session; re-approve before changing state"}
	case engineEpoch != plan.Epoch:
		return planCredentialVerdict{
			Enforced: true,
			Reason:   "plan was revised and re-approved; this tool call holds a stale epoch",
		}
	}
	return planCredentialVerdict{Allowed: true}
}

func checkPlanCredential(phase string, level ToolLevel, engineEpoch int, sessionID string, ctx context.Context) planCredentialVerdict {
	if phase != PlanPhaseExecuting || level == ToolLevelRead {
		return planCredentialVerdict{Allowed: true}
	}
	plan, err := loadPlan(ctx, db.Redis, sessionID)
	if err != nil && !errors.Is(err, errPlanNotFound) {
		slog.Error("plan credential check failed; refusing state change",
			"session", sessionID, "error", err)
	}
	return judgePlanCredential(phase, level, engineEpoch, plan, err)
}

func toolArgsMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil
	}
	return args
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
