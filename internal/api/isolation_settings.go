package api

// 工作区/网络/凭证隔离：
//
//   - 工作区：设备级两挡 none / shadow（影子按项目创建）；
//   - 网络：项目默认 + 会话覆盖，default / offline；
//   - 凭证：项目默认 + 会话覆盖，standard / isolated。
//
// 生效值由网关解析后写进 workbench_context，引擎不信任客户端自报。旧的
// /v1/system/isolation 四挡接口已移除；本文件是唯一设置入口。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/athenavi/chiron/internal/auth"
	"github.com/athenavi/chiron/internal/db"
	"github.com/athenavi/chiron/internal/engine"
	"github.com/athenavi/chiron/internal/settings"
)

const (
	WorkspaceModeNone   = "none"
	WorkspaceModeShadow = "shadow"

	NetworkPolicyDefault     = "default"
	NetworkPolicyOffline     = "offline"
	CredentialPolicyStandard = "standard"
	CredentialPolicyIsolated = "isolated"
	IsolationInherit         = "inherit"

	isolationSettingsCategory = "workspace_isolation"
)

// shadowPythonClient 供 @文件引用解析活动工作根（影子就绪时读影子）。
var shadowPythonClient *engine.PythonClient

func SetShadowPythonClient(client *engine.PythonClient) { shadowPythonClient = client }

type isolationConfig struct {
	WorkspaceMode    string `json:"workspace_mode"`
	NetworkPolicy    string `json:"network_policy"`
	CredentialPolicy string `json:"credential_policy"`
	// ShadowRoot 是管理员配置的影子根目录（D3）。空 = 引擎侧默认
	// （`CHIRON_SHADOW_ROOT` 或沙箱根）。它是**部署级**配置：换根后旧根下的影子会
	// 变成孤儿，所以引擎在 status 里回吐 volume 事实，UI 负责提示。
	ShadowRoot        string `json:"shadow_root"`
	SourceNetwork     string `json:"source_network"`
	SourceCredentials string `json:"source_credentials"`
	SourceWorkspace   string `json:"source_workspace"`
}

func defaultIsolation() isolationConfig {
	return isolationConfig{
		WorkspaceMode:     WorkspaceModeNone,
		NetworkPolicy:     NetworkPolicyDefault,
		CredentialPolicy:  CredentialPolicyStandard,
		SourceNetwork:     "global",
		SourceCredentials: "global",
		SourceWorkspace:   "global",
	}
}

func validWorkspaceMode(v string) bool {
	return v == WorkspaceModeNone || v == WorkspaceModeShadow
}
func validNetworkPolicy(v string) bool {
	return v == NetworkPolicyDefault || v == NetworkPolicyOffline
}
func validCredentialPolicy(v string) bool {
	return v == CredentialPolicyStandard || v == CredentialPolicyIsolated
}

func parseWorkspaceMode(v string, fallback string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	if validWorkspaceMode(v) {
		return v
	}
	return fallback
}
func parseNetworkPolicy(v string, fallback string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	if validNetworkPolicy(v) {
		return v
	}
	return fallback
}
func parseCredentialPolicy(v string, fallback string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	if validCredentialPolicy(v) {
		return v
	}
	return fallback
}

