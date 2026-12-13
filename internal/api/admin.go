package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
	"github.com/jackc/pgx/v5"
)

var validDBName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

var Version = "dev"

type AdminHandler struct {
	cfg            *config.Config
	authenticator  *auth.Authenticator
	store          *storage.AtomicStore
	redis          *db.AtomicRedis
	upstreamClient *engine.UpstreamClient
	rateLimiter    *DistributedRateLimiter
	appSecret      string
	settingsStore  *settings.Store
	shares         shareQueryStore

	// 本地知识库服务（pageindex-service）子进程管理器：懒加载单例。
	// 见 admin_knowledge_local.go —— 必须单例，否则没人知道上一个子进程的 pid。
	localKnowledgeOnce sync.Once
	localKnowledge     *knowledge.LocalService
}

func NewAdminHandler(cfg *config.Config, a *auth.Authenticator, store *storage.AtomicStore, redis *db.AtomicRedis, upstreamClient *engine.UpstreamClient) *AdminHandler {
	return &AdminHandler{cfg: cfg, authenticator: a, store: store, redis: redis, upstreamClient: upstreamClient}
}

func (h *AdminHandler) RegisterRoutes(r *http.ServeMux) {
	r.HandleFunc("GET /metrics", h.Metrics)
	r.HandleFunc("GET /audit-logs", h.ListAuditLogs)
	r.HandleFunc("GET /audit-logs/export.csv", h.ExportAuditLogs)
	r.HandleFunc("GET /users", h.ListUsers)
	r.HandleFunc("POST /users", h.CreateUser)
	r.HandleFunc("GET /users/{id}", h.GetUser)
	r.HandleFunc("PUT /users/{id}", h.UpdateUser)
	r.HandleFunc("DELETE /users/{id}", h.DeleteUser)
	r.HandleFunc("POST /users/{id}/password/reset", h.ResetUserPassword)
	r.HandleFunc("POST /users/{id}/invite", h.CreateUserInvite)
	r.HandleFunc("POST /users/{id}/disable", func(w http.ResponseWriter, req *http.Request) {
		h.SetUserStatus(w, req, true)
	})
	r.HandleFunc("POST /users/{id}/enable", func(w http.ResponseWriter, req *http.Request) {
		h.SetUserStatus(w, req, false)
	})
	r.HandleFunc("POST /users/{id}/force-logout", h.ForceLogout)
	r.HandleFunc("GET /system", h.SystemInfo)
	personas := NewPersonaHandler()
	r.HandleFunc("GET /personas", personas.ListAdmin)
	r.HandleFunc("POST /personas", personas.Create)
	r.HandleFunc("PUT /personas/{id}", personas.Update)
	r.HandleFunc("DELETE /personas/{id}", personas.Delete)
	r.HandleFunc("POST /personas/{id}/default", personas.SetDefault)
	r.HandleFunc("GET /diagnostics", h.GetDiagnostics)
	r.HandleFunc("GET /diagnostics/summary", h.GetDiagnosticsSummary)
	r.HandleFunc("GET /diagnostics/extensions", h.GetExtensionsDiagnostic)
	r.HandleFunc("GET /onboarding/funnel", h.GetOnboardingFunnel)
	r.HandleFunc("POST /maintenance", h.TriggerMaintenance)
	r.HandleFunc("GET /storage", h.GetStorage)
	r.HandleFunc("PUT /storage", h.UpdateStorage)
	r.HandleFunc("POST /storage/test", h.TestStorage)
	r.HandleFunc("GET /redis", h.GetRedis)
	r.HandleFunc("PUT /redis", h.UpdateRedis)
	r.HandleFunc("POST /redis/test", h.TestRedis)

	r.HandleFunc("GET /queue", h.GetQueueStats)
	r.HandleFunc("POST /queue/flush", h.FlushQueue)
	r.HandleFunc("POST /queue/pause", h.PauseQueue)

	r.HandleFunc("GET /cache/stats", h.GetCacheStats)

	r.HandleFunc("GET /performance", h.GetPerformance)
	r.HandleFunc("GET /monitor/overview", h.GetMonitorOverview)
	r.HandleFunc("GET /mail", h.GetMailConfig)
	r.HandleFunc("PUT /mail", h.SaveMailConfig)
	r.HandleFunc("POST /mail/test", h.TestMail)
	r.HandleFunc("GET /export", h.ExportTenantData)
	r.HandleFunc("GET /monitor/history", h.GetMonitorHistory)

	r.HandleFunc("GET /retention", h.GetRetentionInfo)
	r.HandleFunc("POST /retention/run", h.RunRetentionNow)

	r.HandleFunc("GET /gateway/breakers", h.GetGatewayBreakers)
	r.HandleFunc("POST /gateway/reset-breaker", h.ResetGatewayBreaker)

	r.HandleFunc("GET /api-keys", h.ListApiKeys)
	h.registerOpsRoutes(r)
	r.HandleFunc("POST /api-keys", h.AddApiKey)
	r.HandleFunc("PUT /api-keys/{id}", h.UpdateApiKey)
	r.HandleFunc("DELETE /api-keys/{id}", h.DeleteApiKey)

	r.HandleFunc("PUT /settings", h.SaveSettings)
	r.HandleFunc("GET /settings", h.GetSettings)

	r.HandleFunc("GET /service", h.GetServiceInfo)
	r.HandleFunc("PUT /service", h.SaveServiceInfo)

	r.HandleFunc("GET /knowledge", h.GetKnowledgeInfo)
	r.HandleFunc("PUT /knowledge", h.SaveKnowledgeInfo)
	r.HandleFunc("POST /knowledge/test", h.TestKnowledgeService)

	// 本地知识库服务（pageindex-service）的启停与状态：后台「一键启动」用。
	r.HandleFunc("GET /knowledge/local/status", h.GetLocalKnowledgeStatus)
	r.HandleFunc("POST /knowledge/local/start", h.StartLocalKnowledge)
	r.HandleFunc("POST /knowledge/local/stop", h.StopLocalKnowledge)

}

