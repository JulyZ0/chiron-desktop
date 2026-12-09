package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

const branchCondenseTimeout = 120 * time.Second

func BranchConversationHandler(sessionMgr *session.Manager, pythonClient *engine.PythonClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("id"))
		if sessionID == "" {
			BadRequest(w, "session id is required")
			return
		}

		var body struct {
			FromIndex     int    `json:"from_index"`
			KeepTail      *int   `json:"keep_tail"`
			Mode          string `json:"mode"`
			Title         string `json:"title"`
			IncludeFuture bool   `json:"include_future"`
		}
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, "invalid request")
			return
		}
		if body.FromIndex <= 0 {
			BadRequest(w, "from_index must be greater than 0")
			return
		}
		if body.Mode != "" && body.Mode != "condense" && body.Mode != "truncate" {
			BadRequest(w, "mode must be condense or truncate")
			return
		}
		if body.KeepTail != nil && *body.KeepTail < 0 {
			BadRequest(w, "keep_tail must not be negative")
			return
		}

		res, err := sessionMgr.BranchSession(r.Context(), sessionID, claims.UserID, session.BranchOptions{
			Title:     body.Title,
			FromIndex: body.FromIndex,
			KeepTail:  body.KeepTail,
			Mode:      body.Mode,
		})
		if err != nil {
			slog.Warn("branch conversation failed", "session", sessionID, "error", err)
			JSON(w, http.StatusBadRequest, APIResponse{
				Success: false,
				Error:   "cannot branch this conversation: " + err.Error(),
			})
			return
		}
		slog.Info("conversation branched",
			"source", sessionID, "new", res.SessionID,
			"mode", res.BranchMode, "state", res.BranchState, "copied", res.Copied)

		if res.Condensed {
			condenseBranchAsync(pythonClient, sessionMgr, res.SessionID, res.ParentSessionID, res.BranchFromSeq, res.KeepTail)
		}

		JSON(w, http.StatusCreated, APIResponse{
			Success: true,
			Data: map[string]interface{}{
				"session_id":        res.SessionID,
				"parent_session_id": res.ParentSessionID,
				"branch_from_seq":   res.BranchFromSeq,
				"branch_mode":       res.BranchMode,
				"branch_state":      res.BranchState,
				"copied":            res.Copied,
				"condensed":         res.Condensed,
			},
		})
	}
}

func BranchRetryHandler(sessionMgr *session.Manager, pythonClient *engine.PythonClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("id"))
		if sessionID == "" {
			BadRequest(w, "session id is required")
			return
		}

		info, err := sessionMgr.GetBranchInfo(r.Context(), sessionID)
		if err != nil {
			NotFound(w, "branch not found")
			return
		}
		if info.UserID != "" && claims.UserID != "" && info.UserID != claims.UserID {
			NotFound(w, "branch not found")
			return
		}
		if info.BranchMode != "condense" {
			BadRequest(w, "only condensed branches can be retried")
			return
		}
		if info.ParentSessionID == "" {
			BadRequest(w, "branch has no parent session to re-condense")
			return
		}
		if info.BranchState == "pending" {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "condense already in progress",
			})
			return
		}

		reset, err := sessionMgr.ResetBranchStateForRetry(r.Context(), sessionID)
		if err != nil {
			slog.Warn("branch retry reset failed", "session", sessionID, "error", err)
			JSON(w, http.StatusInternalServerError, APIResponse{
				Success: false,
				Error:   "cannot reset branch state: " + err.Error(),
			})
			return
		}
		if !reset {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "condense already in progress",
			})
			return
		}

		condenseBranchAsync(pythonClient, sessionMgr, sessionID, info.ParentSessionID, info.BranchFromSeq, info.KeepTail)
		slog.Info("branch condense retried", "session", sessionID, "source", info.ParentSessionID)
		JSON(w, http.StatusAccepted, APIResponse{
			Success: true,
			Data: map[string]interface{}{
				"session_id":   sessionID,
				"branch_mode":  info.BranchMode,
				"branch_state": "pending",
			},
		})
	}
}

func condenseBranchAsync(
	pythonClient *engine.PythonClient,
	sessionMgr *session.Manager,
	sessionID, srcSessionID string,
	fromIndex, keepTail int,
) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), branchCondenseTimeout)
		defer cancel()

		if pythonClient == nil {
			slog.Warn("branch condense skipped: engine client unavailable", "session", sessionID)
			_, _ = sessionMgr.MarkBranchState(ctx, sessionID, "failed")
			return
		}

		var resp struct {
			Summary        string `json:"summary"`
			Condensed      bool   `json:"condensed"`
			Degraded       bool   `json:"degraded"`
			Reason         string `json:"reason"`
			SourceMessages int    `json:"source_messages"`
		}
		body := map[string]any{
			"session_id":        srcSessionID,
			"from_index":        fromIndex,
			"keep_tail":         keepTail,
			"include_future":    false,
			"target_session_id": sessionID,
		}
		if err := pythonClient.PostJSON(ctx, "/v1/context/condense", body, &resp); err != nil {
			slog.Warn("branch condense request failed", "session", sessionID, "error", err)
			_, _ = sessionMgr.MarkBranchState(ctx, sessionID, "failed")
			return
		}

		summary := strings.TrimSpace(resp.Summary)
		if summary == "" {
			if _, err := sessionMgr.MarkBranchState(ctx, sessionID, "ready"); err != nil {
				slog.Warn("branch condense mark ready failed", "session", sessionID, "error", err)
			}
			return
		}

		wrote, err := sessionMgr.AppendBranchSummary(ctx, sessionID, summary)
		if err != nil {
			slog.Warn("branch summary persist failed", "session", sessionID, "error", err)
			_, _ = sessionMgr.MarkBranchState(ctx, sessionID, "failed")
			return
		}
		slog.Info("branch condensed",
			"session", sessionID, "source", srcSessionID,
			"chars", len(summary), "degraded", resp.Degraded, "wrote", wrote)
	}()
}