func loadGlobalIsolation(ctx context.Context) isolationConfig {
	cfg := defaultIsolation()
	if db.GlobalDBManager == nil {
		return cfg
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT key, COALESCE(value #>> '{}', '') AS raw
		   FROM system_settings WHERE category = $1`, isolationSettingsCategory)
	if err != nil {
		return cfg
	}
	for _, row := range rows {
		key := stringOf(row["key"])
		raw := strings.TrimSpace(stringOf(row["raw"]))
		switch key {
		case "workspace_mode":
			cfg.WorkspaceMode = parseWorkspaceMode(raw, cfg.WorkspaceMode)
		case "shadow_root":
			cfg.ShadowRoot = strings.TrimSpace(raw)
		case "network_policy":
			cfg.NetworkPolicy = parseNetworkPolicy(raw, cfg.NetworkPolicy)
		case "credential_policy":
			cfg.CredentialPolicy = parseCredentialPolicy(raw, cfg.CredentialPolicy)
		}
	}
	return cfg
}

type projectIsolationRow struct {
	network    string
	credential string
}

func loadProjectIsolation(ctx context.Context, tenantID int16, userID, projectID string) projectIsolationRow {
	out := projectIsolationRow{network: IsolationInherit, credential: IsolationInherit}
	if db.GlobalDBManager == nil || projectID == "" {
		return out
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(network_policy,'inherit') AS network_policy,
		        COALESCE(credential_policy,'inherit') AS credential_policy
		   FROM session_map_workspaces
		  WHERE id = $1 AND tenant_id = $2 AND COALESCE(user_id,'') = $3`,
		projectID, tenantID, userID)
	if err != nil || row == nil {
		return out
	}
	out.network = strings.TrimSpace(strings.ToLower(stringOf(row["network_policy"])))
	out.credential = strings.TrimSpace(strings.ToLower(stringOf(row["credential_policy"])))
	return out
}

type sessionIsolationRow struct {
	network    string
	credential string
}

func loadSessionIsolation(ctx context.Context, tenantID int16, userID, sessionID string) sessionIsolationRow {
	out := sessionIsolationRow{}
	if db.GlobalDBManager == nil || sessionID == "" {
		return out
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(network_policy,'') AS network_policy,
		        COALESCE(credential_policy,'') AS credential_policy
		   FROM sessions
		  WHERE id = $1 AND tenant_id = $2 AND COALESCE(user_id,'') = $3`,
		sessionID, tenantID, userID)
	if err != nil || row == nil {
		return out
	}
	out.network = strings.TrimSpace(strings.ToLower(stringOf(row["network_policy"])))
	out.credential = strings.TrimSpace(strings.ToLower(stringOf(row["credential_policy"])))
	return out
}

// effectiveIsolation 解析 session > project > global，并在 isolated 缺少影子时降级。
func effectiveIsolation(ctx context.Context, claims *auth.Claims, projectID, sessionID string) isolationConfig {
	cfg := loadGlobalIsolation(ctx)
	if claims == nil {
		return cfg
	}
	project := loadProjectIsolation(ctx, smTenantID(claims), claims.UserID, projectID)
	if project.network != "" && project.network != IsolationInherit {
		if validNetworkPolicy(project.network) {
			cfg.NetworkPolicy = project.network
			cfg.SourceNetwork = "project"
		}
	}
	if project.credential != "" && project.credential != IsolationInherit {
		if validCredentialPolicy(project.credential) {
			cfg.CredentialPolicy = project.credential
			cfg.SourceCredentials = "project"
		}
	}
	session := loadSessionIsolation(ctx, smTenantID(claims), claims.UserID, sessionID)
	if validNetworkPolicy(session.network) {
		cfg.NetworkPolicy = session.network
		cfg.SourceNetwork = "session"
	}
	if validCredentialPolicy(session.credential) {
		cfg.CredentialPolicy = session.credential
		cfg.SourceCredentials = "session"
	}
	// 项目密钥脱敏依赖影子：没有影子时不能给“isolated”这个假承诺。
	if cfg.CredentialPolicy == CredentialPolicyIsolated && cfg.WorkspaceMode != WorkspaceModeShadow {
		cfg.CredentialPolicy = CredentialPolicyStandard
		cfg.SourceCredentials = "downgraded:shadow_required"
	}
	return cfg
}

func isolationContext(cfg isolationConfig) map[string]interface{} {
	return map[string]interface{}{
		"network":            cfg.NetworkPolicy,
		"credentials":        cfg.CredentialPolicy,
		"source_network":     cfg.SourceNetwork,
		"source_credentials": cfg.SourceCredentials,
	}
}

// ── handler ──────────────────────────────────────────────────────────

type IsolationHandler struct {
	python *engine.PythonClient
	store  *settings.Store
}

func NewIsolationHandler(python *engine.PythonClient, store *settings.Store) *IsolationHandler {
	return &IsolationHandler{python: python, store: store}
}

func (h *IsolationHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/system/workspace-isolation", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(h.GetGlobal)))))
	mux.Handle("PUT /v1/system/workspace-isolation", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.PutGlobal)))))

	mux.Handle("GET /v1/session-map/projects/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.GetProject))))
	mux.Handle("PUT /v1/session-map/projects/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.PutProject))))
	mux.Handle("GET /v1/sessions/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.GetSession))))
	mux.Handle("PUT /v1/sessions/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.PutSession))))

	mux.Handle("GET /v1/session-map/projects/{id}/shadow", authMW(rlMW(http.HandlerFunc(h.ShadowStatus))))
	mux.Handle("GET /v1/session-map/projects/{id}/shadow/diff", authMW(rlMW(http.HandlerFunc(h.ShadowDiff))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/apply", authMW(rlMW(http.HandlerFunc(h.ShadowApply))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/discard", authMW(rlMW(http.HandlerFunc(h.ShadowDiscard))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/rebuild", authMW(rlMW(http.HandlerFunc(h.ShadowRebuild))))
	// B3：影子内提交的导出（apply 已导出 patch）与可选迁移。
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/migrate", authMW(rlMW(http.HandlerFunc(h.ShadowMigrate))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/migrate/abort", authMW(rlMW(http.HandlerFunc(h.ShadowMigrateAbort))))
	// 懒拷贝影子的出口：物化全部文件后 shell/git 恢复可用。
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/materialize", authMW(rlMW(http.HandlerFunc(h.ShadowMaterialize))))
	// D3：管理员配置影子根。校验与"卷能力探测"都由引擎回答（只有它看得见真实文件系统）。
	mux.Handle("POST /v1/system/workspace-isolation/shadow-config", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.ShadowConfigCheck)))))
	// 影子管理（设置页）：列出所有影子 / 手动 GC。配额与 TTL 是"事后清理"，
	// 用户还需要"事前看得见"——哪个项目占了多少、多久没动、有没有待应用改动。
	mux.Handle("GET /v1/system/workspace-isolation/shadows", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(h.ShadowList)))))
	mux.Handle("POST /v1/system/workspace-isolation/shadows/sweep", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.ShadowSweep)))))
}

func (h *IsolationHandler) GetGlobal(w http.ResponseWriter, r *http.Request) {
	cfg := loadGlobalIsolation(r.Context())
	OK(w, map[string]interface{}{
		"workspace_mode":    cfg.WorkspaceMode,
		"network_policy":    cfg.NetworkPolicy,
		"credential_policy": cfg.CredentialPolicy,
		"shadow_root":       cfg.ShadowRoot,
	})
}

func (h *IsolationHandler) PutGlobal(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, "settings_unavailable", nil, "settings store unavailable")
		return
	}
	var body struct {
		WorkspaceMode    *string `json:"workspace_mode"`
		NetworkPolicy    *string `json:"network_policy"`
		CredentialPolicy *string `json:"credential_policy"`
		ShadowRoot       *string `json:"shadow_root"`
		Reason           string  `json:"reason"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid body")
		return
	}
	cfg := loadGlobalIsolation(r.Context())
	// 记下改动前的影子根：换根后旧目录里的影子不会被迁移（也不会自动删除），
	// 前端要能提示"去手动清理 X"，否则那些副本会静默占着磁盘。
	previousShadowRoot := cfg.ShadowRoot
	if body.WorkspaceMode != nil {
		value := strings.TrimSpace(strings.ToLower(*body.WorkspaceMode))
		if !validWorkspaceMode(value) {
			BadRequest(w, "invalid workspace_mode")
			return
		}
		cfg.WorkspaceMode = value
	}
	if body.NetworkPolicy != nil {
		value := strings.TrimSpace(strings.ToLower(*body.NetworkPolicy))
		if !validNetworkPolicy(value) {
			BadRequest(w, "invalid network_policy")
			return
		}
		cfg.NetworkPolicy = value
	}
	if body.CredentialPolicy != nil {
		value := strings.TrimSpace(strings.ToLower(*body.CredentialPolicy))
		if !validCredentialPolicy(value) {
			BadRequest(w, "invalid credential_policy")
			return
		}
		if value == CredentialPolicyIsolated && cfg.WorkspaceMode != WorkspaceModeShadow {
			BadRequest(w, "credential_policy=isolated requires workspace_mode=shadow")
			return
		}
		cfg.CredentialPolicy = value
	}
	if body.ShadowRoot != nil {
		value := strings.TrimSpace(*body.ShadowRoot)
		// 只做"显然是配置错误"的拦截：绝对路径、非空即必须绝对、不能是驱动器根。
		// 深度校验（可写、剩余空间、卷能力）交给引擎的 `/shadow/config` —— 那里才看得见
		// 真实文件系统与卷信息，网关侧重复实现只会漂移。
		if value != "" {
			if !filepath.IsAbs(value) {
				BadRequest(w, "shadow_root must be an absolute path")
				return
			}
			if filepath.Clean(value) == filepath.VolumeName(value)+string(os.PathSeparator) {
				BadRequest(w, "shadow_root must not be a drive root")
				return
			}
		}
		cfg.ShadowRoot = filepath.Clean(value)
		if value == "" {
			cfg.ShadowRoot = ""
		}
	}
	claims := auth.GetClaims(r.Context())
	userID := ""
	if claims != nil {
		userID = claims.UserID
	}
	if err := h.store.SaveConfig(r.Context(), isolationSettingsCategory, map[string]interface{}{
		"workspace_mode":    cfg.WorkspaceMode,
		"network_policy":    cfg.NetworkPolicy,
		"credential_policy": cfg.CredentialPolicy,
		"shadow_root":       cfg.ShadowRoot,
	}, userID); err != nil {
		InternalError(w, "save isolation settings failed")
		return
	}
	tenant := int16(DefaultTenantID)
	if claims != nil {
		tenant = smTenantID(claims)
	}
	db.AuditLog(r.Context(), userID, tenant, "isolation.settings", "/v1/system/workspace-isolation",
		fmt.Sprintf("workspace=%s network=%s credentials=%s shadow_root=%s",
			cfg.WorkspaceMode, cfg.NetworkPolicy, cfg.CredentialPolicy, cfg.ShadowRoot), "", nil)
	OK(w, map[string]interface{}{
		"workspace_mode":    cfg.WorkspaceMode,
		"network_policy":    cfg.NetworkPolicy,
		"credential_policy": cfg.CredentialPolicy,
		"shadow_root":       cfg.ShadowRoot,
		// 非空 ⇒ 换根后旧目录里还留着影子副本（不会迁移、也不会自动删），UI 负责提示。
		"previous_shadow_root": orphanRoot(previousShadowRoot, cfg.ShadowRoot),
	})
}

// orphanRoot 返回"换根后被留在旧目录"的根；没换根则为空。
func orphanRoot(previous, current string) string {
	previous = strings.TrimSpace(previous)
	current = strings.TrimSpace(current)
	if previous == "" || previous == current {
		return ""
	}
	return previous
}

func (h *IsolationHandler) GetProject(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" || !smOwnsWorkspace(r, wsID, claims) {
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil, "project not found")
		return
	}
	loc, why := projectLocatorOf(r, wsID, claims)
	if why != nil {
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil, why.Error())
		return
	}
	project := loadProjectIsolation(r.Context(), smTenantID(claims), claims.UserID, loc.ID)
	effective := effectiveIsolation(r.Context(), claims, loc.ID, "")
	OK(w, map[string]interface{}{
		"project_id":        loc.ID,
		"network_policy":    project.network,
		"credential_policy": project.credential,
		"effective":         effective,
	})
}

