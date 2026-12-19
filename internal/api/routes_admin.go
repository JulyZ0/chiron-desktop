package api

import (
	"net/http"
	"net/url"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func registerAdminRoutes(
	mux *http.ServeMux,
	authMW routeMiddleware,
	rlMW routeMiddleware,
	adminHandler *AdminHandler,
	upstreamClient *engine.UpstreamClient,
) {
	adminReadMW := RequirePermission(auth.PermAdminRead)
	adminWriteMW := RequirePermission(auth.PermAdminWrite)
	platformReadMW := RequirePlatformOwner(auth.PermAdminRead)
	platformWriteMW := RequirePlatformOwner(auth.PermAdminWrite)
	usersManageMW := RequirePermission(auth.PermUsersManage)
	auditReadMW := RequirePermission(auth.PermAuditRead)
	adminMux := http.NewServeMux()
	adminHandler.RegisterRoutes(adminMux)
	adminStrip := http.StripPrefix("/v1/admin", adminMux)
	mux.Handle("GET /v1/admin/metrics", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/users", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/users/{id}", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/users", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("PUT /v1/admin/users/{id}", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("DELETE /v1/admin/users/{id}", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("POST /v1/admin/users/{id}/password/reset", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("POST /v1/admin/users/{id}/invite", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("POST /v1/admin/users/{id}/disable", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("POST /v1/admin/users/{id}/enable", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("POST /v1/admin/users/{id}/force-logout", authMW(rlMW(usersManageMW(adminStrip))))
	mux.Handle("GET /v1/admin/system", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/diagnostics", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/mail", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("PUT /v1/admin/mail", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/mail/test", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("GET /v1/admin/export", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/audit-logs", authMW(rlMW(auditReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/audit-logs/export.csv", authMW(rlMW(auditReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/diagnostics/summary", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/diagnostics/extensions", authMW(rlMW(platformReadMW(adminStrip))))

	mux.Handle("GET /v1/admin/usage/catalog", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/billing/price-coverage", authMW(rlMW(adminReadMW(http.HandlerFunc(GetPriceCoverage)))))
	mux.Handle("GET /v1/admin/billing/price-sources", authMW(rlMW(platformReadMW(http.HandlerFunc(GetPriceSources)))))
	mux.Handle("PUT /v1/admin/model-prices/{model}", authMW(rlMW(platformWriteMW(http.HandlerFunc(UpsertModelPrice)))))
	mux.Handle("POST /v1/admin/billing/model-prices/import", authMW(rlMW(platformWriteMW(ImportModelPrices(dbPriceStore{})))))
	mux.Handle("POST /v1/admin/billing/backfill-provider", authMW(rlMW(platformWriteMW(BackfillModelPriceProviders(dbProviderBackfillStore{})))))
	mux.Handle("GET /v1/admin/onboarding/funnel", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/maintenance", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/checkpoints/gc", authMW(rlMW(platformWriteMW(http.HandlerFunc(CheckpointGcHandler())))))
	mux.Handle("GET /v1/admin/kb", authMW(rlMW(adminReadMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if upstreamClient == nil || !upstreamClient.IsConnected() {
			InternalError(w, "python engine not available")
			return
		}
		claims := auth.GetClaims(r.Context())
		r.Header.Set("X-User-Role", claims.Role)
		upstreamClient.ForwardRequest(w, r, "/v1/admin/kb?user_id="+url.QueryEscape(claims.UserID)+"&tenant_id="+url.QueryEscape(tenantStr(claims.TenantID)))
	})))))

	mux.Handle("GET /v1/admin/personas", authMW(rlMW(adminReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/personas", authMW(rlMW(adminWriteMW(adminStrip))))
	mux.Handle("PUT /v1/admin/personas/{id}", authMW(rlMW(adminWriteMW(adminStrip))))
	mux.Handle("DELETE /v1/admin/personas/{id}", authMW(rlMW(adminWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/personas/{id}/default", authMW(rlMW(adminWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/storage", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("PUT /v1/admin/storage", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/storage/test", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/redis", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("PUT /v1/admin/redis", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/redis/test", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("GET /v1/admin/redis/slow-log", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/redis/flush-all", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/database/status", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/database/configs", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/database/query", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/database/optimize/{action}", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/queue", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/queue/flush", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/queue/pause", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/shares", authMW(rlMW(platformReadMW(http.HandlerFunc(adminHandler.ListShares)))))
	mux.Handle("DELETE /v1/admin/shares/{id}", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.RevokeShare)))))
	mux.Handle("DELETE /v1/admin/shares", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.RevokeShares)))))

	mux.Handle("GET /v1/admin/cache/stats", authMW(rlMW(platformReadMW(adminStrip))))

	mux.Handle("GET /v1/admin/performance", authMW(rlMW(platformReadMW(adminStrip))))

	mux.Handle("GET /v1/admin/monitor/overview", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("GET /v1/admin/monitor/history", authMW(rlMW(platformReadMW(adminStrip))))

	mux.Handle("GET /v1/admin/retention", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/retention/run", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("POST /v1/admin/retention/preview",
		authMW(rlMW(platformReadMW(http.HandlerFunc(adminHandler.RetentionPreviewHandler)))))

	mux.Handle("GET /v1/admin/gateway/breakers", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/gateway/reset-breaker", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/api-keys", authMW(rlMW(platformReadMW(http.HandlerFunc(adminHandler.ListLLMKeys)))))
	mux.Handle("POST /v1/admin/api-keys", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.AddLLMKey)))))
	mux.Handle("PUT /v1/admin/api-keys/{id}", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.UpdateLLMKeyStatus)))))
	mux.Handle("PUT /v1/admin/api-keys/{id}/weight", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.UpdateLLMKeyWeight)))))
	mux.Handle("DELETE /v1/admin/api-keys/{id}", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.DeleteLLMKey)))))

	mux.Handle("GET /v1/admin/kms/status", authMW(rlMW(platformReadMW(http.HandlerFunc(adminHandler.KMSStatus)))))
	mux.Handle("POST /v1/admin/kms/rotate", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.RotateKMS)))))

	mux.Handle("GET /v1/admin/llm-providers", authMW(rlMW(platformReadMW(http.HandlerFunc(adminHandler.ListLLMProviders)))))
	mux.Handle("PUT /v1/admin/llm-providers/{id}", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.SetLLMProviderConfig)))))

	mux.Handle("GET /v1/admin/models", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/models", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("PUT /v1/admin/models/batch", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("PUT /v1/admin/models/{id}", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("DELETE /v1/admin/models/{id}", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/settings", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("PUT /v1/admin/settings", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/service", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("PUT /v1/admin/service", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/knowledge", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("PUT /v1/admin/knowledge", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/knowledge/test", authMW(rlMW(platformWriteMW(adminStrip))))
	// 本地知识库服务：状态是读，启停会拉起/杀掉本机子进程，按平台写权限。
	mux.Handle("GET /v1/admin/knowledge/local/status", authMW(rlMW(platformReadMW(adminStrip))))
	mux.Handle("POST /v1/admin/knowledge/local/start", authMW(rlMW(platformWriteMW(adminStrip))))
	mux.Handle("POST /v1/admin/knowledge/local/stop", authMW(rlMW(platformWriteMW(adminStrip))))

	mux.Handle("GET /v1/admin/plugin-allowlist", authMW(rlMW(platformReadMW(http.HandlerFunc(adminHandler.GetPluginAllowlist)))))
	mux.Handle("PUT /v1/admin/plugin-allowlist", authMW(rlMW(platformWriteMW(http.HandlerFunc(adminHandler.UpdatePluginAllowlist)))))
}
