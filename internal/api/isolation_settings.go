package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/isolation"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

const (
	WorkspaceModeNone   = "none"
	WorkspaceModeShadow = "shadow"

	NetworkPolicyDefault     = "default"
	NetworkPolicyOffline     = "offline"
	CredentialPolicyStandard = "standard"
	CredentialPolicyIsolated = "isolated"
	GitNetworkAllow          = "allow"
	GitNetworkDeny           = "deny"
	IsolationInherit         = "inherit"

	isolationSettingsCategory = "workspace_isolation"
)

var shadowPythonClient *engine.PythonClient

func SetShadowPythonClient(client *engine.PythonClient) { shadowPythonClient = client }

type isolationConfig struct {
	WorkspaceMode     string `json:"workspace_mode"`
	NetworkPolicy     string `json:"network_policy"`
	CredentialPolicy  string `json:"credential_policy"`
	GitNetwork        string `json:"git_network"`
	ShadowRoot        string `json:"shadow_root"`
	SourceNetwork     string `json:"source_network"`
	SourceCredentials string `json:"source_credentials"`
	SourceGitNetwork  string `json:"source_git_network"`
	SourceWorkspace   string `json:"source_workspace"`
}

func defaultIsolation() isolationConfig {
	return isolationConfig{
		WorkspaceMode:     WorkspaceModeNone,
		NetworkPolicy:     NetworkPolicyDefault,
		CredentialPolicy:  CredentialPolicyStandard,
		GitNetwork:        GitNetworkAllow,
		SourceNetwork:     "global",
		SourceCredentials: "global",
		SourceGitNetwork:  "global",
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
func validGitNetwork(v string) bool {
	return v == GitNetworkAllow || v == GitNetworkDeny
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
func parseGitNetwork(v string, fallback string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	if validGitNetwork(v) {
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
		case "git_network_policy":
			cfg.GitNetwork = parseGitNetwork(raw, cfg.GitNetwork)
		case "credential_policy":
			cfg.CredentialPolicy = parseCredentialPolicy(raw, cfg.CredentialPolicy)
		}
	}
	return cfg
}

type projectIsolationRow struct {
	network    string
	credential string
	gitNetwork string
}

func loadProjectIsolation(ctx context.Context, tenantID int16, userID, projectID string) projectIsolationRow {
	out := projectIsolationRow{network: IsolationInherit, credential: IsolationInherit, gitNetwork: IsolationInherit}
	if db.GlobalDBManager == nil || projectID == "" {
		return out
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(network_policy,'inherit') AS network_policy,
		        COALESCE(credential_policy,'inherit') AS credential_policy,
		        COALESCE(git_network_policy,'inherit') AS git_network_policy
		   FROM session_map_workspaces
		  WHERE id = $1 AND tenant_id = $2 AND COALESCE(user_id,'') = $3`,
		projectID, tenantID, userID)
	if err != nil || row == nil {
		return out
	}
	out.network = strings.TrimSpace(strings.ToLower(stringOf(row["network_policy"])))
	out.credential = strings.TrimSpace(strings.ToLower(stringOf(row["credential_policy"])))
	out.gitNetwork = strings.TrimSpace(strings.ToLower(stringOf(row["git_network_policy"])))
	return out
}

type sessionIsolationRow struct {
	network    string
	credential string
	gitNetwork string
}

func loadSessionIsolation(ctx context.Context, tenantID int16, userID, sessionID string) sessionIsolationRow {
	out := sessionIsolationRow{}
	if db.GlobalDBManager == nil || sessionID == "" {
		return out
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(network_policy,'') AS network_policy,
		        COALESCE(credential_policy,'') AS credential_policy,
		        COALESCE(git_network_policy,'') AS git_network_policy
		   FROM sessions
		  WHERE id = $1 AND tenant_id = $2 AND COALESCE(user_id,'') = $3`,
		sessionID, tenantID, userID)
	if err != nil || row == nil {
		return out
	}
	out.network = strings.TrimSpace(strings.ToLower(stringOf(row["network_policy"])))
	out.credential = strings.TrimSpace(strings.ToLower(stringOf(row["credential_policy"])))
	out.gitNetwork = strings.TrimSpace(strings.ToLower(stringOf(row["git_network_policy"])))
	return out
}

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
	if project.gitNetwork != "" && project.gitNetwork != IsolationInherit {
		if validGitNetwork(project.gitNetwork) {
			cfg.GitNetwork = project.gitNetwork
			cfg.SourceGitNetwork = "project"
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
	if validGitNetwork(session.gitNetwork) {
		cfg.GitNetwork = session.gitNetwork
		cfg.SourceGitNetwork = "session"
	}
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
		"git_network":        cfg.GitNetwork,
		"source_network":     cfg.SourceNetwork,
		"source_credentials": cfg.SourceCredentials,
		"source_git_network": cfg.SourceGitNetwork,
	}
}

type IsolationHandler struct {
	python *engine.PythonClient
	store  *settings.Store

	egressMu    sync.Mutex
	egressCache egressCapability
	egressAt    time.Time
}

func NewIsolationHandler(python *engine.PythonClient, store *settings.Store) *IsolationHandler {
	return &IsolationHandler{python: python, store: store}
}

type egressCapability struct {
	Level              string `json:"level"`
	EffectiveIsolation string `json:"effective_isolation"`
	ContainerAvailable bool   `json:"container_available"`
	Reason             string `json:"reason"`
	Limitation         string `json:"limitation,omitempty"`
	Source             string `json:"source"`
	Cached             bool   `json:"cached"`
	Detail             string `json:"-"`
}

const (
	egressCapabilityTTL     = 30 * time.Second
	egressCapabilityTimeout = 3 * time.Second
)

func egressPolicyActive(networkPolicy string) bool {
	return networkPolicy == NetworkPolicyOffline
}

// egressState 返回当前的出站能力判定。
//
// **Go 原生**——不再走 `pythonClient.GetJSON("/v1/system/egress-capability")`。
//
// 判定本身由 `isolation.BuildEgressCapability()` 算，它与 Python 的
// `egress_capability()` 逐行对应：
//
//	enforced 分支    4 字段（level / effective_isolation /
//	                     container_available / reason）—— 没有 limitation
//	cooperative 分支 5 字段（+ limitation）
//
// Go 侧的 `Limitation` 在 enforced 分支里是零值，而 `omitempty`
// 让它不输出——所以两边 JSON 字段集合相同。
//
// **行为变化**：
//
//	Source 从 "engine" / "no-engine" / "unreachable" 改成 "local"
//	不再需要引擎，所以没有 "unreachable" 这个分支
//
// `ctx` 保留在签名里以免改所有调用方，但本函数不再用它
// ——本地计算不会阻塞。
func (h *IsolationHandler) egressState(ctx context.Context) egressCapability {
	h.egressMu.Lock()
	cached := h.egressCache
	fresh := cached.Level != "" && time.Since(h.egressAt) < egressCapabilityTTL
	h.egressMu.Unlock()
	if fresh {
		cached.Cached = true
		return cached
	}

	built := isolation.BuildEgressCapability()
	out := egressCapability{
		Level:              built.Level,
		EffectiveIsolation: built.EffectiveIsolation,
		ContainerAvailable: built.ContainerAvailable,
		Reason:             built.Reason,
		Limitation:         built.Limitation,
		Source:             "local",
	}
	if out.Level == "" {
		out.Level = "unknown"
	}

	h.egressMu.Lock()
	h.egressCache = out
	h.egressAt = time.Now()
	h.egressMu.Unlock()
	return out
}

func (h *IsolationHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/system/workspace-isolation", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(h.GetGlobal)))))
	mux.Handle("PUT /v1/system/workspace-isolation", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.PutGlobal)))))
	mux.Handle("GET /v1/system/pulse", authMW(rlMW(http.HandlerFunc(h.Pulse))))

	mux.Handle("GET /v1/session-map/projects/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.GetProject))))
	mux.Handle("PUT /v1/session-map/projects/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.PutProject))))
	mux.Handle("GET /v1/sessions/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.GetSession))))
	mux.Handle("PUT /v1/sessions/{id}/isolation", authMW(rlMW(http.HandlerFunc(h.PutSession))))

	mux.Handle("GET /v1/session-map/projects/{id}/shadow", authMW(rlMW(http.HandlerFunc(h.ShadowStatus))))
	mux.Handle("GET /v1/session-map/projects/{id}/shadow/diff", authMW(rlMW(http.HandlerFunc(h.ShadowDiff))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/apply", authMW(rlMW(http.HandlerFunc(h.ShadowApply))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/sync", authMW(rlMW(http.HandlerFunc(h.ShadowSync))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/discard", authMW(rlMW(http.HandlerFunc(h.ShadowDiscard))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/rebuild", authMW(rlMW(http.HandlerFunc(h.ShadowRebuild))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/migrate", authMW(rlMW(http.HandlerFunc(h.ShadowMigrate))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/migrate/abort", authMW(rlMW(http.HandlerFunc(h.ShadowMigrateAbort))))
	mux.Handle("POST /v1/session-map/projects/{id}/shadow/materialize", authMW(rlMW(http.HandlerFunc(h.ShadowMaterialize))))
	mux.Handle("POST /v1/system/workspace-isolation/shadow-config", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.ShadowConfigCheck)))))
	mux.Handle("GET /v1/system/workspace-isolation/shadows", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(h.ShadowList)))))
	mux.Handle("POST /v1/system/workspace-isolation/shadows/sweep", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.ShadowSweep)))))
}