func (h *AdminHandler) Metrics(w http.ResponseWriter, r *http.Request) {
	snap := monitor.Snapshot()
	if v, ok := snap["requests_active"]; ok {
		snap["concurrent_connections"] = v
	}
	snap["queue_backlog"] = queueBacklog(r.Context())
	snap["cache_hit_rate"] = h.cacheHitRate(r.Context())
	snap["api_latency_p99"] = requestLatencyP99Ms()
	OK(w, snap)
}

type AdminUser struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	Username    string `json:"username,omitempty"`
	Name        string `json:"name"`
	Nickname    string `json:"nickname,omitempty"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	LastLoginAt string `json:"last_login_at,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

func formatOptionalTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.RFC3339)
}

func (h *AdminHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r)
	if tenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}

	page := 1
	perPage := 20
	if p := r.URL.Query().Get("page"); p != "" {
		if v, err := strconv.Atoi(p); err == nil && v >= 1 {
			page = v
		}
	}
	if pp := r.URL.Query().Get("per_page"); pp != "" {
		if v, err := strconv.Atoi(pp); err == nil && v >= 1 && v <= 100 {
			perPage = v
		}
	}
	offset := (page - 1) * perPage

	var total int
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM users WHERE tenant_id = $1`, tenantID).Scan(&total)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "count users failed")
		return
	}

	rows, err := db.GlobalDBManager.Query(r.Context(),
		`SELECT id, COALESCE(email, ''), COALESCE(username, ''), COALESCE(name, ''),
		        COALESCE(NULLIF(nickname, ''), name, ''), COALESCE(role, 'user'),
		        COALESCE(status, 'active'),
		        COALESCE(to_char(last_login_at, 'YYYY-MM-DD HH24:MI'), ''),
		        created_at, updated_at
		 FROM users WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		tenantID, perPage, offset)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "query users failed")
		return
	}
	defer rows.Close()

	users := make([]AdminUser, 0)
	for rows.Next() {
		var u AdminUser
		var createdAt, updatedAt *time.Time
		if err := rows.Scan(&u.ID, &u.Email, &u.Username, &u.Name, &u.Nickname, &u.Role,
			&u.Status, &u.LastLoginAt, &createdAt, &updatedAt); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "scan user row failed")
			return
		}
		u.CreatedAt = formatOptionalTime(createdAt)
		u.UpdatedAt = formatOptionalTime(updatedAt)
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		InternalError(w, "failed to iterate users")
		return
	}

	OK(w, map[string]interface{}{
		"users":    users,
		"total":    total,
		"page":     page,
		"per_page": perPage,
	})
}

