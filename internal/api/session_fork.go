package api


import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

func ForkConversationHandler(sessionMgr *session.Manager) http.HandlerFunc {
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
			FromIndex int    `json:"from_index"`
			Title     string `json:"title"`
		}
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, "invalid request")
			return
		}
		if body.FromIndex <= 0 {
			BadRequest(w, "from_index must be greater than 0")
			return
		}

		newID, copied, err := sessionMgr.ForkSession(r.Context(), sessionID, claims.UserID, body.Title, body.FromIndex)
		if err != nil {
			slog.Warn("fork conversation failed", "session", sessionID, "error", err)
			JSON(w, http.StatusBadRequest, APIResponse{
				Success: false,
				Error:   "cannot fork this conversation: " + err.Error(),
			})
			return
		}
		slog.Info("conversation forked", "source", sessionID, "new", newID, "copied", copied)
		JSON(w, http.StatusCreated, APIResponse{
			Success: true,
			Data: map[string]interface{}{
				"session_id":        newID,
				"parent_session_id": sessionID,
				"branch_from_seq":   body.FromIndex,
				"copied":            copied,
			},
		})
	}
}
