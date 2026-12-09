package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

var (
	depsSpecRe       = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?(?:[<>=!~]=?[A-Za-z0-9.*+_-]+)?$`)
	depsNameRe       = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	depsJobIDRe      = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	depsSnapshotIDRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{9}Z-[a-z0-9]{6}$`)
)

const (
	maxDepsSpecLen          = 128
	maxDepsNameLen          = 128
	maxDepsSnapshotLabelLen = 120
)

type DepsHandler struct {
	pythonClient *engine.PythonClient
	busy         int32
}

var depsEngineStatusRe = regexp.MustCompile(`returned (\d{3}): ([\s\S]*)$`)

func depsEngineDetail(body string) string {
	body = strings.TrimSpace(body)
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(body), &payload); err == nil {
		switch d := payload["detail"].(type) {
		case string:
			if d != "" {
				return d
			}
		case map[string]interface{}:
			if msg, ok := d["error"].(string); ok && msg != "" {
				return msg
			}
		}
	}
	if len(body) > 400 {
		return body[:400]
	}
	if body == "" {
		return "python engine error"
	}
	return body
}

func depsEngineConflicts(body string) string {
	body = strings.TrimSpace(body)
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return ""
	}
	detail, ok := payload["detail"].(map[string]interface{})
	if !ok {
		return ""
	}
	conflicts, ok := detail["conflicts"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(conflicts)
}

func depsEngineJobID(body string) string {
	body = strings.TrimSpace(body)
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return ""
	}
	detail, ok := payload["detail"].(map[string]interface{})
	if !ok {
		return ""
	}
	jobID, _ := detail["job_id"].(string)
	return strings.TrimSpace(jobID)
}

func depsEngineFailure(w http.ResponseWriter, err error) {
	var up *engine.UpstreamError
	if errors.As(err, &up) {
		depsUpstreamFailure(w, err, up)
		return
	}

	switch engine.FailureKindOf(err) {
	case engine.FailureTimeout:
		logAndRespondRetryable(w, err, http.StatusGatewayTimeout,
			"python engine timed out while running the dependency command — retry shortly (pip cold start can take a while)",
			boolPtr(true))
	case engine.FailureUnreachable:
		logAndRespondRetryable(w, err, http.StatusBadGateway,
			"python engine unreachable: connection failed (engine process down or address misconfigured)",
			boolPtr(true))
	default:
		if m := depsEngineStatusRe.FindStringSubmatch(err.Error()); m != nil {
			status, _ := strconv.Atoi(m[1])
			depsUpstreamFailure(w, err, &engine.UpstreamError{
				Method: "<unknown>", Path: "<unknown>", Status: status, Body: m[2],
			})
			return
		}
		var syn *json.SyntaxError
		var typ *json.UnmarshalTypeError
		if errors.As(err, &syn) || errors.As(err, &typ) {
			logAndRespond(w, err, http.StatusBadGateway,
				"python engine returned a malformed response (not JSON)")
			return
		}
		logAndRespond(w, err, http.StatusBadGateway, "python engine request failed")
	}
}

func depsUpstreamFailure(w http.ResponseWriter, err error, up *engine.UpstreamError) {
	body, jsonOK := depsEngineBody(up.Body)
	detail := ""
	if jsonOK {
		detail = depsEngineDetail(body)
	}

	switch up.Status {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict:
		msg := detail
		if msg == "" {
			msg = http.StatusText(up.Status)
		}
		resp := APIResponse{Success: false, Error: msg}
		params := map[string]interface{}{}
		if conflicts := depsEngineConflicts(body); conflicts != "" {
			params["conflicts"] = conflicts
		}
		if jobID := depsEngineJobID(body); jobID != "" {
			params["job_id"] = jobID
		}
		if len(params) > 0 {
			resp.Params = params
		}
		JSON(w, up.Status, resp)
	case http.StatusUnauthorized, http.StatusForbidden:
		logAndRespond(w, err, http.StatusBadGateway,
			"python engine rejected the gateway credentials ("+strconv.Itoa(up.Status)+
				"): X-Internal-Token mismatch between gateway and engine")
	case http.StatusTooManyRequests:
		logAndRespondRetryable(w, err, http.StatusServiceUnavailable,
			"python engine is throttling gateway requests (429) — retry shortly", boolPtr(true))
	case http.StatusServiceUnavailable:
		msg := "python engine not ready (503)"
		if detail != "" {
			msg = detail
		}
		logAndRespondRetryable(w, err, http.StatusServiceUnavailable, msg, boolPtr(true))
	case http.StatusGatewayTimeout:
		logAndRespondRetryable(w, err, http.StatusGatewayTimeout,
			"python engine timed out (504)", boolPtr(true))
	case http.StatusBadGateway:
		msg := "python engine reported a failure (502)"
		if detail != "" {
			msg = "python engine error: " + detail
		}
		logAndRespond(w, err, http.StatusBadGateway, msg)
	default:
		logAndRespond(w, err, http.StatusBadGateway,
			"python engine reported an internal error ("+strconv.Itoa(up.Status)+")")
	}
}