func (h *IsolationHandler) PutProject(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" || !smOwnsWorkspace(r, wsID, claims) {
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil, "project not found")
		return
	}
	var body struct {
		NetworkPolicy    *string `json:"network_policy"`
		CredentialPolicy *string `json:"credential_policy"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid body")
		return
	}
	network := IsolationInherit
	credential := IsolationInherit
	if body.NetworkPolicy != nil {
		network = strings.TrimSpace(strings.ToLower(*body.NetworkPolicy))
		if network != IsolationInherit && !validNetworkPolicy(network) {
			BadRequest(w, "invalid network_policy")
			return
		}
	}
	if body.CredentialPolicy != nil {
		credential = strings.TrimSpace(strings.ToLower(*body.CredentialPolicy))
		if credential != IsolationInherit && !validCredentialPolicy(credential) {
			BadRequest(w, "invalid credential_policy")
			return
		}
	}
	if db.GlobalDBManager == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, "db_unavailable", nil, "database unavailable")
		return
	}
	_, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE session_map_workspaces
		    SET network_policy = $1, credential_policy = $2, updated_at = NOW()
		  WHERE id = $3 AND tenant_id = $4 AND COALESCE(user_id,'') = $5`,
		network, credential, wsID, smTenantID(claims), claims.UserID)
	if err != nil {
		InternalError(w, "save project isolation failed")
		return
	}
	db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "isolation.project", wsID,
		fmt.Sprintf("network=%s credentials=%s", network, credential), "", nil)
	h.GetProject(w, r)
}

