package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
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
	fileStore *storage.AtomicStore,
) {
	type proxyOpt struct {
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
					// **503 而不是 500**：这是"运行时未配置"，不是服务器故障。
					// 客户端据此可以区分"该功能没装"与"服务挂了"。
					JSONWithCode(w, http.StatusServiceUnavailable, "engine_not_configured", nil,
						"python engine is not configured; this path has no local implementation yet")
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
					// **依赖不可用 ≠ 服务器故障**（P7-5 冒烟发现）。
					// 原来统一回 500，前端只能显示"服务器错误"，运维会去查网关本身，
					// 而真实原因是"python engine 没起/连不上"。
					// 改成 503 + 明确错误码：客户端据此可以降级或提示"该功能依赖未就绪"。
					status, code := proxyFailureStatus(err)
					JSONWithCode(w, status, code, nil, "python engine is not reachable; "+
						"this path has no local implementation yet")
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
	// 列表走**本地**（P7-3）：可见性规则与字段形状已在 `kb_list_local.go` 对齐。
	// Python 侧的 `list_knowledge_bases` 不再被调用。
	mux.Handle("GET /v1/kb", authMW(kbRateMW(http.HandlerFunc(KnowledgeBaseListHandler()))))
	// 创建走**本地**（P7-3）：校验顺序与 provider 一致性检查在 `kb_create_local.go`。
	mux.Handle("POST /v1/kb", authMW(kbRateMW(http.HandlerFunc(KnowledgeBaseCreateHandler()))))
	mux.Handle("GET /v1/kb/settings", authMW(kbRateMW(kbP(pathFn("/v1/kb/settings")))))
	mux.Handle("PUT /v1/kb/settings", authMW(kbRateMW(kbP(pathFn("/v1/kb/settings")))))
	mux.Handle("POST /v1/kb/settings/verify", authMW(kbRateMW(kbP(pathFn("/v1/kb/settings/verify")))))
	mux.Handle("GET /v1/kb/admin/list", authMW(kbRateMW(kbP(pathFn("/v1/kb/admin/list")))))
	// 详情与文档列表走**本地**（P7-3）。可见性判定与序列化在 `kb_detail_local.go`。
	mux.Handle("GET /v1/kb/{id}", authMW(kbRateMW(http.HandlerFunc(KnowledgeBaseDetailHandler()))))
	// 更新 / 删除走**本地**（P7-3）：归属校验、config JSONB 补丁、blob 清理在 `kb_write_local.go`。
	mux.Handle("PUT /v1/kb/{id}", authMW(kbRateMW(http.HandlerFunc(KnowledgeBaseUpdateHandler()))))
	mux.Handle("DELETE /v1/kb/{id}", authMW(kbRateMW(http.HandlerFunc(KnowledgeBaseDeleteHandler(fileStore)))))
	mux.Handle("POST /v1/kb/{id}/documents", authMW(kbRateMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pythonClient == nil {
			JSONWithCode(w, http.StatusServiceUnavailable, "engine_not_configured", nil,
				"python engine is not configured; document upload still requires the engine")
			return
		}
		claims := auth.GetClaims(r.Context())
		pythonClient.ForwardRequest(w, r, "/v1/kb/"+escSeg(r.PathValue("id"))+"/documents?user_id="+url.QueryEscape(claims.UserID)+"&tenant_id="+url.QueryEscape(tenantStr(claims.TenantID)))
	}))))
	mux.Handle("GET /v1/kb/{id}/documents", authMW(kbRateMW(http.HandlerFunc(KnowledgeDocumentsHandler()))))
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
			JSONWithCode(w, http.StatusServiceUnavailable, "engine_not_configured", nil,
				"python engine is not configured; document upload still requires the engine")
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

// proxyFailureStatus 把代理失败映射成"可判断的状态码"。
//
//	连接失败 / DNS / 超时 / 连接被拒 → 503 engine_unreachable
//	其余（协议层、序列化等）        → 500 internal error
//
// 依据：前一类是**运行环境没准备好**，重试与提示文案都不同；
// 混成 500 会让"引擎没起"看起来像网关崩了。
func proxyFailureStatus(err error) (int, string) {
	if err == nil {
		return http.StatusInternalServerError, "internal_error"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		// net/http 把连接类错误都包在 *url.Error 里。
		return http.StatusServiceUnavailable, "engine_unreachable"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return http.StatusServiceUnavailable, "engine_unreachable"
		}
		return http.StatusServiceUnavailable, "engine_unreachable"
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.DeadlineExceeded) {
		return http.StatusServiceUnavailable, "engine_unreachable"
	}
	return http.StatusInternalServerError, "internal_error"
}