func depsEngineBody(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	var probe map[string]interface{}
	if json.Unmarshal([]byte(trimmed), &probe) != nil {
		return "", false
	}
	return trimmed, true
}

func boolPtr(b bool) *bool { return &b }

func auditDeps(r *http.Request, action, resource, detail string, ok bool) {
	claims := auth.GetClaims(r.Context())
	userID := ""
	var tenantID int16
	if claims != nil {
		userID = claims.UserID
		tenantID = claims.TenantID
	}
	db.AuditLog(r.Context(), userID, tenantID, action, resource, detail, r.RemoteAddr,
		map[string]interface{}{"success": ok})
}

func (h *DepsHandler) requireEngine(w http.ResponseWriter) bool {
	if h.pythonClient == nil {
		ServiceUnavailable(w, "python engine not available")
		return false
	}
	return true
}

const depsCallTimeout = 150 * time.Second

func depsRequestOptions(pc *engine.PythonClient) []engine.RequestOption {
	timeout := depsCallTimeout
	if pc != nil {
		if configured := pc.SyncTimeout(); configured > timeout {
			timeout = configured
		}
	}
	return []engine.RequestOption{
		engine.WithRequestTimeout(timeout),
		engine.WithoutRetry(),
		engine.WithoutCooldown(),
	}
}

func (h *DepsHandler) opts() []engine.RequestOption {
	return depsRequestOptions(h.pythonClient)
}

func (h *DepsHandler) List(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	var resp map[string]interface{}
	if err := h.pythonClient.GetJSON(r.Context(), "/internal/deps/list", &resp, h.opts()...); err != nil {
		depsEngineFailure(w, err)
		return
	}
	OK(w, resp)
}

func (h *DepsHandler) Search(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		BadRequest(w, "q is required")
		return
	}
	if len(q) > maxDepsNameLen || !depsNameRe.MatchString(q) {
		BadRequest(w, "q must be an exact package name (letters, digits, dot, underscore or hyphen)")
		return
	}
	var resp map[string]interface{}
	if err := h.pythonClient.GetJSON(
		r.Context(), "/internal/deps/search?q="+url.QueryEscape(q), &resp, h.opts()...,
	); err != nil {
		depsEngineFailure(w, err)
		return
	}
	OK(w, resp)
}