func (h *IsolationHandler) requireSession(r *http.Request, w http.ResponseWriter) (string, *auth.Claims, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return "", nil, false
	}
	sid := strings.TrimSpace(r.PathValue("id"))
	if sid == "" {
		BadRequest(w, "session id is required")
		return "", nil, false
	}
	if db.GlobalDBManager == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, "db_unavailable", nil, "database unavailable")
		return "", nil, false
	}
	row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT id FROM sessions WHERE id=$1 AND tenant_id=$2 AND COALESCE(user_id,'')=$3`,
		sid, smTenantID(claims), claims.UserID)
	if err != nil || row == nil {
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil, "session not found")
		return "", nil, false
	}
	return sid, claims, true
}

func (h *IsolationHandler) GetSession(w http.ResponseWriter, r *http.Request) {
	sid, claims, ok := h.requireSession(r, w)
	if !ok {
		return
	}
	session := loadSessionIsolation(r.Context(), smTenantID(claims), claims.UserID, sid)
	loc, _ := projectLocatorForSession(r.Context(), sid)
	effective := effectiveIsolation(r.Context(), claims, loc.ID, sid)
	OK(w, map[string]interface{}{
		"session_id":        sid,
		"network_policy":    isolationNullIfEmpty(session.network),
		"credential_policy": isolationNullIfEmpty(session.credential),
		"effective":         effective,
	})
}

func isolationNullIfEmpty(v string) interface{} {
	if v == "" {
		return nil
	}
	return v
}

// readOptionalPolicy 解析可清空的枚举字段。
// 返回 (是否出现, nil=继承/字符串值, 错误)。null、”、'inherit' 都表示清回继承。
func readOptionalPolicy(body map[string]json.RawMessage, key string, valid func(string) bool) (bool, interface{}, error) {
	raw, ok := body[key]
	if !ok {
		return false, nil, nil
	}
	if string(raw) == "null" {
		return true, nil, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return true, nil, errors.New("invalid " + key)
	}
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" || value == IsolationInherit {
		return true, nil, nil
	}
	if !valid(value) {
		return true, nil, errors.New("invalid " + key)
	}
	return true, value, nil
}

func (h *IsolationHandler) PutSession(w http.ResponseWriter, r *http.Request) {
	sid, claims, ok := h.requireSession(r, w)
	if !ok {
		return
	}
	// 必须区分“字段没传”（保持现状）与“显式传 null/空串”（清回继承项目）。
	// 用 *string 解码做不到：JSON null 与缺省都是 nil。
	var body map[string]json.RawMessage
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid body")
		return
	}
	networkSet, network, err := readOptionalPolicy(body, "network_policy", validNetworkPolicy)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	credentialSet, credential, err := readOptionalPolicy(body, "credential_policy", validCredentialPolicy)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	_, err = db.GlobalDBManager.Exec(r.Context(),
		`UPDATE sessions
		    SET network_policy = CASE WHEN $1 THEN $2::varchar ELSE network_policy END,
		        credential_policy = CASE WHEN $3 THEN $4::varchar ELSE credential_policy END,
		        updated_at = NOW()
		  WHERE id = $5 AND tenant_id = $6 AND COALESCE(user_id,'') = $7`,
		networkSet, network, credentialSet, credential, sid, smTenantID(claims), claims.UserID)
	if err != nil {
		InternalError(w, "save session isolation failed")
		return
	}
	db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "isolation.session", sid,
		fmt.Sprintf("network_set=%t network=%v credentials_set=%t credentials=%v",
			networkSet, network, credentialSet, credential), "", nil)
	h.GetSession(w, r)
}

// ── shadow proxy ─────────────────────────────────────────────────────

func (h *IsolationHandler) shadowProject(w http.ResponseWriter, r *http.Request) (projectLocator, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return projectLocator{}, false
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" || !smOwnsWorkspace(r, wsID, claims) {
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil, "project not found")
		return projectLocator{}, false
	}
	loc, why := projectLocatorOf(r, wsID, claims)
	if why != nil {
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil, why.Error())
		return projectLocator{}, false
	}
	if loc.Provider == smProviderClient {
		JSONWithCode(w, http.StatusBadRequest, "shadow_unsupported", nil, "shadow mode is not available for device projects")
		return projectLocator{}, false
	}
	return loc, true
}

// shadowRootForRequest 取管理员配置的影子根（部署级，不随项目/会话变化）。
//
// 为什么不放进 `effectiveIsolation`：影子根是**部署位置**，不是"这个项目要不要隔离"。
// 混进 effective 会让"项目覆盖会话覆盖全局"那套解析规则套到一个路径上，语义容易跑偏。
func shadowRootForRequest(ctx context.Context) string {
	return loadGlobalIsolation(ctx).ShadowRoot
}

func (h *IsolationHandler) shadowCall(w http.ResponseWriter, r *http.Request, path string, body map[string]interface{}, out *map[string]interface{}) bool {
	if h.python == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, "engine_unavailable", nil, "python engine unavailable")
		return false
	}
	if err := h.python.PostJSON(r.Context(), path, body, out); err != nil {
		InternalError(w, "shadow operation failed: "+err.Error())
		return false
	}
	return true
}

func (h *IsolationHandler) ShadowStatus(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	claims := auth.GetClaims(r.Context())
	iso := effectiveIsolation(r.Context(), claims, loc.ID, "")
	body := map[string]interface{}{"root": loc.RootPath, "project_id": loc.ID, "shadow_root": iso.ShadowRoot}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/status", body, &out) {
		return
	}
	out["workspace_mode"] = iso.WorkspaceMode
	out["network_policy"] = iso.NetworkPolicy
	// 影子 meta 里的凭证策略是创建时的事实；不要用“当前项目默认”覆盖它 ——
	// 否则用户看到 standard、实际 apply 仍按创建时的 isolated 跳过密钥。
	if _, exists := out["credential_policy"]; !exists {
		out["credential_policy"] = iso.CredentialPolicy
	}
	OK(w, out)
}

func (h *IsolationHandler) ShadowDiff(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	body := map[string]interface{}{
		"root":       loc.RootPath,
		"project_id": loc.ID,
		"path":       strings.TrimSpace(r.URL.Query().Get("path")),
	}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/diff", body, &out) {
		return
	}
	OK(w, out)
}

func lenStringSlice(value interface{}) int {
	switch items := value.(type) {
	case []interface{}:
		return len(items)
	case []string:
		return len(items)
	default:
		return 0
	}
}

func auditShadow(r *http.Request, action, projectID, detail string) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		return
	}
	db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), action, projectID, detail, "", nil)
}

func (h *IsolationHandler) ShadowApply(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	var body struct {
		AllowDelete bool     `json:"allow_delete"`
		Paths       []string `json:"paths"`
		// Force：用户显式接受"真实仓库的分支/HEAD 已与影子基线不一致"。
		// 引擎默认在漂移时中止 apply（逐文件 hash 看不出来的漂移），这里是唯一的放行口。
		Force bool `json:"force"`
		// SkipCheckpoint：还原点建不出来时仍要写入。默认 false —— apply 是写真实项目的
		// 动作，没有还原点就没有回滚路径，所以引擎会 fail-closed。
		SkipCheckpoint bool `json:"skip_checkpoint"`
	}
	_ = DecodeJSON(w, r, &body)
	claims := auth.GetClaims(r.Context())
	iso := effectiveIsolation(r.Context(), claims, loc.ID, "")
	payload := map[string]interface{}{
		"root":              loc.RootPath,
		"project_id":        loc.ID,
		"credential_policy": iso.CredentialPolicy,
		"shadow_root":       shadowRootForRequest(r.Context()),
		"allow_delete":      body.AllowDelete,
		"paths":             body.Paths,
		"force":             body.Force,
		"skip_checkpoint":   body.SkipCheckpoint,
	}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/apply", payload, &out) {
		return
	}
	if body.Force {
		auditShadow(r, "isolation.shadow.apply", loc.ID, "force=true")
	}
	if body.SkipCheckpoint {
		// 无还原点的写入必须留痕：出事后要能回答"谁在什么时候关掉了保护"。
		auditShadow(r, "isolation.shadow.apply", loc.ID, "skip_checkpoint=true")
	}
	auditShadow(r, "isolation.shadow.apply", loc.ID,
		fmt.Sprintf("ok=%v applied=%d conflicts=%d", out["ok"], lenStringSlice(out["applied"]), lenStringSlice(out["conflicts"])))
	OK(w, out)
}

// ShadowMaterialize 把懒拷贝影子物化全部（模式转 full），之后 shell 恢复可用。
func (h *IsolationHandler) ShadowMaterialize(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	payload := map[string]interface{}{
		"root":        loc.RootPath,
		"project_id":  loc.ID,
		"shadow_root": shadowRootForRequest(r.Context()),
	}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/materialize", payload, &out) {
		return
	}
	auditShadow(r, "isolation.shadow.materialize", loc.ID,
		fmt.Sprintf("ok=%v files=%v", out["ok"], out["materialized"]))
	OK(w, out)
}

func (h *IsolationHandler) ShadowDiscard(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	payload := map[string]interface{}{"root": loc.RootPath, "project_id": loc.ID, "shadow_root": shadowRootForRequest(r.Context())}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/discard", payload, &out) {
		return
	}
	auditShadow(r, "isolation.shadow.discard", loc.ID, fmt.Sprintf("ok=%v", out["ok"]))
	OK(w, out)
}

func (h *IsolationHandler) ShadowRebuild(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	claims := auth.GetClaims(r.Context())
	iso := effectiveIsolation(r.Context(), claims, loc.ID, "")
	payload := map[string]interface{}{
		"root":              loc.RootPath,
		"project_id":        loc.ID,
		"credential_policy": iso.CredentialPolicy,
		"shadow_root":       shadowRootForRequest(r.Context()),
	}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/rebuild", payload, &out) {
		return
	}
	auditShadow(r, "isolation.shadow.rebuild", loc.ID, fmt.Sprintf("ok=%v", out["ok"]))
	OK(w, out)
}

// ShadowMigrate 把影子里未迁移的提交搬到真实仓库当前分支（可选动作）。
//
// 默认路径是"apply 已导出 patch、用户自行 git am"，这里是用户显式要求迁移的入口 ——
// 它会移动 HEAD，因此单独审计、单独权限（与 apply 同档）。
func (h *IsolationHandler) ShadowMigrate(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	var body struct {
		Force bool `json:"force"`
	}
	_ = DecodeJSON(w, r, &body)
	payload := map[string]interface{}{
		"root":        loc.RootPath,
		"project_id":  loc.ID,
		"shadow_root": shadowRootForRequest(r.Context()),
		"force":       body.Force,
	}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/migrate", payload, &out) {
		return
	}
	auditShadow(r, "isolation.shadow.migrate", loc.ID,
		fmt.Sprintf("ok=%v commits=%v error=%v", out["ok"], out["commits"], out["error"]))
	OK(w, out)
}

func (h *IsolationHandler) ShadowMigrateAbort(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	payload := map[string]interface{}{"root": loc.RootPath, "project_id": loc.ID, "shadow_root": shadowRootForRequest(r.Context())}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/migrate/abort", payload, &out) {
		return
	}
	auditShadow(r, "isolation.shadow.migrate_abort", loc.ID, fmt.Sprintf("ok=%v", out["ok"]))
	OK(w, out)
}

// ShadowConfigCheck 在保存前校验管理员配置的影子根，并回吐卷能力事实。
//
// 为什么不让网关自己判断：卷类型（ReFS/CoW 能力）、剩余空间、是否可写，只有引擎侧
// 看得见真实文件系统；网关重复实现一套只会与引擎漂移。这里只做转发与错误整形。
func (h *IsolationHandler) ShadowConfigCheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ShadowRoot string `json:"shadow_root"`
		Root       string `json:"root"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid body")
		return
	}
	payload := map[string]interface{}{
		"shadow_root": strings.TrimSpace(body.ShadowRoot),
		"root":        strings.TrimSpace(body.Root),
	}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/config", payload, &out) {
		return
	}
	OK(w, out)
}