func (h *AdminHandler) GetUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}
	tenantID := GetTenantID(r)
	if tenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}

	var u AdminUser
	var createdAt, updatedAt *time.Time
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT id, COALESCE(email, ''), COALESCE(username, ''), COALESCE(name, ''),
		        COALESCE(NULLIF(nickname, ''), name, ''), COALESCE(role, 'user'),
		        COALESCE(status, 'active'),
		        COALESCE(to_char(last_login_at, 'YYYY-MM-DD HH24:MI'), ''),
		        created_at, updated_at
		 FROM users WHERE id = $1 AND tenant_id = $2`, id, tenantID).
		Scan(&u.ID, &u.Email, &u.Username, &u.Name, &u.Nickname, &u.Role,
			&u.Status, &u.LastLoginAt, &createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			NotFound(w, "user not found")
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "load user failed")
		return
	}
	u.CreatedAt = formatOptionalTime(createdAt)
	u.UpdatedAt = formatOptionalTime(updatedAt)

	OK(w, u)
}

func (h *AdminHandler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}
	tenantID := GetTenantID(r)
	if tenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}

	var body struct {
		Email    string `json:"email"`
		Username string `json:"username"`
		Name     string `json:"name"`
		Nickname string `json:"nickname"`
		Role     string `json:"role"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	if body.Role != "" && body.Role != "owner" && body.Role != "admin" && body.Role != "user" {
		BadRequest(w, "invalid role: must be owner, admin, or user")
		return
	}
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	target, err := loadManagedUser(r.Context(), tenantID, id)
	if err != nil {
		NotFound(w, "user not found")
		return
	}
	if target.Role == "owner" && claims.Role != "owner" {
		Forbidden(w, "only the platform owner can manage an owner")
		return
	}
	if target.Role == "admin" && claims.Role != "owner" && target.ID != claims.UserID {
		Forbidden(w, "only the platform owner can manage an admin")
		return
	}
	if body.Role != "" {
		if body.Role != "user" && claims.Role != "owner" {
			Forbidden(w, "only the platform owner can assign admin or owner roles")
			return
		}
		if target.ID == claims.UserID && body.Role != target.Role {
			BadRequest(w, "cannot change your own role")
			return
		}
		if target.Role == "owner" && body.Role != "owner" {
			if err := ensureCanManage(r.Context(), claims, target, "update_role"); err != nil {
				Forbidden(w, err.Error())
				return
			}
		}
	}
	username := strings.ToLower(strings.TrimSpace(body.Username))
	if username != "" && !usernameRe.MatchString(username) {
		BadRequest(w, "username must be 3-64 chars of letters, digits, dot, underscore or hyphen")
		return
	}

	userColumnMap := map[string]string{
		"email":    "email",
		"username": "username",
		"name":     "name",
		"nickname": "nickname",
		"role":     "role",
	}
	setClauses := ""
	args := []interface{}{}
	argIdx := 1

	fieldValues := []struct {
		field string
		value string
	}{
		{"email", strings.ToLower(strings.TrimSpace(body.Email))},
		{"username", username},
		{"name", body.Name},
		{"nickname", body.Nickname},
		{"role", body.Role},
	}
	for _, fv := range fieldValues {
		if fv.value != "" {
			col, ok := userColumnMap[fv.field]
			if !ok {
				continue
			}
			setClauses += fmt.Sprintf("%s = $%d, ", col, argIdx)
			args = append(args, fv.value)
			argIdx++
		}
	}

	if setClauses == "" {
		BadRequest(w, "no fields to update")
		return
	}

	setClauses += "updated_at = NOW()"
	args = append(args, id, tenantID)

	query := fmt.Sprintf("UPDATE users SET %s WHERE id = $%d AND tenant_id = $%d", setClauses, argIdx, argIdx+1)
	result, err := db.GlobalDBManager.Exec(r.Context(), query, args...)
	if err != nil {
		if isUniqueViolation(err) {
			JSON(w, http.StatusConflict, APIResponse{Success: false, Error: "email or username already exists"})
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "update user failed")
		return
	}
	if result.RowsAffected() == 0 {
		NotFound(w, "user not found")
		return
	}

	OK(w, map[string]string{"status": "updated"})
}

