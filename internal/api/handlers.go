package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

func handleHealth(w http.ResponseWriter, r *http.Request) {
	JSON(w, http.StatusOK, APIResponse{
		Success: true,
		Data:    map[string]string{"status": "ok"},
	})
}

func handleReadiness(w http.ResponseWriter, r *http.Request) {
	deps := map[string]string{
		"postgres": "up",
		"redis":    "up",
	}
	ready := true
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if !db.GlobalDBManager.IsAvailable() {
		deps["postgres"] = "down"
		ready = false
	} else if err := db.GlobalDBManager.Ping(ctx); err != nil {
		deps["postgres"] = "down"
		ready = false
	}
	if db.Redis == nil || db.Redis.Ping(ctx).Err() != nil {
		deps["redis"] = "down"
		ready = false
	}
	mergeInstanceIdentity(deps)

	if !ready {
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false,
			Error:   "dependencies not ready",
			Data:    deps,
		})
		return
	}
	JSON(w, http.StatusOK, APIResponse{
		Success: true,
		Data:    deps,
	})
}

var errNotSessionOwner = errors.New("session does not belong to the current user")

const userStopSignalTTL = 300 * time.Second

func markUserStop(ctx context.Context, sessionID string) {
	if db.Redis == nil || sessionID == "" {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	key := db.RedisKey("engine:interrupt:") + sessionID
	if err := db.Redis.Set(wctx, key, "1", userStopSignalTTL).Err(); err != nil {
		slog.Warn("mark user stop failed; engine may treat this cancel as transport loss",
			"session_id", sessionID, "error", err)
	}
}

func cancelSessionRun(ctx context.Context, sessionMgr *session.Manager, sessionID, userID string) (string, error) {
	if v, ok := sessionCancels.Load(sessionID); ok {
		sc := v.(*sessionCancel)
		if sc.userID != userID {
			return "", errNotSessionOwner
		}
		if !sessionCancels.CompareAndDelete(sessionID, v) {
			return "no_active_task", nil
		}
		if err := BroadcastSubagentSessionCancel(ctx, sessionID, "parent"); err != nil {
			slog.Warn("subagent session cancel broadcast failed",
				"session_id", sessionID, "error", err)
		}
		markUserStop(ctx, sessionID)
		sc.cancel()
		slog.Info("session cancelled", "session_id", sessionID)
		return "cancelled", nil
	}

	if sessionMgr != nil {
		sess, sessErr := sessionMgr.GetSession(ctx, sessionID)
		if sessErr != nil {
			if !errors.Is(sessErr, session.ErrSessionNotFound) {
				return "", sessErr
			}
			return "no_active_task", nil
		}
		if sess == nil || sess.UserID != userID {
			return "", errNotSessionOwner
		}
	}
	if err := CancelSessionBroadcast(ctx, sessionID, userID); err == nil {
		return "cancel_requested", nil
	}
	return "no_active_task", nil
}

func handleCancel(w http.ResponseWriter, r *http.Request, sessionMgr *session.Manager) {
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	status, err := cancelSessionRun(r.Context(), sessionMgr, sessionID, claims.UserID)
	switch {
	case errors.Is(err, errNotSessionOwner):
		Forbidden(w, "session does not belong to the current user")
		return
	case err != nil:
		InternalError(w, "session check failed")
		return
	}
	OK(w, map[string]string{"status": status, "session_id": sessionID})
}
