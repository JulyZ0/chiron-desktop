package api

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

type ToolOutputChunk struct {
	Content    string `json:"content"`
	TotalBytes int    `json:"total_bytes"`
	TotalChars int    `json:"total_chars"`
	Offset     int    `json:"offset"`
	Limit      int    `json:"limit"`
	NextOffset int    `json:"next_offset"`
}

func (h *ConversationHandler) ToolOutput(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())

	sessionID := r.PathValue("id")
	toolCallID := r.PathValue("tcID")
	if sessionID == "" || toolCallID == "" {
		NotFound(w, "tool call not found")
		return
	}

	sess, err := h.sessionMgr.GetSession(r.Context(), sessionID)
	if err != nil || sess.UserID != claims.UserID {
		NotFound(w, "tool call not found")
		return
	}

	offset := 0
	if v := r.URL.Query().Get("offset"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil {
			offset = parsed
		}
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil {
			limit = parsed
		}
	}

	slice, err := h.sessionMgr.GetToolCallOutput(
		r.Context(), sessionID, toolCallID, offset, limit)
	if err != nil {
		slog.Warn("tool output read failed", "session", sessionID, "tool_call", toolCallID, "error", err)
		InternalError(w, "failed to read tool output")
		return
	}
	if !slice.Found {
		NotFound(w, "tool call not found")
		return
	}

	if offset < 0 {
		offset = 0
	}
	limit = session.ClampToolOutputLimit(limit)

	slog.Info("tool output read",
		"tenant_id", claims.TenantID, "session_id", sessionID,
		"ref", toolCallID, "offset", offset, "limit", limit, "bytes", slice.TotalBytes)

	JSON(w, http.StatusOK, APIResponse{Success: true, Data: ToolOutputChunk{
		Content:    slice.Content,
		TotalBytes: slice.TotalBytes,
		TotalChars: slice.TotalChars,
		Offset:     offset,
		Limit:      limit,
		NextOffset: slice.NextOffset,
	}})
}
