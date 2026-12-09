package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

type rewindRequest struct {
	UpToMessageID      string `json:"up_to_message_id"`
	Keep               int    `json:"keep"`
	RollbackCheckpoint bool   `json:"rollback_checkpoint"`
	CheckpointID       string `json:"checkpoint_id"`
	Force              bool   `json:"force"`
	Mode               string `json:"mode"`
	StashDirty         bool   `json:"stash_dirty"`
}

type rewindWorkspace struct {
	Requested    bool   `json:"requested"`
	CheckpointID string `json:"checkpoint_id,omitempty"`
	Applied      bool   `json:"applied"`
	Degraded     bool   `json:"degraded"`
	Reason       string `json:"reason,omitempty"`
}

func (h *ConversationHandler) Rewind(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	var req rewindRequest
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if req.Keep <= 0 && req.UpToMessageID == "" {
		BadRequest(w, "keep must be greater than 0 (it is 1-based)")
		return
	}
	req.CheckpointID = strings.TrimSpace(req.CheckpointID)
	req.UpToMessageID = strings.TrimSpace(req.UpToMessageID)
	req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))

	sess, err := h.sessionMgr.GetSession(r.Context(), id)
	if err != nil {
		NotFound(w, "conversation not found")
		return
	}
	if sess.UserID != claims.UserID {
		Forbidden(w, "access denied")
		return
	}

	if req.UpToMessageID != "" {
		keep, err := h.sessionMgr.ResolveRewindKeep(r.Context(), id, claims.UserID, req.UpToMessageID)
		if err != nil {
			respondRewindError(w, err)
			return
		}
		req.Keep = keep
	}

	preview, err := h.sessionMgr.PreviewRewind(r.Context(), id, claims.UserID, req.Keep)
	if err != nil {
		respondRewindError(w, err)
		return
	}
	if preview.Noop && !req.RollbackCheckpoint {
		OK(w, map[string]interface{}{
			"session_id":          id,
			"kept":                preview.Kept,
			"deleted":             0,
			"removed_turns":       0,
			"removed_tool_calls":  0,
			"removed_folds":       0,
			"workspace":           rewindWorkspace{Requested: false},
			"already_at_or_after": true,
		})
		return
	}

	stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer stopCancel()
	if status, err := cancelSessionRun(stopCtx, h.sessionMgr, id, claims.UserID); err != nil {
		slog.Warn("rewind: cancel run failed", "session_id", id, "error", err)
	} else {
		slog.Info("rewind: run cancelled", "session_id", id, "status", status)
	}
	if err := BroadcastSubagentSessionCancel(stopCtx, id, "session"); err != nil {
		slog.Warn("rewind: subagent cancel broadcast failed", "session_id", id, "error", err)
	}
	if err := h.interruptEngineSession(stopCtx, id, claims.UserID, "session rewound"); err != nil {
		slog.Warn("rewind: engine interrupt failed", "session_id", id, "error", err)
	}

	workspace := rewindWorkspace{Requested: req.RollbackCheckpoint}
	if req.RollbackCheckpoint {
		cid := req.CheckpointID
		if cid == "" {
			picked, err := pickRewindCheckpoint(r.Context(), claims, id, preview.DoomedTurns, preview.TailTurn)
			if err != nil {
				respondRewindError(w, err)
				return
			}
			cid = picked
		}
		workspace.CheckpointID = cid
		switch {
		case cid == "":
			workspace.Degraded = true
			workspace.Reason = "no usable checkpoint for the rewind point"
		default:
			projectID, owned, err := checkpointProject(r.Context(), claims, id, cid)
			if err != nil {
				respondRewindError(w, err)
				return
			}
			if !owned {
				JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil,
					"checkpoint not found in this conversation")
				return
			}
			waitProjectIdle(r.Context(), projectID)
			applied, err := restoreCheckpointForRewind(r, w, h.pythonClient, claims, cid, req)
			if err != nil {
				slog.Warn("rewind: checkpoint restore failed, conversation left intact",
					"session_id", id, "checkpoint", cid, "error", err)
				return
			}
			workspace.Applied = applied
		}
	}

	result, err := h.sessionMgr.RewindSession(r.Context(), id, claims.UserID, req.Keep)
	if err != nil {
		respondRewindError(w, err)
		return
	}

	db.AuditLog(r.Context(), claims.UserID, claims.TenantID, "conversation.rewind",
		"sessions:"+id, "", remoteIP(r),
		map[string]any{
			"keep":               req.Keep,
			"kept":               result.Kept,
			"deleted":            result.Deleted,
			"removed_turns":      result.RemovedTurns,
			"removed_tool_calls": result.RemovedToolCalls,
			"removed_folds":      result.RemovedFolds,
			"rollback":           req.RollbackCheckpoint,
			"checkpoint_id":      workspace.CheckpointID,
			"restore_applied":    workspace.Applied,
			"restore_degraded":   workspace.Degraded,
		})

	OK(w, map[string]interface{}{
		"session_id":         id,
		"kept":               result.Kept,
		"deleted":            result.Deleted,
		"removed_turns":      result.RemovedTurns,
		"removed_tool_calls": result.RemovedToolCalls,
		"removed_folds":      result.RemovedFolds,
		"workspace":          workspace,
	})
}

