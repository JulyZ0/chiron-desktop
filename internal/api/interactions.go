package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

type InteractionHandler struct {
	python     *engine.UpstreamClient
	sessionMgr *session.Manager
}

func NewInteractionHandler(python *engine.UpstreamClient, sessionMgr *session.Manager) *InteractionHandler {
	return &InteractionHandler{python: python, sessionMgr: sessionMgr}
}

const interactionListMaxLimit = 50

func (h *InteractionHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := interactionIdentity(w, r)
	if !ok {
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("session_id"))
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	if !ensureSessionOwner(r.Context(), w, h.sessionMgr, sessionID, userID) {
		return
	}
	if h.python == nil {
		InternalError(w, "python engine not available")
		return
	}

	limit := interactionListLimit(r)
	target := "/v1/agent/sessions/" + url.PathEscape(sessionID) + "/interactions" +
		"?user_id=" + url.QueryEscape(userID) +
		"&tenant_id=" + url.QueryEscape(tenantID) +
		"&limit=" + strconv.Itoa(limit)

	var resp map[string]interface{}
	if err := h.python.GetJSON(r.Context(), target, &resp); err != nil {
		slog.Error("interactions: list proxy failed", "session", sessionID, "error", err)
		logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
		return
	}
	if _, code, _, _ := interactionEngineError(resp); code != "" {
		respondInteractionError(w, resp)
		return
	}
	items, _ := resp["items"].([]interface{})
	count, _ := resp["count"].(float64)
	OK(w, map[string]interface{}{
		"session_id": sessionID,
		"count":      int(count),
		"items":      items,
	})
}

func (h *InteractionHandler) ListForUser(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := interactionIdentity(w, r)
	if !ok {
		return
	}
	if h.python == nil {
		InternalError(w, "python engine not available")
		return
	}

	limit := interactionListLimit(r)
	target := "/v1/agent/interactions" +
		"?user_id=" + url.QueryEscape(userID) +
		"&tenant_id=" + url.QueryEscape(tenantID) +
		"&limit=" + strconv.Itoa(limit)

	var resp map[string]interface{}
	if err := h.python.GetJSON(r.Context(), target, &resp); err != nil {
		slog.Error("interactions: user list proxy failed", "user", userID, "error", err)
		logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
		return
	}
	if _, code, _, _ := interactionEngineError(resp); code != "" {
		respondInteractionError(w, resp)
		return
	}
	items, _ := resp["items"].([]interface{})
	count, _ := resp["count"].(float64)
	OK(w, map[string]interface{}{
		"count": int(count),
		"items": items,
	})
}

func (h *InteractionHandler) Resolve(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := interactionIdentity(w, r)
	if !ok {
		return
	}
	interactionID := strings.TrimSpace(r.PathValue("interaction_id"))
	if interactionID == "" {
		BadRequest(w, "interaction_id is required")
		return
	}
	var body struct {
		SessionID string                 `json:"session_id"`
		Response  map[string]interface{} `json:"response"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.SessionID = strings.TrimSpace(body.SessionID)
	if body.SessionID == "" {
		BadRequest(w, "session_id is required")
		return
	}
	if len(body.Response) == 0 {
		BadRequest(w, "response is required")
		return
	}
	if !ensureSessionOwner(r.Context(), w, h.sessionMgr, body.SessionID, userID) {
		return
	}
	if h.python == nil {
		InternalError(w, "python engine not available")
		return
	}

	payload := map[string]interface{}{
		"session_id": body.SessionID,
		"response":   body.Response,
		"user_id":    userID,
		"tenant_id":  tenantID,
	}
	target := "/v1/agent/interactions/" + url.PathEscape(interactionID) + "/resolve"
	var resp map[string]interface{}
	if err := h.python.PostJSON(r.Context(), target, payload, &resp); err != nil {
		slog.Error("interactions: resolve proxy failed", "session", body.SessionID,
			"interaction", interactionID, "error", err)
		logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
		return
	}
	if _, code, _, _ := interactionEngineError(resp); code != "" {
		slog.Info("interactions: resolve rejected by engine", "session", body.SessionID,
			"interaction", interactionID, "error_code", resp["error_code"])
		respondInteractionError(w, resp)
		return
	}
	OK(w, resp["data"])
}

func interactionIdentity(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.UserID == "" {
		Unauthorized(w, ErrAuthRequired)
		return "", "", false
	}
	if claims.TenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return "", "", false
	}
	return claims.UserID, tenantStr(claims.TenantID), true
}

func interactionListLimit(r *http.Request) int {
	const def = 20
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return def
	}
	if n > interactionListMaxLimit {
		return interactionListMaxLimit
	}
	return n
}

func ensureSessionOwner(ctx context.Context, w http.ResponseWriter,
	sessionMgr *session.Manager, sessionID, userID string) bool {
	if sessionMgr == nil {
		slog.Warn("interactions: session ownership check skipped (no session manager)")
		return true
	}
	sess, err := sessionMgr.GetSession(ctx, sessionID)
	if err != nil {
		if errors.Is(err, session.ErrSessionNotFound) {
			NotFound(w, ErrNotFound)
			return false
		}
		InternalError(w, "session check failed")
		return false
	}
	if sess == nil || sess.UserID != userID {
		Forbidden(w, "session does not belong to the current user")
		return false
	}
	return true
}

func interactionEngineError(resp map[string]interface{}) (msg, code string, status int, retryable *bool) {
	if resp == nil {
		return "", "", 0, nil
	}
	if okv, _ := resp["ok"].(bool); okv {
		return "", "", 0, nil
	}
	if rv, isBool := resp["retryable"].(bool); isBool {
		retryable = BoolPtr(rv)
	}
	msg, _ = resp["error"].(string)
	if msg == "" {
		msg = "engine rejected the request"
	}
	codeRaw, _ := resp["error_code"].(string)
	switch strings.TrimSpace(codeRaw) {
	case "not_found":
		return msg, CodeNotFound, http.StatusNotFound, retryable
	case "stale":
		return msg, CodeRequestFailed, http.StatusConflict, retryable
	case "invalid_decision":
		return msg, CodeInvalidRequest, http.StatusBadRequest, retryable
	case "invalid_request":
		return msg, CodeInvalidRequest, http.StatusBadRequest, retryable
	case "unauthorized":
		return msg, CodeAuthRequired, http.StatusUnauthorized, retryable
	case "storage_error":
		return msg, CodeInternal, http.StatusInternalServerError, retryable
	default:
		return msg, CodeRequestFailed, http.StatusInternalServerError, retryable
	}
}

func respondInteractionError(w http.ResponseWriter, resp map[string]interface{}) {
	msg, code, status, retryable := interactionEngineError(resp)
	if code == "" {
		return
	}
	if retryable != nil {
		JSONWithRetryable(w, status, code, nil, msg, *retryable)
		return
	}
	JSONWithCode(w, status, code, nil, msg)
}
