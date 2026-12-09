package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request) (map[string]interface{}, bool) {
	body := map[string]interface{}{}
	if r.ContentLength == 0 {
		return body, true
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		if errors.Is(err, io.EOF) {
			return map[string]interface{}{}, true
		}
		BadRequest(w, ErrInvalidReq)
		return nil, false
	}
	if body == nil {
		body = map[string]interface{}{}
	}
	return body, true
}

func escSeg(s string) string { return url.PathEscape(s) }

func writeTypedProxyError(w http.ResponseWriter, payload interface{}) bool {
	body, ok := payload.(map[string]interface{})
	if !ok {
		return false
	}
	success, ok := body["success"].(bool)
	if !ok || success {
		return false
	}
	errorCode, ok := body["error_code"].(string)
	if !ok {
		return false
	}
	status := 0
	fallback := ""
	switch errorCode {
	case CodeNotFound:
		status, fallback = http.StatusNotFound, ErrNotFound
	case CodeForbidden:
		status, fallback = http.StatusForbidden, "insufficient permissions"
	default:
		return false
	}
	message, _ := body["error"].(string)
	if message == "" {
		message = fallback
	}
	JSONWithCode(w, status, errorCode, nil, message)
	return true
}

func registerProxyRoutes(
	mux *http.ServeMux,
	authMW, rlMW, kbRateMW routeMiddleware,
	pythonClient *engine.PythonClient,
	userSem *UserSemaphorePool,
) {
	type proxyOpt struct {
		methods       []string
		logTag        string
		mutateBody    func(w http.ResponseWriter, r *http.Request, body map[string]interface{}) bool
		guardBody     func(w http.ResponseWriter, r *http.Request, body map[string]interface{}) bool
		forwardQuery  []string
		afterResponse func(r *http.Request, reqBody map[string]any, resp map[string]any)
	}
	newProxy := func(prefix string, opt proxyOpt) func(func(*http.Request) string) http.HandlerFunc {
		return func(buildPath func(*http.Request) string) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				if pythonClient == nil {
					InternalError(w, "python engine not available")
					return
				}
				claims := auth.GetClaims(r.Context())
				if claims == nil || claims.TenantID == 0 {
					Unauthorized(w, "missing tenant context")
					return
				}
				proxiedPath := buildPath(r) + "?"
				if len(opt.forwardQuery) > 0 {
					q := r.URL.Query()
					var parts []string
					for _, key := range opt.forwardQuery {
						for _, v := range q[key] {
							parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(v))
						}
					}
					if len(parts) > 0 {
						proxiedPath += strings.Join(parts, "&") + "&"
					}
				}
				proxiedPath += "user_id=" + url.QueryEscape(claims.UserID) + "&tenant_id=" + url.QueryEscape(tenantStr(claims.TenantID))
				var resp interface{}
				var err error
				var reqBody map[string]interface{}
				switch r.Method {
				case "GET":
					err = pythonClient.GetJSON(r.Context(), proxiedPath, &resp)
				case "POST":
					body, ok := decodeOptionalJSON(w, r)
					if !ok {
						return
					}
					if opt.mutateBody != nil && !opt.mutateBody(w, r, body) {
						return
					}
					if opt.guardBody != nil && !opt.guardBody(w, r, body) {
						return
					}
					reqBody = body
					reqCtx := r.Context()
					if sid, _ := body["session_id"].(string); sid != "" {
						reqCtx = engine.WithSession(reqCtx, sid)
					}
					err = pythonClient.PostJSON(reqCtx, proxiedPath, body, &resp)
				case "PUT":
					body, ok := decodeOptionalJSON(w, r)
					if !ok {
						return
					}
					if opt.mutateBody != nil && !opt.mutateBody(w, r, body) {
						return
					}
					if opt.guardBody != nil && !opt.guardBody(w, r, body) {
						return
					}
					reqBody = body
					err = pythonClient.PutJSON(r.Context(), proxiedPath, body, &resp)
				case "DELETE":
					err = pythonClient.DeleteJSON(r.Context(), proxiedPath, &resp)
				}
				if err != nil {
					slog.Error(opt.logTag+" proxy error", "path", proxiedPath, "error", err)
					logAndRespond(w, err, http.StatusInternalServerError, "internal error")
					return
				}
				if writeTypedProxyError(w, resp) {
					return
				}
				if opt.afterResponse != nil {
					if payload, ok := resp.(map[string]interface{}); ok {
						opt.afterResponse(r, reqBody, payload)
					}
				}
				OK(w, resp)
			}
		}
	}

	pathFn := func(static string) func(*http.Request) string {
		return func(*http.Request) string { return static }
	}
	pathParam := func(prefix string) func(*http.Request) string {
		return func(r *http.Request) string { return prefix + "/" + escSeg(r.PathValue("id")) }
	}
	pathParamSuffix := func(prefix, suffix string) func(*http.Request) string {
		return func(r *http.Request) string {
			return prefix + "/" + escSeg(r.PathValue("id")) + suffix
		}
	}
	pathParamNamed := func(prefix, param, suffix string) func(*http.Request) string {
		return func(r *http.Request) string {
			return prefix + "/" + escSeg(r.PathValue(param)) + suffix
		}
	}

	kbP := newProxy("/v1/kb", proxyOpt{logTag: "kb"})
	mux.Handle("GET /v1/kb", authMW(kbRateMW(kbP(pathFn("/v1/kb")))))
	mux.Handle("POST /v1/kb", authMW(kbRateMW(kbP(pathFn("/v1/kb")))))
	mux.Handle("GET /v1/kb/settings", authMW(kbRateMW(kbP(pathFn("/v1/kb/settings")))))
	mux.Handle("PUT /v1/kb/settings", authMW(kbRateMW(kbP(pathFn("/v1/kb/settings")))))
	mux.Handle("POST /v1/kb/settings/verify", authMW(kbRateMW(kbP(pathFn("/v1/kb/settings/verify")))))
	mux.Handle("GET /v1/kb/admin/list", authMW(kbRateMW(kbP(pathFn("/v1/kb/admin/list")))))
	mux.Handle("GET /v1/kb/{id}", authMW(kbRateMW(kbP(pathParam("/v1/kb")))))
	mux.Handle("PUT /v1/kb/{id}", authMW(kbRateMW(kbP(pathParam("/v1/kb")))))
	mux.Handle("DELETE /v1/kb/{id}", authMW(kbRateMW(kbP(pathParam("/v1/kb")))))
	mux.Handle("POST /v1/kb/{id}/documents", authMW(kbRateMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pythonClient == nil {
			InternalError(w, "python engine not available")
			return
		}
		claims := auth.GetClaims(r.Context())
		pythonClient.ForwardRequest(w, r, "/v1/kb/"+escSeg(r.PathValue("id"))+"/documents?user_id="+url.QueryEscape(claims.UserID)+"&tenant_id="+url.QueryEscape(tenantStr(claims.TenantID)))
	}))))
	mux.Handle("GET /v1/kb/{id}/documents", authMW(kbRateMW(kbP(pathParamSuffix("/v1/kb", "/documents")))))
	mux.Handle("POST /v1/kb/{id}/build", authMW(kbRateMW(kbP(pathParamSuffix("/v1/kb", "/build")))))
	mux.Handle("POST /v1/kb/{id}/query", authMW(kbRateMW(kbP(pathParamSuffix("/v1/kb", "/query")))))
	previewP := newProxy("/v1/kb", proxyOpt{
		logTag:       "kb-preview",
		forwardQuery: []string{"offset", "limit"},
	})
	mux.Handle("GET /v1/kb/{id}/documents/{doc_id}/preview", authMW(kbRateMW(previewP(func(r *http.Request) string {
		return "/v1/kb/" + escSeg(r.PathValue("id")) + "/documents/" + escSeg(r.PathValue("doc_id")) + "/preview"
	}))))
	mux.Handle("PUT /v1/kb/{id}/visibility", authMW(kbRateMW(http.HandlerFunc(handleKBVisibility))))
	mux.Handle("PUT /v1/kb/{id}/status", authMW(kbRateMW(kbP(pathParamSuffix("/v1/kb", "/status")))))
	mux.Handle("GET /v1/kb/{id}/status", authMW(kbRateMW(kbP(pathParamSuffix("/v1/kb", "/status")))))
	mux.Handle("GET /v1/kb/{id}/stats", authMW(kbRateMW(kbP(pathParamSuffix("/v1/kb", "/stats")))))
	mux.Handle("GET /v1/knowledge/{id}/stats", authMW(kbRateMW(kbP(func(r *http.Request) string {
		return "/v1/knowledge/" + escSeg(r.PathValue("id")) + "/stats"
	}))))
	mux.Handle("POST /v1/kb/{id}/reindex", authMW(kbRateMW(kbP(pathParamSuffix("/v1/kb", "/reindex")))))
	mux.Handle("DELETE /v1/kb/{id}/documents", authMW(kbRateMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pythonClient == nil {
			InternalError(w, "python engine not available")
			return
		}
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.TenantID == 0 {
			Unauthorized(w, "missing tenant context")
			return
		}
		target := "/v1/kb/" + escSeg(r.PathValue("id")) + "/documents?doc_id=" + url.QueryEscape(r.URL.Query().Get("doc_id")) +
			"&user_id=" + url.QueryEscape(claims.UserID) + "&tenant_id=" + url.QueryEscape(tenantStr(claims.TenantID))
		var resp interface{}
		if err := pythonClient.DeleteJSON(r.Context(), target, &resp); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
			return
		}
		OK(w, resp)
	}))))

	chatP := newProxy("", proxyOpt{
		logTag:     "chat",
		mutateBody: InjectSessionRuntime,
		afterResponse: func(r *http.Request, reqBody map[string]interface{}, resp map[string]interface{}) {
			recordUnifiedUsageFromResponse(r, auth.GetClaims(r.Context()), reqBody, resp)
			if sid, _ := reqBody["session_id"].(string); sid != "" {
				syncProjectMirrorForSession(r.Context(), sid)
			}
		},
	})
	mux.Handle("POST /v1/chat/submit", authMW(rlMW(userConcurrencyMW(userSem, chatP(pathFn("/v1/chat/submit"))))))
	mux.Handle("GET /v1/chat/sessions/{id}/messages", authMW(rlMW(chatP(pathParamSuffix("/v1/chat/sessions", "/messages")))))
	mux.Handle("POST /v1/quick-execute", authMW(rlMW(userConcurrencyMW(userSem, chatP(pathFn("/v1/chat/submit"))))))

	capP := newProxy("", proxyOpt{logTag: "capabilities"})
	mux.Handle("GET /v1/capabilities", authMW(rlMW(capP(pathFn("/v1/capabilities")))))
	mux.Handle("POST /v1/capabilities/search", authMW(rlMW(capP(pathFn("/v1/capabilities/search")))))

	memP := newProxy("", proxyOpt{logTag: "memory", forwardQuery: []string{"project", "archived", "limit"}})

	mux.Handle("GET /v1/memory/profile", authMW(rlMW(memP(pathFn("/v1/memory/profile")))))
	mux.Handle("POST /v1/memory/profile", authMW(rlMW(memP(pathFn("/v1/memory/profile")))))
	mux.Handle("PUT /v1/memory/profile", authMW(rlMW(memP(pathFn("/v1/memory/profile")))))
	mux.Handle("DELETE /v1/memory/profile/{id}", authMW(rlMW(memP(pathParam("/v1/memory/profile")))))
	mux.Handle("POST /v1/memory/profile/{id}/scope", authMW(rlMW(memP(pathParamSuffix("/v1/memory/profile", "/scope")))))
	mux.Handle("POST /v1/memory/profile/clear", authMW(rlMW(memP(pathFn("/v1/memory/profile/clear")))))
	mux.Handle("POST /v1/memory/search", authMW(rlMW(memP(pathFn("/v1/memory/search")))))
	mux.Handle("POST /v1/memory/organize", authMW(rlMW(memP(pathFn("/v1/memory/organize")))))
	mux.Handle("GET /v1/memory/organize/status", authMW(rlMW(memP(pathFn("/v1/memory/organize/status")))))
	mux.Handle("GET /v1/memory/summaries", authMW(rlMW(memP(pathFn("/v1/memory/summaries")))))
	mux.Handle("GET /v1/memory/conflicts", authMW(rlMW(memP(pathFn("/v1/memory/conflicts")))))
	mux.Handle("POST /v1/memory/conflicts/{conflict_id}/resolve", authMW(rlMW(memP(pathParamNamed("/v1/memory/conflicts", "conflict_id", "/resolve")))))
	mux.Handle("DELETE /v1/memory/conflicts/{conflict_id}", authMW(rlMW(memP(pathParamNamed("/v1/memory/conflicts", "conflict_id", "")))))

	mux.Handle("POST /v1/checkpoints/{cid}/restore", authMW(rlMW(http.HandlerFunc(CheckpointRestoreHandler(pythonClient)))))
	mux.Handle("POST /v1/checkpoints/{cid}/preflight", authMW(rlMW(http.HandlerFunc(CheckpointPreflightHandler()))))

	mux.Handle("POST /v1/checkpoints/{cid}/diff", authMW(rlMW(http.HandlerFunc(CheckpointDiffHandler(pythonClient)))))

	mux.Handle("POST /v1/checkpoints/{cid}/index", authMW(rlMW(http.HandlerFunc(CheckpointIndexHandler(pythonClient)))))
	mux.Handle("GET /v1/checkpoints/{cid}/index-patch/{sha}", authMW(rlMW(http.HandlerFunc(CheckpointIndexPatchHandler(pythonClient)))))
}
