package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	sessionRecoverStaleAfter = 6 * time.Minute
	reconcilerSweepInterval  = 60 * time.Second
)

func (h *SubmitHandler) RecoverSession(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.UserID == "" {
		Unauthorized(w, "authentication required")
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("session_id"))
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "database unavailable")
		return
	}
	ctx := r.Context()

	owned, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT 1 AS ok FROM sessions WHERE id = $1 AND user_id = $2::uuid`, sessionID, claims.UserID)
	if err != nil {
		slog.Error("session recover: ownership query failed", "session_id", sessionID, "error", err)
		ServiceUnavailable(w, "database unavailable")
		return
	}
	if owned == nil {
		NotFound(w, "session not found")
		return
	}

	row, err := db.GlobalDBManager.FetchOne(ctx, `
		SELECT id::text AS id, status, COALESCE(run_token, '') AS run_token,
		       COALESCE(checkpoint_at, updated_at, created_at) AS touched_at
		  FROM agent_runs
		 WHERE session_id = $1
		   AND status IN ('running', 'checkpointed', 'resuming')
		 ORDER BY COALESCE(checkpoint_at, updated_at, created_at) DESC
		 LIMIT 1`, sessionID)
	if err != nil {
		slog.Error("session recover: active run query failed", "session_id", sessionID, "error", err)
		ServiceUnavailable(w, "database unavailable")
		return
	}
	if row == nil {
		OK(w, map[string]interface{}{
			"recovered":           0,
			"reason":              "no_active_run",
			"retry_after_seconds": 0,
		})
		return
	}

	runID := recoverAsString(row["id"])
	status := recoverAsString(row["status"])
	runToken := recoverAsString(row["run_token"])
	touchedAt := recoverAsTime(row["touched_at"])

	held, lockErr := sessionRunLockHeld(ctx, sessionID)
	if lockErr != nil {
		ServiceUnavailable(w, "lock state unavailable")
		return
	}
	if held {
		JSONWithRetryable(w, http.StatusConflict, CodeSessionBusy, map[string]interface{}{
			"retry_after_seconds": int(reconcilerSweepInterval.Seconds()),
		}, "session run still active", true)
		return
	}

	if wait := sessionRecoverStaleAfter - time.Since(touchedAt); wait > 0 {
		JSONWithRetryable(w, http.StatusConflict, CodeSessionBusy, map[string]interface{}{
			"retry_after_seconds": int((wait + reconcilerSweepInterval).Seconds()),
		}, "session run not stale yet", true)
		return
	}

	if held, lockErr = sessionRunLockHeld(ctx, sessionID); lockErr == nil && held {
		JSONWithRetryable(w, http.StatusConflict, CodeSessionBusy, map[string]interface{}{
			"retry_after_seconds": int(reconcilerSweepInterval.Seconds()),
		}, "session run still active", true)
		return
	}

	affected, err := db.GlobalDBManager.Execute(ctx, `
		UPDATE agent_runs
		   SET status = 'abandoned', updated_at = NOW()
		 WHERE id = $1
		   AND run_token = $2
		   AND status IN ('running', 'checkpointed', 'resuming')`, runID, runToken)
	if err != nil {
		slog.Error("session recover: update failed", "session_id", sessionID, "run_id", runID, "error", err)
		ServiceUnavailable(w, "database unavailable")
		return
	}
	if affected == 0 {
		OK(w, map[string]interface{}{
			"recovered":           0,
			"reason":              "already_settled",
			"retry_after_seconds": 0,
		})
		return
	}

	slog.Info("session recovered manually",
		"session_id", sessionID, "run_id", runID,
		"previous_status", status, "user_id", claims.UserID)
	OK(w, map[string]interface{}{
		"recovered":           1,
		"run_id":              runID,
		"previous_status":     status,
		"retry_after_seconds": 0,
	})
}

func sessionRunLockHeld(ctx context.Context, sessionID string) (bool, error) {
	if db.Redis == nil {
		return false, fmt.Errorf("redis unavailable")
	}
	n, err := db.Redis.Exists(ctx, agentRunLockPrefix+sessionID).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func recoverAsString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func recoverAsTime(v interface{}) time.Time {
	if t, ok := v.(time.Time); ok {
		return t
	}
	return time.Now()
}