func (h *IsolationHandler) Pulse(w http.ResponseWriter, r *http.Request) {
	cfg := loadGlobalIsolation(r.Context())
	egress := h.egressState(r.Context())
	OK(w, map[string]interface{}{
		"workspace_mode":    cfg.WorkspaceMode,
		"network_policy":    cfg.NetworkPolicy,
		"credential_policy": cfg.CredentialPolicy,
		"git_network":       cfg.GitNetwork,
		"egress":            publicEgress(egress, cfg.NetworkPolicy),
	})
}

func publicEgress(cap egressCapability, networkPolicy string) map[string]interface{} {
	if cap.Source == "unreachable" {
		cap.Reason = "暂时读不到本机隔离能力判定"
	}
	return map[string]interface{}{
		"level":               cap.Level,
		"enforced":            cap.Level == "enforced",
		"applicable":          egressPolicyActive(networkPolicy),
		"effective_isolation": cap.EffectiveIsolation,
		"container_available": cap.ContainerAvailable,
		"reason":              cap.Reason,
		"limitation":          cap.Limitation,
		"source":              cap.Source,
		"cached":              cap.Cached,
	}
}

func (h *IsolationHandler) GetGlobal(w http.ResponseWriter, r *http.Request) {
	cfg := loadGlobalIsolation(r.Context())
	egress := h.egressState(r.Context())
	body := map[string]interface{}{
		"workspace_mode":    cfg.WorkspaceMode,
		"network_policy":    cfg.NetworkPolicy,
		"credential_policy": cfg.CredentialPolicy,
		"git_network":       cfg.GitNetwork,
		"shadow_root":       cfg.ShadowRoot,
		"egress":            publicEgress(egress, cfg.NetworkPolicy),
	}
	if egress.Source == "unreachable" || egress.Level == "unknown" {
		body["egress_detail"] = egress.Reason
	}
	OK(w, body)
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
		GitNetwork       *string `json:"git_network"`
		ShadowRoot       *string `json:"shadow_root"`
		Reason           string  `json:"reason"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid body")
		return
	}
	cfg := loadGlobalIsolation(r.Context())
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
	if body.GitNetwork != nil {
		value := strings.TrimSpace(strings.ToLower(*body.GitNetwork))
		if !validGitNetwork(value) {
			BadRequest(w, "invalid git_network")
			return
		}
		cfg.GitNetwork = value
	}
	if body.ShadowRoot != nil {
		value := strings.TrimSpace(*body.ShadowRoot)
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
		"workspace_mode":     cfg.WorkspaceMode,
		"network_policy":     cfg.NetworkPolicy,
		"credential_policy":  cfg.CredentialPolicy,
		"git_network_policy": cfg.GitNetwork,
		"shadow_root":        cfg.ShadowRoot,
	}, userID); err != nil {
		InternalError(w, "save isolation settings failed")
		return
	}
	tenant := int16(DefaultTenantID)
	if claims != nil {
		tenant = smTenantID(claims)
	}
	db.AuditLog(r.Context(), userID, tenant, "isolation.settings", "/v1/system/workspace-isolation",
		fmt.Sprintf("workspace=%s network=%s credentials=%s git_network=%s shadow_root=%s",
			cfg.WorkspaceMode, cfg.NetworkPolicy, cfg.CredentialPolicy, cfg.GitNetwork, cfg.ShadowRoot), "", nil)
	OK(w, map[string]interface{}{
		"workspace_mode":       cfg.WorkspaceMode,
		"network_policy":       cfg.NetworkPolicy,
		"credential_policy":    cfg.CredentialPolicy,
		"git_network":          cfg.GitNetwork,
		"shadow_root":          cfg.ShadowRoot,
		"previous_shadow_root": orphanRoot(previousShadowRoot, cfg.ShadowRoot),
	})
}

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
		"git_network":       project.gitNetwork,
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
		GitNetwork       *string `json:"git_network"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid body")
		return
	}
	network := IsolationInherit
	credential := IsolationInherit
	gitNetwork := IsolationInherit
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
	if body.GitNetwork != nil {
		gitNetwork = strings.TrimSpace(strings.ToLower(*body.GitNetwork))
		if gitNetwork != IsolationInherit && !validGitNetwork(gitNetwork) {
			BadRequest(w, "invalid git_network")
			return
		}
	}
	if db.GlobalDBManager == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, "db_unavailable", nil, "database unavailable")
		return
	}
	_, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE session_map_workspaces
		    SET network_policy = $1, credential_policy = $2, git_network_policy = $3, updated_at = NOW()
		  WHERE id = $4 AND tenant_id = $5 AND COALESCE(user_id,'') = $6`,
		network, credential, gitNetwork, wsID, smTenantID(claims), claims.UserID)
	if err != nil {
		InternalError(w, "save project isolation failed")
		return
	}
	db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "isolation.project", wsID,
		fmt.Sprintf("network=%s credentials=%s git_network=%s", network, credential, gitNetwork), "", nil)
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
		"git_network":       isolationNullIfEmpty(session.gitNetwork),
		"effective":         effective,
	})
}

func isolationNullIfEmpty(v string) interface{} {
	if v == "" {
		return nil
	}
	return v
}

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
	gitSet, gitNetwork, err := readOptionalPolicy(body, "git_network", validGitNetwork)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	_, err = db.GlobalDBManager.Exec(r.Context(),
		`UPDATE sessions
		    SET network_policy = CASE WHEN $1 THEN $2::varchar ELSE network_policy END,
		        credential_policy = CASE WHEN $3 THEN $4::varchar ELSE credential_policy END,
		        git_network_policy = CASE WHEN $5 THEN $6::varchar ELSE git_network_policy END,
		        updated_at = NOW()
		  WHERE id = $7 AND tenant_id = $8 AND COALESCE(user_id,'') = $9`,
		networkSet, network, credentialSet, credential, gitSet, gitNetwork,
		sid, smTenantID(claims), claims.UserID)
	if err != nil {
		InternalError(w, "save session isolation failed")
		return
	}
	db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "isolation.session", sid,
		fmt.Sprintf("network_set=%t network=%v credentials_set=%t credentials=%v git_set=%t git_network=%v",
			networkSet, network, credentialSet, credential, gitSet, gitNetwork), "", nil)
	h.GetSession(w, r)
}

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
		AllowDelete    bool     `json:"allow_delete"`
		Paths          []string `json:"paths"`
		Force          bool     `json:"force"`
		SkipCheckpoint bool     `json:"skip_checkpoint"`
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
		auditShadow(r, "isolation.shadow.apply", loc.ID, "skip_checkpoint=true")
	}
	auditShadow(r, "isolation.shadow.apply", loc.ID,
		fmt.Sprintf("ok=%v applied=%d conflicts=%d", out["ok"], lenStringSlice(out["applied"]), lenStringSlice(out["conflicts"])))
	OK(w, out)
}

func (h *IsolationHandler) ShadowSync(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.shadowProject(w, r)
	if !ok {
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	_ = DecodeJSON(w, r, &body)
	mode := strings.TrimSpace(body.Mode)
	if mode == "" {
		mode = "rebase"
	}
	payload := map[string]interface{}{
		"root":        loc.RootPath,
		"project_id":  loc.ID,
		"shadow_root": shadowRootForRequest(r.Context()),
		"mode":        mode,
	}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/sync", payload, &out) {
		return
	}
	auditShadow(r, "isolation.shadow.sync", loc.ID,
		fmt.Sprintf("mode=%s ok=%v replayed=%v conflicts=%d",
			mode, out["ok"], out["replayed_commits"], lenStringSlice(out["conflicts"])))
	OK(w, out)
}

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

func (h *IsolationHandler) ShadowList(w http.ResponseWriter, r *http.Request) {
	payload := map[string]interface{}{"shadow_root": shadowRootForRequest(r.Context())}
	var out map[string]interface{}
	if !h.shadowCall(w, r, "/v1/internal/shadow/list", payload, &out) {
		return
	}
	OK(w, out)
}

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
