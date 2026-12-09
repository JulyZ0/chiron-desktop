package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func subagentCancelChannel() string { return db.RedisKey("subagent:cancel") }

func cancelAckKey(runID string) string { return db.RedisKey("subagent:cancel:ack:") + runID }

const cancelAckWaitSeconds = 1

const lostNoOwner = "no_instance_claims_run"

func cancelStatusFor(acked bool) string {
	if acked {
		return "accepted"
	}
	return "lost"
}

func (h *SubagentHandler) waitCancelAck(ctx context.Context, runID string) bool {
	if h.rdb == nil || runID == "" {
		return false
	}
	lctx, cancel := context.WithTimeout(ctx, (cancelAckWaitSeconds+1)*time.Second)
	defer cancel()
	res := h.rdb.Do(lctx, "BLPOP", cancelAckKey(runID), cancelAckWaitSeconds)
	vals, err := res.Slice()
	return err == nil && len(vals) > 0
}

func (h *SubagentHandler) markRunLost(ctx context.Context, tenant, userID, runID, reason string) bool {
	if tenant == "" || userID == "" || runID == "" || h.store == nil {
		return false
	}
	n, err := h.store.Execute(ctx, `
UPDATE subagent_runs
   SET status = 'lost', finished_at = now(), error = $3
 WHERE id = $1 AND tenant_id = $2 AND (user_id = $4 OR user_id IS NULL)
   AND status NOT IN ('completed', 'failed', 'cancelled', 'lost')`, runID, tenant, reason, userID)
	if err != nil {
		slog.Warn("subagent mark lost failed", "run_id", runID, "error", err)
		return false
	}
	return n > 0
}

func BroadcastSubagentSessionCancel(ctx context.Context, sessionID, reason string) error {
	if sessionID == "" {
		return nil
	}
	if db.Redis == nil {
		return errRedisUnavailable
	}
	if reason == "" {
		reason = "parent"
	}
	payload, err := json.Marshal(subagentCancelBroadcast{SessionID: sessionID, Reason: reason})
	if err != nil {
		return err
	}
	return db.Redis.Publish(ctx, subagentCancelChannel(), payload).Err()
}

type subagentCancelBroadcast struct {
	RunID     string `json:"run_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Reason    string `json:"reason"`
}

func (h *SubagentHandler) publishCancel(b subagentCancelBroadcast) error {
	if h.rdb == nil {
		return errRedisUnavailable
	}
	payload, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return h.rdb.Do(context.Background(), "PUBLISH", subagentCancelChannel(), payload).Err()
}

func (h *SubagentHandler) CancelRun(w http.ResponseWriter, r *http.Request) {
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
	status, _, visible := h.runAccessForCaller(r.Context(), subagentTenant(claims), claims.UserID, runID)
	if !visible {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "subagent run not found"})
		return
	}
	if terminalRunStatuses[status] {
		OK(w, map[string]any{
			"status": "not_running", "run_id": runID, "run_status": status,
		})
		return
	}
	if err := h.publishCancel(subagentCancelBroadcast{
		RunID: runID, UserID: claims.UserID, Reason: "user",
	}); err != nil {
		slog.Error("subagent cancel publish failed", "run_id", runID, "error", err)
		JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "cancel unavailable"})
		return
	}

	owner, ownerMapped := engine.SubagentRunOwner(r.Context(), runID)

	acked := h.waitCancelAck(r.Context(), runID)
	replyStatus := cancelStatusFor(acked)
	if acked {
		slog.Info("subagent cancel accepted", "run_id", runID, "user_id", claims.UserID,
			"owner", owner.InstanceID)
		OK(w, map[string]string{"status": replyStatus, "run_id": runID})
		return
	}

	marked := h.markRunLost(r.Context(), subagentTenant(claims), claims.UserID, runID, lostNoOwner)
	slog.Warn("subagent cancel had no owner", "run_id", runID, "user_id", claims.UserID,
		"owner_mapped", ownerMapped, "marked_lost", marked)
	OK(w, map[string]any{
		"status":       replyStatus,
		"run_id":       runID,
		"reason":       lostNoOwner,
		"owner_mapped": ownerMapped,
		"marked_lost":  marked,
	})
}

func (h *SubagentHandler) CancelSessionRuns(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("session_id"))
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	if !h.sessionOwnedByCaller(r.Context(), sessionID, claims.UserID, claims.TenantID) {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "session not found"})
		return
	}
	if err := h.publishCancel(subagentCancelBroadcast{
		SessionID: sessionID, UserID: claims.UserID, Reason: "session",
	}); err != nil {
		slog.Error("subagent session cancel publish failed", "session_id", sessionID, "error", err)
		JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "cancel unavailable"})
		return
	}
	slog.Info("subagent session cancel requested", "session_id", sessionID, "user_id", claims.UserID)
	OK(w, map[string]string{"status": "accepted", "session_id": sessionID})
}

var terminalRunStatuses = map[string]bool{
	"completed": true,
	"failed":    true,
	"cancelled": true,
	"lost":      true,
	"partial":   true,
}
