package api

import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

func registerPublicEndpoints(
	mux *http.ServeMux,
	authMW, rlMW, publicMW routeMiddleware,
	searchHandler *SearchHandler,
	shareHandler *ShareHandler,
	systemHandler *SystemHandler,
	mediaHandler *MediaHandler,
	cfg *config.Config,
	fileStore *storage.AtomicStore,
) {
	mux.Handle("GET /search", authMW(rlMW(http.HandlerFunc(searchHandler.Search))))
	mux.Handle("GET /v1/search", authMW(rlMW(http.HandlerFunc(searchHandler.Search))))

	mux.Handle("GET /v1/share/{id}", rlMW(http.HandlerFunc(shareHandler.PublicGet)))

	mux.Handle("GET /health", http.HandlerFunc(handleHealth))
	mux.Handle("GET /metrics", rlMW(metricsAuthMW(cfg, authMW, systemHandler.PrometheusMetrics)))
	mux.Handle("GET /v1/admin/metrics/catalogue", authMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.MetricCatalogue))))
	mux.Handle("GET /v1/admin/memory/backfill/preview", authMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.MemoryBackfillPreview))))
	mux.Handle("POST /v1/admin/memory/backfill", authMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(systemHandler.MemoryBackfillApply))))
	mux.Handle("GET /v1/admin/capabilities/meta", authMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.CapabilityMeta))))
	mux.Handle("POST /v1/admin/capabilities/search", authMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.SearchCapabilitiesLocal))))
	mux.Handle("GET /docs/", authMW(RequirePermission(auth.PermAdminRead)(
		http.StripPrefix("/docs/", http.FileServer(http.Dir("docs"))))))
	mux.Handle("GET /ready", http.HandlerFunc(handleReadiness))
	mux.Handle("GET /v1/internal/engine-config", rlMW(internalTokenMW(cfg, EngineConfig(cfg))))
	mux.Handle("/v1/device-webdav/", internalTokenMW(cfg, DeviceWebDAVHandler()))
	mux.Handle("POST /v1/device-browser/", internalTokenMW(cfg, DeviceBrowserHandler()))

	mux.Handle("GET /v1/internal/knowledge-model", rlMW(internalTokenMW(cfg, KnowledgeModel(cfg))))

	mux.Handle("GET /v1/internal/knowledge-config", rlMW(internalTokenMW(cfg, KnowledgeConfig(cfg))))

	mux.Handle("GET /v1/internal/agent-config", rlMW(internalTokenMW(cfg, AgentConfig(cfg))))

	mux.Handle("GET /v1/internal/model-routes", rlMW(internalTokenMW(cfg, http.HandlerFunc(handleModelRoutesSync))))

	mux.Handle("POST /v1/internal/tool-authorize", rlMW(internalTokenMW(cfg, http.HandlerFunc(ToolAuthorizeHandler))))

	mux.Handle("POST /v1/internal/audit/exec", rlMW(internalTokenMW(cfg, http.HandlerFunc(ExecAuditIngestHandler))))

	mux.Handle("POST /v1/internal/checkpoints", rlMW(internalTokenMW(cfg, http.HandlerFunc(IngestProjectCheckpoint))))

	mux.Handle("POST /v1/internal/usage-events", rlMW(internalTokenMW(cfg, http.HandlerFunc(IngestUsageEvents))))

	mux.Handle("POST /v1/internal/db/query", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.DBQuery))))
	mux.Handle("POST /v1/internal/db/execute", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.DBExecute))))
	mux.Handle("POST /v1/internal/db/batch-execute", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.DBBatchExecute))))
	mux.Handle("GET /v1/internal/db/health", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.DatabaseHealth))))

	mux.Handle("GET /v1/internal/python/health", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.PythonEngineHealth))))

	mux.Handle("POST /v1/internal/redis/get", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.RedisGet))))
	mux.Handle("POST /v1/internal/redis/set", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.RedisSet))))
	mux.Handle("POST /v1/internal/redis/del", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.RedisDel))))
	mux.Handle("GET /v1/internal/redis/health", rlMW(internalTokenMW(cfg, http.HandlerFunc(systemHandler.RedisHealth))))

	mux.Handle("POST /v1/internal/media/assets", rlMW(internalTokenMW(cfg, http.HandlerFunc(mediaHandler.InternalCreateAsset))))

	internalStorage := NewInternalStorageHandler(fileStore)
	mux.Handle("GET /v1/internal/storage/read", rlMW(internalTokenMW(cfg, internalStorage.StorageRead)))
	mux.Handle("POST /v1/internal/storage/write", rlMW(internalTokenMW(cfg, internalStorage.StorageWrite)))
	mux.Handle("GET /v1/internal/storage/list", rlMW(internalTokenMW(cfg, internalStorage.StorageList)))
	mux.Handle("POST /v1/internal/storage/delete", rlMW(internalTokenMW(cfg, internalStorage.StorageDelete)))
}
