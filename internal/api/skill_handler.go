package api

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

type SkillHandler struct {
	python *engine.UpstreamClient
	// local 是桌面版的本地数据面。python 为 nil 时（桌面版恒为 nil）
	// 所有 `/v1/skills*` 路由走它，不再返回 `python engine not available`。
	local *skillToolStore
}

// NewSkillHandler 构造技能路由。
//
// 桌面版没有 python 引擎（`upstreamClient` 恒为 nil），此时列表/安装/
// 启停/删除/运行全部由 `internal/skill` 的本地数据面承担；只有真的接了
// 引擎（老部署）才继续转发。可选参数 dataRoot 覆盖技能根（测试用）。
func NewSkillHandler(python *engine.UpstreamClient, dataRoot ...string) *SkillHandler {
	handler := &SkillHandler{python: python}
	if python == nil {
		store := localSkillStore()
		if len(dataRoot) > 0 && strings.TrimSpace(dataRoot[0]) != "" {
			store = &skillToolStore{shared: dataRoot[0]}
		}
		handler.local = store
	}
	return handler
}

// pick 在「本地数据面」与「引擎代理」之间二选一。
//
// 本地数据面没构造出来（理论上不会发生：python 为 nil 时构造函数一定建）
// 时回结构化 500，而不是让 handler 在请求里 panic。
func (h *SkillHandler) pick(local, proxy http.HandlerFunc) http.HandlerFunc {
	if h.python != nil {
		return proxy
	}
	if h.local == nil {
		return func(w http.ResponseWriter, _ *http.Request) {
			InternalError(w, "skill store unavailable")
		}
	}
	return local
}

var validSkillName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

func (h *SkillHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW, sanitizeMW routeMiddleware) {
	mux.Handle("GET /v1/skills", authMW(rlMW(h.pick(h.localList, h.proxy))))
	mux.Handle("GET /v1/skills/", authMW(rlMW(h.pick(h.localGet, h.proxy))))
	mux.Handle("POST /v1/skills/install", authMW(rlMW(sanitizeMW(h.pick(h.localInstall, h.proxy)))))
	mux.Handle("POST /v1/skills/generate", authMW(rlMW(sanitizeMW(h.pick(h.localGenerate, h.proxy)))))
	mux.Handle("DELETE /v1/skills/{name}", authMW(rlMW(h.pick(h.localDelete, h.proxyDelete))))
	mux.Handle("GET /v1/skills/discover", authMW(rlMW(h.pick(h.localDiscover, h.proxy))))
	mux.Handle("PUT /v1/skills/{name}", authMW(rlMW(sanitizeMW(h.pick(h.localUpdate, h.proxy)))))
	mux.Handle("POST /v1/skills/{name}/run", authMW(rlMW(sanitizeMW(h.pick(h.localRun, h.proxy)))))
	mux.Handle("POST /v1/skills/{name}/register", authMW(rlMW(h.pick(h.localRegister, h.register))))
	mux.Handle("POST /v1/skills/{name}/upgrade", authMW(rlMW(sanitizeMW(h.pick(h.localUpgrade, h.upgrade)))))
	mux.Handle("PATCH /v1/skills/{name}/meta", authMW(rlMW(h.pick(h.localPatchMeta, h.patchMeta))))
}

func (h *SkillHandler) patchMeta(w http.ResponseWriter, r *http.Request) {
	if !h.prepare(w, r, "meta") {
		return
	}
	body := map[string]interface{}{}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	h.forwardIdentity(w, r, "/v1/skills/"+r.PathValue("name")+"/meta", body, http.MethodPatch)
}

func (h *SkillHandler) prepare(w http.ResponseWriter, r *http.Request, _ string) bool {
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return false
	}
	if !validSkillName.MatchString(name) {
		BadRequest(w, "invalid skill name")
		return false
	}
	if h.python == nil {
		InternalError(w, "python engine not available")
		return false
	}
	return true
}

func (h *SkillHandler) forwardIdentity(
	w http.ResponseWriter, r *http.Request, target string, body map[string]interface{}, method string,
) {
	if claims := auth.GetClaims(r.Context()); claims != nil {
		target += "?" + identityQuery(claims)
	}
	var result map[string]interface{}
	var err error
	if method == http.MethodPatch {
		err = h.python.PatchJSON(r.Context(), target, body, &result)
	} else {
		err = h.python.PostJSON(r.Context(), target, body, &result)
	}
	if err != nil {
		writeSkillEngineError(w, "skill meta", err)
		return
	}
	OK(w, result)
}