func (h *AdminHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}
	tenantID := GetTenantID(r)
	if tenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}

	claims := auth.GetClaims(r.Context())
	target, err := loadManagedUser(r.Context(), tenantID, id)
	if err != nil {
		NotFound(w, "user not found")
		return
	}
	if err := ensureCanManage(r.Context(), claims, target, "delete"); err != nil {
		Forbidden(w, err.Error())
		return
	}

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE users
		    SET status = 'deleted',
		        email = 'deleted+' || id || '@invalid.local',
		        username = 'deleted_' || id,
		        updated_at = NOW()
		  WHERE id = $1 AND tenant_id = $2`, id, tenantID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "delete user failed")
		return
	}
	if err := revokeUserSessions(r.Context(), id); err != nil {
		slog.Warn("user deleted but session revoke failed", "user_id", id, "error", err)
	}
	if claims != nil {
		db.AuditLog(r.Context(), claims.UserID, tenantID, "user_deleted",
			"/v1/admin/users/"+id, "soft_delete email="+maskEmail(target.Email), r.RemoteAddr, nil)
	}

	OK(w, map[string]string{"status": "deleted"})
}

func (h *AdminHandler) SystemInfo(w http.ResponseWriter, r *http.Request) {
	info := map[string]interface{}{
		"version": Version,
		"uptime":  time.Since(monitor.Global.StartTime).String(),
		"db": map[string]interface{}{
			"postgres": true,
			"redis":    db.Redis != nil,
		},
	}
	OK(w, info)
}

func (h *AdminHandler) TriggerMaintenance(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "action is required (vacuum, reindex, analyze, flush_cache)")
		return
	}

	switch body.Action {
	case "vacuum":
		if _, err := db.GlobalDBManager.Exec(r.Context(), "VACUUM ANALYZE"); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "vacuum failed")
			return
		}
	case "reindex":
		dbName := dbNameFromDSN()
		if !validDBName.MatchString(dbName) {
			InternalError(w, "invalid database name")
			return
		}
		if _, err := db.GlobalDBManager.Exec(r.Context(), "REINDEX DATABASE "+dbName); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "reindex failed")
			return
		}
	case "analyze":
		if _, err := db.GlobalDBManager.Exec(r.Context(), "ANALYZE"); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "analyze failed")
			return
		}
	case "flush_cache":
		if db.Redis != nil {
			const prefix = "chiron_cache:*"
			keys, err := db.Redis.ScanAll(r.Context(), prefix, 500)
			if err != nil {
				logAndRespond(w, err, http.StatusInternalServerError, "flush_cache failed")
				return
			}
			deleted := 0
			const batch = 500
			for i := 0; i < len(keys); i += batch {
				end := i + batch
				if end > len(keys) {
					end = len(keys)
				}
				args := make([]interface{}, 0, end-i+1)
				args = append(args, "UNLINK")
				for _, k := range keys[i:end] {
					args = append(args, k)
				}
				if n, err := db.Redis.Do(r.Context(), args...).Int(); err == nil {
					deleted += n
				}
			}
			slog.Info("cache flushed", "prefix", prefix, "matched", len(keys), "deleted", deleted)
		}
	default:
		BadRequest(w, fmt.Sprintf("unknown action: %s", body.Action))
		return
	}

	OK(w, map[string]string{
		"status": "completed",
		"action": body.Action,
	})
}

func dbNameFromDSN() string {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		return "chiron"
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "chiron"
	}
	if u.Path != "" && u.Path != "/" {
		return u.Path[1:]
	}
	return "chiron"
}

type StorageConfig struct {
	Backend     string `json:"backend"`
	StorageRoot string `json:"storage_root,omitempty"`
	S3Endpoint  string `json:"s3_endpoint,omitempty"`
	S3Bucket    string `json:"s3_bucket,omitempty"`
	S3UseSSL    bool   `json:"s3_use_ssl"`
}

type StorageUpdateRequest struct {
	Backend     string `json:"backend"`
	S3Endpoint  string `json:"s3_endpoint,omitempty"`
	S3Bucket    string `json:"s3_bucket,omitempty"`
	S3AccessKey string `json:"s3_access_key,omitempty"`
	S3SecretKey string `json:"s3_secret_key,omitempty"`
	S3UseSSL    bool   `json:"s3_use_ssl,omitempty"`
}

func (h *AdminHandler) GetStorage(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		OK(w, map[string]interface{}{
			"backend": "none",
			"config":  StorageConfig{},
		})
		return
	}
	OK(w, map[string]interface{}{
		"backend": h.store.Backend(),
		"config":  StorageConfig{},
	})
}

func (h *AdminHandler) UpdateStorage(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		InternalError(w, "storage not initialized")
		return
	}

	var body StorageUpdateRequest
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	if body.Backend != "local" && body.Backend != "s3" {
		BadRequest(w, "backend must be 'local' or 's3'")
		return
	}

	previous := h.store.Backend()

	var newStore storage.FileStore
	var err error
	switch body.Backend {
	case "local":
		root := config.LoadAllowUnconfigured().StorageRoot
		if ls, ok := h.store.LoadRaw().(*storage.LocalStore); ok {
			root = ls.Root
		}
		newStore, err = storage.NewStore("local", root, "", "", "", "", false)
	case "s3":
		if body.S3Endpoint == "" || body.S3Bucket == "" || body.S3AccessKey == "" || body.S3SecretKey == "" {
			BadRequest(w, "s3_endpoint, s3_bucket, s3_access_key, s3_secret_key are required for S3 backend")
			return
		}
		newStore, err = storage.NewStore("s3", "", body.S3Endpoint, body.S3Bucket, body.S3AccessKey, body.S3SecretKey, body.S3UseSSL)
	}
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "failed to create storage backend")
		return
	}

	h.store.Swap(newStore)

	cfgMap := storageConfigMap(body.Backend, body.S3Endpoint, body.S3Bucket, body.S3AccessKey, body.S3SecretKey, body.S3UseSSL)
	userID := ""
	if claims := auth.GetClaims(r.Context()); claims != nil {
		userID = claims.ID
	}
	if s := h.ensureSettingsStore(); s != nil {
		if err := s.SaveConfig(r.Context(), settingsCategoryStorage, cfgMap, userID); err != nil {
			slog.Warn("persist storage config failed", "error", err)
		}
	}
	if err := PublishSettingsChanged(r.Context(), settingsCategoryStorage, cfgMap); err != nil {
		slog.Warn("publish storage changed failed", "error", err)
	}

	warning := ""
	if previous != body.Backend {
		if previous == "local" {
			warning = "存储后端已从 local 切换到 s3。旧后端中的文件不会自动迁移。"
		} else {
			warning = "存储后端已从 s3 切换到 local。旧后端中的文件不会自动迁移。"
		}
	}

	OK(w, map[string]interface{}{
		"status":   "switched",
		"warning":  warning,
		"previous": previous,
		"current":  body.Backend,
	})

	slog.Info("storage backend switched", "from", previous, "to", body.Backend)
}

func (h *AdminHandler) TestStorage(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		InternalError(w, "storage not initialized")
		return
	}

	var body StorageUpdateRequest
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	switch body.Backend {
	case "local":
		OK(w, map[string]interface{}{
			"status":  "ok",
			"message": "本地存储可用",
		})
	case "s3":
		if body.S3Endpoint == "" || body.S3Bucket == "" || body.S3AccessKey == "" || body.S3SecretKey == "" {
			BadRequest(w, "s3_endpoint, s3_bucket, s3_access_key, s3_secret_key are required")
			return
		}
		testStore, err := storage.NewS3Store(body.S3Endpoint, body.S3Bucket, "", body.S3AccessKey, body.S3SecretKey, "", body.S3UseSSL)
		if err != nil {
			OK(w, map[string]interface{}{
				"status":  "error",
				"message": "S3 connection failed",
			})
			return
		}
		ctx := r.Context()
		_, err = testStore.List(ctx, "")
		if err != nil {
			OK(w, map[string]interface{}{
				"status":  "error",
				"message": "S3 bucket access failed",
			})
			return
		}
		OK(w, map[string]interface{}{
			"status":  "ok",
			"message": fmt.Sprintf("S3 连接成功，bucket '%s' 可访问", body.S3Bucket),
		})
	default:
		BadRequest(w, "backend must be 'local' or 's3'")
	}
}

func (h *AdminHandler) GetRedis(w http.ResponseWriter, r *http.Request) {
	if h.redis == nil {
		OK(w, map[string]interface{}{
			"status": "disconnected",
			"mode":   "none",
		})
		return
	}
	stats := h.redis.Stats()
	OK(w, map[string]interface{}{
		"status": "connected",
		"mode":   h.redis.Mode(),
		"pool": map[string]interface{}{
			"hits":        stats.Hits,
			"misses":      stats.Misses,
			"timeouts":    stats.Timeouts,
			"total_conns": stats.TotalConns,
			"idle_conns":  stats.IdleConns,
			"stale_conns": stats.StaleConns,
		},
	})
}

func (h *AdminHandler) UpdateRedis(w http.ResponseWriter, r *http.Request) {
	if h.redis == nil {
		InternalError(w, "redis not initialized")
		return
	}

	var body db.RedisConfig
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	if body.Mode == "" {
		body.Mode = "single"
	}

	switch body.Mode {
	case "single":
		if body.Addr == "" {
			BadRequest(w, "addr is required for single mode")
			return
		}
	case "cluster":
		if len(body.Addrs) == 0 {
			BadRequest(w, "addrs is required for cluster mode")
			return
		}
	case "sentinel":
		if body.MasterName == "" {
			BadRequest(w, "master_name is required for sentinel mode")
			return
		}
		if len(body.SentinelAddrs) == 0 {
			BadRequest(w, "sentinel_addrs is required for sentinel mode")
			return
		}
	default:
		BadRequest(w, "mode must be 'single', 'cluster', or 'sentinel'")
		return
	}

	newClient, err := db.NewRedisClient(body)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "failed to connect to redis")
		return
	}

	oldClient := h.redis.LoadRaw()
	h.redis.Swap(newClient)
	if oldClient != nil {
		_ = oldClient.Close()
	}

	OK(w, map[string]interface{}{
		"status":  "switched",
		"mode":    body.Mode,
		"warning": "Redis connection switched. Cached data from the previous instance is not migrated.",
	})

	slog.Info("redis backend switched", "mode", body.Mode)
}

func (h *AdminHandler) TestRedis(w http.ResponseWriter, r *http.Request) {
	var body db.RedisConfig
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	if body.Mode == "" {
		body.Mode = "single"
	}

	newClient, err := db.NewRedisClient(body)
	if err != nil {
		OK(w, map[string]interface{}{
			"status":  "error",
			"message": "Redis connection failed",
		})
		return
	}
	_ = newClient.Close()

	OK(w, map[string]interface{}{
		"status":  "ok",
		"message": fmt.Sprintf("Redis %s connection successful", body.Mode),
	})
}
