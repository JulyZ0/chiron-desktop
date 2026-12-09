package api

import (
	"net/http"
	"net/url"
	"regexp"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

var jobIDRe = regexp.MustCompile(`^job_[a-f0-9]{6,32}$`)

type JobsHandler struct {
	pythonClient *engine.PythonClient
	sessionMgr   *session.Manager
}

func NewJobsHandler(pythonClient *engine.PythonClient, sessionMgr *session.Manager) *JobsHandler {
	return &JobsHandler{pythonClient: pythonClient, sessionMgr: sessionMgr}
}

func (h *JobsHandler) require(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.UserID == "" {
		Unauthorized(w, "authentication required")
		return "", "", false
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return "", "", false
	}
	if !ensureSessionOwner(r.Context(), w, h.sessionMgr, sessionID, claims.UserID) {
		return "", "", false
	}
	return sessionID, claims.UserID, true
}

func (h *JobsHandler) List(w http.ResponseWriter, r *http.Request) {
	if h.pythonClient == nil {
		ServiceUnavailable(w, "engine unavailable")
		return
	}
	sessionID, _, ok := h.require(w, r)
	if !ok {
		return
	}
	limit := r.URL.Query().Get("limit")
	if limit == "" {
		limit = "20"
	}
	path := "/internal/jobs?session_id=" + url.QueryEscape(sessionID) + "&limit=" + url.QueryEscape(limit)
	var resp map[string]interface{}
	ctx := engine.WithSession(r.Context(), sessionID)
	if err := h.pythonClient.GetJSON(ctx, path, &resp); err != nil {
		InternalError(w, "jobs list failed")
		return
	}
	OK(w, resp)
}

func (h *JobsHandler) Get(w http.ResponseWriter, r *http.Request) {
	if h.pythonClient == nil {
		ServiceUnavailable(w, "engine unavailable")
		return
	}
	sessionID, _, ok := h.require(w, r)
	if !ok {
		return
	}
	jobID := r.PathValue("job_id")
	if !jobIDRe.MatchString(jobID) {
		BadRequest(w, "invalid job id")
		return
	}
	path := "/internal/jobs/" + url.PathEscape(jobID) + "?session_id=" + url.QueryEscape(sessionID)
	var resp map[string]interface{}
	ctx := engine.WithSession(r.Context(), sessionID)
	if err := h.pythonClient.GetJSON(ctx, path, &resp); err != nil {
		InternalError(w, "job lookup failed")
		return
	}
	OK(w, resp)
}

func (h *JobsHandler) Kill(w http.ResponseWriter, r *http.Request) {
	if h.pythonClient == nil {
		ServiceUnavailable(w, "engine unavailable")
		return
	}
	sessionID, _, ok := h.require(w, r)
	if !ok {
		return
	}
	jobID := r.PathValue("job_id")
	if !jobIDRe.MatchString(jobID) {
		BadRequest(w, "invalid job id")
		return
	}
	path := "/internal/jobs/" + url.PathEscape(jobID) + "/kill?session_id=" + url.QueryEscape(sessionID)
	var resp map[string]interface{}
	ctx := engine.WithSession(r.Context(), sessionID)
	if err := h.pythonClient.PostJSON(ctx, path, map[string]interface{}{}, &resp); err != nil {
		InternalError(w, "job kill failed")
		return
	}
	OK(w, resp)
}