func pickRewindCheckpoint(ctx context.Context, claims *auth.Claims,
	sessionID string, doomedTurns []string, tailTurn string) (string, error) {
	turnID := tailTurn
	if len(doomedTurns) > 0 {
		turnID = doomedTurns[0]
	}
	if turnID == "" || db.GlobalDBManager == nil {
		return "", nil
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id FROM project_checkpoints
		  WHERE session_id = $1
		    AND turn_id = $2
		    AND state = 'ok'
		    AND COALESCE(tenant_id, 0) = $3
		    AND COALESCE(user_id, '') = $4
		  ORDER BY (COALESCE(trigger, '') = 'pre_turn') DESC, seq DESC
		  LIMIT 1`,
		sessionID, turnID, smTenantID(claims), claims.UserID)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", nil
	}
	return stringOf(row["id"]), nil
}

var errRewindRestoreFailed = errors.New("workspace restore failed")

func restoreCheckpointForRewind(r *http.Request, w http.ResponseWriter,
	python *engine.PythonClient, claims *auth.Claims, cid string, req rewindRequest) (bool, error) {
	if python == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, CodeServiceUnavailable, nil,
			"python engine not available, cannot roll back the workspace")
		return false, errRewindRestoreFailed
	}

	payload, err := json.Marshal(map[string]interface{}{
		"force":       req.Force,
		"mode":        req.Mode,
		"stash_dirty": req.StashDirty,
	})
	if err != nil {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "encode restore request"})
		return false, errRewindRestoreFailed
	}
	sub := r.Clone(r.Context())
	sub.SetPathValue("cid", cid)
	sub.Body = io.NopCloser(bytes.NewReader(payload))
	sub.ContentLength = int64(len(payload))

	capture := &captureResponse{header: http.Header{}}
	CheckpointRestoreHandler(python)(capture, sub)

	if capture.status == 0 {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "restore returned no response"})
		return false, errRewindRestoreFailed
	}
	if capture.status >= 200 && capture.status < 300 {
		return true, nil
	}
	for k, vs := range capture.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(capture.status)
	_, _ = w.Write(capture.body.Bytes())
	return false, errRewindRestoreFailed
}

type captureResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *captureResponse) Header() http.Header         { return c.header }
func (c *captureResponse) WriteHeader(status int)      { c.status = status }
func (c *captureResponse) Write(p []byte) (int, error) { return c.body.Write(p) }

func respondRewindError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, session.ErrSessionNotFound):
		NotFound(w, "conversation not found")
	case errors.Is(err, session.ErrSessionForbidden):
		Forbidden(w, "access denied")
	case errors.Is(err, session.ErrInvalidRewindKeep):
		BadRequest(w, session.ErrInvalidRewindKeep.Error()+" (it is 1-based)")
	case errors.Is(err, session.ErrRewindAnchorNotFound):
		JSONWithCode(w, http.StatusConflict, CodeRequestFailed, nil,
			"the rewind target no longer exists, reload the conversation and retry")
	default:
		logAndRespond(w, err, http.StatusInternalServerError, "rewind failed")
	}
}

func checkpointProject(ctx context.Context, claims *auth.Claims,
	sessionID, checkpointID string) (projectID string, ok bool, err error) {
	if db.GlobalDBManager == nil {
		return "", false, errors.New("database unavailable")
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(workspace_id, '') AS workspace_id FROM project_checkpoints
		  WHERE id = $1
		    AND session_id = $2
		    AND COALESCE(tenant_id, 0) = $3
		    AND COALESCE(user_id, '') = $4`,
		checkpointID, sessionID, smTenantID(claims), claims.UserID)
	if err != nil {
		return "", false, err
	}
	if row == nil {
		return "", false, nil
	}
	return stringOf(row["workspace_id"]), true, nil
}

func waitProjectIdle(ctx context.Context, projectID string) {
	if projectID == "" || db.GlobalDBManager == nil {
		return
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		active, err := projectHasActiveRuns(ctx, projectID)
		if err != nil || !active {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}