// ShadowList 列出当前影子根下的所有影子（设置页「影子管理」）。
func (h *IsolationHandler) ShadowList(w http.ResponseWriter, r *http.Request) {
	payload := map[string]interface{}{"shadow_root": shadowRootForRequest(r.Context())}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/list", payload, &out) {
		return
	}
	OK(w, out)
}

// ShadowSweep 手动触发影子 GC（TTL 过期且无待应用改动的才删）。
func (h *IsolationHandler) ShadowSweep(w http.ResponseWriter, r *http.Request) {
	payload := map[string]interface{}{"shadow_root": shadowRootForRequest(r.Context())}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/sweep", payload, &out) {
		return
	}
	claims := auth.GetClaims(r.Context())
	userID := ""
	if claims != nil {
		userID = claims.UserID
	}
	db.AuditLog(r.Context(), userID, smTenantID(claims), "isolation.shadow.sweep",
		"/v1/system/workspace-isolation/shadows/sweep",
		fmt.Sprintf("removed=%d freed=%v", lenStringSlice(out["removed"]), out["freed_bytes"]), "", nil)
	OK(w, out)
}

// activeShadowRoot 供 @文件引用使用：影子就绪时返回影子 worktree，否则真实根。
func activeShadowRoot(ctx context.Context, python *engine.PythonClient, projectID, root string) (string, error) {
	if python == nil || projectID == "" || root == "" {
		return root, nil
	}
	global := loadGlobalIsolation(ctx)
	if global.WorkspaceMode != WorkspaceModeShadow {
		return root, nil
	}
	body := map[string]interface{}{
		"root":           root,
		"project_id":     projectID,
		"workspace_mode": WorkspaceModeShadow,
		"shadow_root":    shadowRootForRequest(ctx),
	}
	var out map[string]interface{}
	if err := python.PostJSON(ctx, "/v1/internal/shadow/active-root", body, &out); err != nil {
		return root, err
	}
	if value := strings.TrimSpace(stringOf(out["root"])); value != "" {
		return value, nil
	}
	return root, errors.New("shadow active root empty")
}