func (h *DepsHandler) Install(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	var body struct {
		Spec string `json:"spec"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	spec := strings.TrimSpace(body.Spec)
	if len(spec) > maxDepsSpecLen || !depsSpecRe.MatchString(spec) {
		BadRequest(w, "invalid package spec: expected a package name optionally followed by one version operator")
		return
	}

	if !atomic.CompareAndSwapInt32(&h.busy, 0, 1) {
		JSON(w, http.StatusConflict, APIResponse{
			Success: false,
			Error:   "another dependency task is already running",
		})
		return
	}
	defer atomic.StoreInt32(&h.busy, 0)

	var resp map[string]interface{}
	err := h.pythonClient.PostJSON(
		context.WithoutCancel(r.Context()), "/internal/deps/install",
		map[string]string{"spec": spec}, &resp, h.opts()...,
	)
	if err != nil {
		auditDeps(r, "deps.install", "pip:"+spec, "install rejected or failed: "+err.Error(), false)
		depsEngineFailure(w, err)
		return
	}
	auditDeps(r, "deps.install", "pip:"+spec, "install job queued", true)
	OK(w, resp)
}

func (h *DepsHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	name := strings.TrimSpace(body.Name)
	if len(name) > maxDepsNameLen || !depsNameRe.MatchString(name) {
		BadRequest(w, "invalid package name: version specifiers, spaces, paths and URLs are not allowed")
		return
	}

	if !atomic.CompareAndSwapInt32(&h.busy, 0, 1) {
		JSON(w, http.StatusConflict, APIResponse{
			Success: false,
			Error:   "another dependency task is already running",
		})
		return
	}
	defer atomic.StoreInt32(&h.busy, 0)

	var resp map[string]interface{}
	err := h.pythonClient.PostJSON(
		context.WithoutCancel(r.Context()), "/internal/deps/uninstall",
		map[string]string{"name": name}, &resp, h.opts()...,
	)
	if err != nil {
		auditDeps(r, "deps.uninstall", "pip:"+name, "uninstall failed: "+err.Error(), false)
		depsEngineFailure(w, err)
		return
	}
	auditDeps(r, "deps.uninstall", "pip:"+name, "uninstalled", true)
	OK(w, resp)
}

func (h *DepsHandler) Jobs(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	path := "/internal/deps/jobs"
	if strings.TrimSpace(r.URL.Query().Get("active")) != "" {
		path += "?active=1"
	}
	var resp map[string]interface{}
	if err := h.pythonClient.GetJSON(r.Context(), path, &resp, h.opts()...); err != nil {
		depsEngineFailure(w, err)
		return
	}
	OK(w, resp)
}

func (h *DepsHandler) Job(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	id := r.PathValue("id")
	if !depsJobIDRe.MatchString(id) {
		BadRequest(w, "invalid job id")
		return
	}
	var resp map[string]interface{}
	if err := h.pythonClient.GetJSON(r.Context(), "/internal/deps/jobs/"+escSeg(id), &resp, h.opts()...); err != nil {
		depsEngineFailure(w, err)
		return
	}
	OK(w, resp)
}

func (h *DepsHandler) ListSnapshots(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	var resp map[string]interface{}
	if err := h.pythonClient.GetJSON(r.Context(), "/internal/deps/snapshots", &resp, h.opts()...); err != nil {
		depsEngineFailure(w, err)
		return
	}
	OK(w, resp)
}

func (h *DepsHandler) CreateSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	var body struct {
		Label string `json:"label"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	label := strings.TrimSpace(body.Label)
	if len(label) > maxDepsSnapshotLabelLen {
		BadRequest(w, "label is too long (max 120 characters)")
		return
	}

	var resp map[string]interface{}
	err := h.pythonClient.PostJSON(
		r.Context(), "/internal/deps/snapshots", map[string]string{"label": label}, &resp, h.opts()...,
	)
	if err != nil {
		auditDeps(r, "deps.snapshot", "pip:snapshot", "snapshot failed: "+err.Error(), false)
		depsEngineFailure(w, err)
		return
	}
	auditDeps(r, "deps.snapshot", "pip:snapshot", "snapshot created", true)
	OK(w, resp)
}

func (h *DepsHandler) RestoreSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.requireEngine(w) {
		return
	}
	id := r.PathValue("id")
	if !depsSnapshotIDRe.MatchString(id) {
		BadRequest(w, "invalid snapshot id")
		return
	}

	var body struct {
		DryRun bool `json:"dry_run"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}

	if !body.DryRun {
		if !atomic.CompareAndSwapInt32(&h.busy, 0, 1) {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "another dependency task is already running",
			})
			return
		}
		defer atomic.StoreInt32(&h.busy, 0)
	}

	var resp map[string]interface{}
	err := h.pythonClient.PostJSON(
		r.Context(),
		"/internal/deps/snapshots/"+escSeg(id)+"/restore",
		map[string]bool{"dry_run": body.DryRun},
		&resp,
		h.opts()...,
	)
	if err != nil {
		if !body.DryRun {
			auditDeps(r, "deps.restore", "pip:snapshot:"+id, "restore rejected or failed: "+err.Error(), false)
		}
		depsEngineFailure(w, err)
		return
	}
	if !body.DryRun {
		auditDeps(r, "deps.restore", "pip:snapshot:"+id, "restore job queued", true)
	}
	OK(w, resp)
}

func registerDepsRoutes(
	mux *http.ServeMux,
	authMW, rlMW routeMiddleware,
	pythonClient *engine.PythonClient,
) {
	h := &DepsHandler{pythonClient: pythonClient}
	readMW := RequirePlatformOwner(auth.PermAdminRead)
	writeMW := RequirePlatformOwner(auth.PermAdminWrite)

	mux.Handle("GET /v1/admin/deps/list", authMW(rlMW(readMW(http.HandlerFunc(h.List)))))
	mux.Handle("GET /v1/admin/deps/search", authMW(rlMW(readMW(http.HandlerFunc(h.Search)))))
	mux.Handle("GET /v1/admin/deps/jobs", authMW(rlMW(readMW(http.HandlerFunc(h.Jobs)))))
	mux.Handle("GET /v1/admin/deps/jobs/{id}", authMW(rlMW(readMW(http.HandlerFunc(h.Job)))))
	mux.Handle("GET /v1/admin/deps/snapshots", authMW(rlMW(readMW(http.HandlerFunc(h.ListSnapshots)))))
	mux.Handle("POST /v1/admin/deps/install", authMW(rlMW(writeMW(http.HandlerFunc(h.Install)))))
	mux.Handle("POST /v1/admin/deps/uninstall", authMW(rlMW(writeMW(http.HandlerFunc(h.Uninstall)))))
	mux.Handle("POST /v1/admin/deps/snapshots", authMW(rlMW(writeMW(http.HandlerFunc(h.CreateSnapshot)))))
	mux.Handle(
		"POST /v1/admin/deps/snapshots/{id}/restore",
		authMW(rlMW(writeMW(http.HandlerFunc(h.RestoreSnapshot)))),
	)
}