func writeSkillEngineError(w http.ResponseWriter, prefix string, err error) {
	var up *upstreamError
	if errors.As(classifyUpstream(prefix, err), &up) {
		JSON(w, up.status, APIResponse{Success: false, Error: up.detail})
		return
	}
	logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
}

func (h *SkillHandler) upgrade(w http.ResponseWriter, r *http.Request) {
	if !h.prepare(w, r, "upgrade") {
		return
	}
	body := map[string]interface{}{}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	h.forwardIdentity(w, r, "/v1/skills/"+r.PathValue("name")+"/upgrade", body, http.MethodPost)
}

func (h *SkillHandler) register(w http.ResponseWriter, r *http.Request) {
	if h.python == nil {
		InternalError(w, "python engine not available")
		return
	}
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return
	}
	if !validSkillName.MatchString(name) {
		BadRequest(w, "invalid skill name")
		return
	}
	claims := auth.GetClaims(r.Context())
	target := "/v1/skills/" + name + "/register"
	if claims != nil {
		target += "?user_id=" + url.QueryEscape(claims.UserID) + "&tenant_id=" + url.QueryEscape(tenantStr(claims.TenantID))
	}
	var body map[string]interface{}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	} else {
		body = map[string]interface{}{}
	}
	var result map[string]interface{}
	if err := h.python.PostJSON(r.Context(), target, body, &result); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
		return
	}
	OK(w, result)
}

func identityParams(r *http.Request) url.Values {
	q := url.Values{}
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		return q
	}
	if claims.UserID != "" {
		q.Set("user_id", claims.UserID)
	}
	if tid := ResolveTenantID(r); tid != 0 {
		q.Set("tenant_id", tenantStr(tid))
	}
	return q
}

func forwardedQuery(r *http.Request) url.Values {
	q := r.URL.Query()
	for k, vs := range identityParams(r) {
		q.Del(k)
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	return q
}

func withQuery(path, query string) string {
	if query == "" {
		return path
	}
	if strings.Contains(path, "?") {
		return path + "&" + query
	}
	return path + "?" + query
}

func (h *SkillHandler) proxy(w http.ResponseWriter, r *http.Request) {
	if h.python == nil {
		InternalError(w, "python engine not available")
		return
	}

	var result map[string]interface{}
	var err error

	switch r.Method {
	case "GET":
		basePath := strings.TrimSuffix(r.URL.Path, "/")
		path := withQuery(basePath, forwardedQuery(r).Encode())
		err = h.python.GetJSON(r.Context(), path, &result)
	case "POST", "PUT":
		var body map[string]interface{}
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
		if tid := ResolveTenantID(r); tid != 0 {
			body["tenant_id"] = tid
		}
		if uid := auth.GetClaims(r.Context()); uid != nil && uid.UserID != "" {
			body["user_id"] = uid.UserID
		}
		if r.Method == "PUT" {
			err = h.python.PutJSON(r.Context(), r.URL.Path, body, &result)
		} else {
			err = h.python.PostJSON(r.Context(), r.URL.Path, body, &result)
		}
	default:
		BadRequest(w, "unsupported method")
		return
	}

	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
		return
	}
	OK(w, result)
}

func (h *SkillHandler) proxyDelete(w http.ResponseWriter, r *http.Request) {
	if h.python == nil {
		InternalError(w, "python engine not available")
		return
	}

	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return
	}
	if !validSkillName.MatchString(name) {
		BadRequest(w, "invalid skill name")
		return
	}

	scope := r.URL.Query().Get("scope")
	if scope == "tenant" {
		claims := auth.GetClaims(r.Context())
		if !auth.HasPermission(claims, auth.PermMarketManage) {
			Forbidden(w, "insufficient permissions to delete tenant-shared skills")
			return
		}
	}

	params := identityParams(r)
	if scope != "" {
		params.Set("scope", scope)
	}

	var result map[string]interface{}
	if err := h.python.DeleteJSON(
		r.Context(), withQuery("/v1/skills/"+name, params.Encode()), &result,
	); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
		return
	}
	OK(w, result)
}
