package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/api"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/JulyZ0/chiron-desktop/internal/session"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

func fatalExit(msg string, args ...any) {
	slog.Error(msg, args...)
	os.Exit(1)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "git-askpass" {
		os.Exit(runGitAskpass(os.Args[2:]))
	}

	cfg, err := config.Load()
	if err != nil {
		fatalExit("FATAL: invalid configuration - refusing to start (run `python scripts/init.py`)", "error", err)
	}
	if err := config.ValidateRenamedAgentEnv(); err != nil {
		fatalExit("FATAL: deprecated agent budget environment variables - refusing to start", "error", err)
	}

	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLogLevel(cfg.LogLevel),
	})))

	slog.Info("starting chiron gateway", "version", "0.1.260825.01", "port", cfg.Port)

	logResourceLayout()

	lifecycleCtx, lifecycleStop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer lifecycleStop()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pgConnected := false
	var drift *schemaMismatch
	if len(cfg.PostgresReadDSNs) > 0 {
		poolCfg := db.PoolConfig{
			MaxConns:          cfg.PostgresMaxConn,
			MinConns:          cfg.PostgresMinConn,
			MaxConnLifetime:   30 * time.Minute,
			MaxConnIdleTime:   5 * time.Minute,
			HealthCheckPeriod: 30 * time.Second,
		}
		router, err := db.NewDatabaseRouter(ctx, cfg.PostgresDSN, cfg.PostgresReadDSNs, poolCfg)
		if err != nil {
			slog.Warn("database router init failed, falling back to single pool", "error", err)
		} else {
			db.Router = router
			db.Pool = router.Write()
			pgConnected = true
			defer router.Close()
			// **Go 侧建库（可选）**：CHIRON_SQL_BOOTSTRAP=1 时先用静态 SQL 建/补 schema，
			// 让网关不再依赖 Alembic（Python）建库。开关关闭时行为不变。
			if bootstrapped, bootErr := db.BootstrapSchema(ctx, db.Pool, func(format string, args ...any) {
				slog.Info(fmt.Sprintf(format, args...), "step", "sql-bootstrap")
			}); bootErr != nil {
				slog.Error("schema bootstrap failed", "error", bootErr, "dir", db.StaticSQLDir())
				if !cfg.AllowSchemaDrift {
					return
				}
			} else if bootstrapped {
				slog.Info("schema bootstrapped from static SQL", "dir", db.StaticSQLDir())
			}
			drift = verifySchemaVersion(ctx, cfg)
			slog.Info("database router enabled", "read_replicas", len(cfg.PostgresReadDSNs))
		}
	}

	if !pgConnected {
		if err := db.ConnectPostgres(ctx, cfg.PostgresDSN, cfg.PostgresMaxConn, cfg.PostgresMinConn); err != nil {
			fatalExit("FATAL: PostgreSQL is required but unavailable — refusing to start (check POSTGRES_DSN)", "error", err)
		}
		pgConnected = true
		defer db.ClosePostgres()
		// **Go 侧建库（可选）**：CHIRON_SQL_BOOTSTRAP=1 时先用静态 SQL 建/补 schema，
		// 让网关不再依赖 Alembic（Python）建库。开关关闭时行为不变。
		if bootstrapped, bootErr := db.BootstrapSchema(ctx, db.Pool, func(format string, args ...any) {
			slog.Info(fmt.Sprintf(format, args...), "step", "sql-bootstrap")
		}); bootErr != nil {
			slog.Error("schema bootstrap failed", "error", bootErr, "dir", db.StaticSQLDir())
			if !cfg.AllowSchemaDrift {
				fatalExit("FATAL: schema bootstrap failed — refusing to start", "error", bootErr)
			}
		} else if bootstrapped {
			slog.Info("schema bootstrapped from static SQL", "dir", db.StaticSQLDir())
		}
		drift = verifySchemaVersion(ctx, cfg)
	}

	if !pgConnected {
		fatalExit("FATAL: no PostgreSQL connection was established — refusing to start (check POSTGRES_DSN)")
	}

	if err := db.EnsureDefaultTenant(ctx, db.Pool); err != nil {
		slog.Warn("ensure default tenant failed", "error", err)
	}

	if drift != nil {
		serveSchemaMismatchAndWait(cfg, *drift)
		os.Exit(1)
	}

	applyDBSettingsAfterConnect(ctx, cfg)

	var atomicRedis *db.AtomicRedis
	redisCfg := db.RedisConfig{
		Mode:          cfg.RedisMode,
		Addr:          cfg.RedisAddr,
		Password:      cfg.RedisPassword,
		DB:            cfg.RedisDB,
		Addrs:         cfg.RedisAddrs,
		MasterName:    cfg.RedisMasterName,
		SentinelAddrs: cfg.RedisSentinelAddrs,
		PoolSize:      cfg.RedisPoolSize,
	}
	redisClient, redisErr := db.NewRedisClient(redisCfg)
	if redisErr != nil {
		if !cfg.DegradedMode {
			fatalExit("FATAL: Redis is required but unavailable — refusing to start "+
				"(fix REDIS_ADDR/REDIS_PASSWORD, or set DEGRADED_MODE=true for single-instance development)",
				"error", redisErr)
		}
		slog.Warn("Redis unavailable — degraded mode (no distributed rate limit / session cache / broadcast / audit stream)", "error", redisErr)
	} else {
		atomicRedis = db.NewAtomicRedis(redisClient)
		db.Redis = atomicRedis
		defer atomicRedis.Close()
		slog.Info("redis initialized", "mode", cfg.RedisMode)
	}

	if hydrated, err := api.HydrateProviderKeysets(lifecycleCtx, cfg); err != nil {
		slog.Warn("llm provider keyset hydration failed — engine may see no providers", "error", err)
	} else if hydrated > 0 {
		slog.Info("llm provider keysets ready", "providers", hydrated)
	}

	if db.Redis != nil {
		auditSink := db.NewDefaultAuditSink()
		defer auditSink.Close()
		go func() { _ = db.NewAuditConsumer(db.Redis, auditSink.Handle).Start(lifecycleCtx) }()
		slog.Info("audit consumer started", "stream", "audit:events")
	}
	api.StartAuditLogWorker(lifecycleCtx)

	monitor.Init()

	if cfg.JWTSecret != "" {
		os.Setenv("JWT_SECRET", cfg.JWTSecret)
	}
	auth.InitJWTAuth()
	if !config.ValidateJWTSecret(cfg.JWTSecret) {
		fatalExit("FATAL: JWT_SECRET is weak or not set. Generate a strong secret (32+ chars) and set JWT_SECRET env var")
	}
	slog.Info("auth initialized", "jwt_secret_set", cfg.JWTSecret != "")

	slog.Info("rate limiter configured", "default_rpm", cfg.RateLimitRPM)

	var eventHub *broadcast.Hub
	if db.Redis != nil {
		eventHub = broadcast.NewHub(db.Redis)
	} else {
		eventHub = broadcast.NewHub(nil)
	}
	defer eventHub.Close()

	var pythonClient *engine.PythonClient
	if cfg.PythonEngineAddress != "" {
		var addrs []string
		for _, a := range strings.Split(cfg.PythonEngineAddress, ",") {
			a = strings.TrimSpace(a)
			if a != "" {
				if !strings.HasPrefix(a, "http://") && !strings.HasPrefix(a, "https://") {
					a = "http://" + a
				}
				addrs = append(addrs, a)
			}
		}
		if len(addrs) > 0 {
			pythonClient = engine.NewPythonClientWithTimeout(cfg.PythonEngineTimeout, addrs...)
			pythonClient.SetInternalToken(cfg.InternalToken)
			if cfg.InternalToken == "" {
				fatalExit("FATAL: INTERNAL_TOKEN not set but python engine is configured — refusing to start " +
					"(set INTERNAL_TOKEN env var or remove PYTHON_ENGINE_ADDRESS)")
			}
			if db.Redis != nil {
				engine.StartEngineDiscovery(lifecycleCtx, db.Redis, pythonClient)
			}
			slog.Info("python engine configured", "addresses", addrs)
		}
	} else {
		slog.Warn("no python engine address configured — agent/graph/skill will be unavailable")
	}

	var sessionMgr *session.Manager
	var router http.Handler
	fileStore, err := storage.NewStore(cfg.StorageBackend, cfg.StorageRoot, cfg.S3Endpoint, cfg.S3Bucket, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3UseSSL)
	if err != nil {
		fatalExit("FATAL: file store init failed — refusing to start", "error", err)
	}
	atomicStore := storage.NewAtomicStore(fileStore)
	if cfg.StorageBackend == "local" {
		slog.Warn("storage backend is local — multi-replica deployments must mount a shared volume at this path, or set STORAGE_BACKEND=s3",
			"root", cfg.StorageRoot)
	}
	slog.Info("storage initialized", "backend", cfg.StorageBackend)

	sessionMgr = session.NewManager(db.Pool, db.Redis)
	slog.Info("session manager initialized")

	api.StartBlacklistCleaner(lifecycleCtx)
	api.StartRetentionCleaner(lifecycleCtx, pythonClient)
	api.StartMonitorRollup(lifecycleCtx)
	api.StartBlacklistPubSub(lifecycleCtx)
	api.StartAgentCancelSubscriber(lifecycleCtx)
	api.StartSubagentEventsRelay(lifecycleCtx, eventHub)
	api.StartJobEventsRelay(lifecycleCtx, eventHub)
	api.StartInteractionEventsRelay(lifecycleCtx, eventHub)

	api.StartSessionMapFlusher(lifecycleCtx)

	api.StartSessionMapReconciler(lifecycleCtx)

	api.StartCheckpointGcScheduler(lifecycleCtx, pythonClient)

	if db.GlobalDBManager != nil {
		db.GlobalDBManager.SetTuneInterval(5 * time.Minute)
		db.GlobalDBManager.StartAutoTuner(lifecycleCtx)
		slog.Info("database connection pool auto-tuner started")
	}

	router = api.NewGatewayRouter(lifecycleCtx, cfg, pythonClient, eventHub, sessionMgr, atomicStore, atomicRedis)

	srv := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           router,
		ReadTimeout:       cfg.ReadTimeout,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)

	go func() {
		slog.Info("server listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			done <- syscall.SIGQUIT
			return
		}
	}()

	<-done
	slog.Info("shutting down...")

	const (
		shutdownHTTPGrace   = 10 * time.Second
		shutdownRunsGrace   = 10 * time.Second
		shutdownFlushGrace  = 5 * time.Second
		shutdownAuditGrace  = 2 * time.Second
		shutdownCanvasGrace = shutdownFlushGrace - shutdownAuditGrace
	)

	if eventHub != nil {
		eventHub.BeginDrain()
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownHTTPGrace)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown error", "error", err)
	}

	drainCtx, drainCancel := context.WithTimeout(context.Background(), shutdownRunsGrace)
	defer drainCancel()
	api.DrainInFlightRuns(drainCtx)

	flushCtx, flushCancel := context.WithTimeout(context.Background(), shutdownFlushGrace)
	defer flushCancel()

	auditCtx, auditCancel := context.WithTimeout(flushCtx, shutdownAuditGrace)
	api.DrainAuditLogs(auditCtx)
	auditCancel()

	canvasCtx, canvasCancel := context.WithTimeout(flushCtx, shutdownCanvasGrace)
	api.FlushSessionMap(canvasCtx)
	canvasCancel()

	slog.Info("server stopped")
}

func applyDBSettingsAfterConnect(ctx context.Context, cfg *config.Config) {
	if db.Pool == nil {
		return
	}
	store := settings.New(db.Pool, cfg.AppSecret)

	apply := func(category string, fn func(map[string]interface{})) {
		m, err := store.LoadConfig(ctx, category)
		if err != nil || len(m) == 0 {
			return
		}
		fn(m)
		slog.Info("applied settings from DB", "category", category)
	}

	apply("redis", func(m map[string]interface{}) {
		if v, ok := m["addr"].(string); ok && v != "" {
			cfg.RedisAddr = v
		}
		if v, ok := m["password"].(string); ok {
			cfg.RedisPassword = v
		}
		if v, ok := m["db"].(float64); ok {
			cfg.RedisDB = int(v)
		}
		if v, ok := m["mode"].(string); ok && v != "" {
			cfg.RedisMode = v
		}
	})

	apply("cors", func(m map[string]interface{}) {
		if v, ok := m["origins"].(string); ok && v != "" {
			cfg.CORSOrigins = v
		}
	})

	apply("storage", func(m map[string]interface{}) {
		if v, ok := m["backend"].(string); ok && v != "" {
			cfg.StorageBackend = v
		}
		if v, ok := m["root"].(string); ok && v != "" {
			cfg.StorageRoot = v
		}
	})

	apply("s3", func(m map[string]interface{}) {
		if v, ok := m["endpoint"].(string); ok && v != "" {
			cfg.S3Endpoint = v
		}
		if v, ok := m["bucket"].(string); ok && v != "" {
			cfg.S3Bucket = v
		}
		if v, ok := m["access_key"].(string); ok {
			cfg.S3AccessKey = v
		}
		if v, ok := m["secret_key"].(string); ok {
			cfg.S3SecretKey = v
		}
		if v, ok := m["use_ssl"].(bool); ok {
			cfg.S3UseSSL = v
		}
	})

	apply("agent", func(m map[string]interface{}) {
		if v, ok := m["max_turns"].(float64); ok && v > 0 {
			cfg.AgentDefaultMaxTurns = int(v)
		}
		if v, ok := m["max_tokens"].(float64); ok && v > 0 {
			cfg.AgentMaxOutputTokens = int(v)
		}
		if _, ok := m["context_limit"]; ok {
			slog.Warn("system setting agent.context_limit is deprecated and ignored (M20): " +
				"engine compacts by token budget, not by message count")
		}
	})

	apply("rate_limit", func(m map[string]interface{}) {
		if v, ok := m["global"].(float64); ok && v > 0 {
			cfg.RateLimitGlobal = int(v)
		}
	})

	apply("payment", func(m map[string]interface{}) {
		if v, ok := m["public_base_url"].(string); ok && v != "" {
			cfg.PublicBaseURL = v
		}
		if v, ok := m["alipay_gateway"].(string); ok && v != "" {
			cfg.AlipayGateway = v
		}
	})

	apply("service", func(m map[string]interface{}) {
		if v, ok := m["service_mode"].(bool); ok {
			cfg.ServiceMode = v
		}
		if v, ok := m["bind_host"].(string); ok {
			cfg.BindHost = v
		}
		if v, ok := m["public_base_url"].(string); ok && v != "" {
			cfg.PublicBaseURL = v
			if strings.TrimSpace(os.Getenv("COOKIE_SECURE")) == "" {
				cfg.CookieSecure = strings.HasPrefix(strings.ToLower(v), "https://")
			}
		}
	})
}

func logResourceLayout() {
	roots := config.ResourceRoots()
	migrationsDir := db.MigrationsDir()
	webRoot := config.WebRoot()
	if root := config.ResourcesRoot(); root != "" {
		slog.Info("resource layout",
			"resources_root", root,
			"migrations_dir", migrationsDir,
			"web_root", webRoot,
			"uv", config.UVBin())
		return
	}
	slog.Warn("resource root not resolved; bundled assets (migrations/web/uv) may be missing",
		"searched", strings.Join(roots, string(os.PathListSeparator)),
		"migrations_dir", migrationsDir)
}

func verifySchemaVersion(ctx context.Context, cfg *config.Config) *schemaMismatch {
	expected, actual, match, err := db.CheckSchemaVersion(ctx)
	if err != nil {
		slog.Error("schema version check unavailable",
			"error", err,
			"migrations_dir", db.MigrationsDir(),
			"resources_root", config.ResourcesRoot())
		if cfg.AllowSchemaDrift {
			slog.Warn("ALLOW_SCHEMA_DRIFT=true — continuing although schema cannot be verified")
			return nil
		}
		return &schemaMismatch{Reason: schemaMismatchRevision, Error: err.Error()}
	}
	if match {
		slog.Info("schema version verified", "migration", expected)
		if m := verifyRequiredTables(ctx, cfg, expected, actual); m != nil {
			return m
		}
		warnOnTimezoneMismatch(ctx)
		return nil
	}
	slog.Error("database schema does not match this build",
		"expected_migration", expected, "database_migration", actual,
		"hint", "run `alembic upgrade head` (see requirements-migrate.txt) before starting")
	if cfg.AllowSchemaDrift {
		slog.Warn("ALLOW_SCHEMA_DRIFT=true — continuing despite schema drift")
		return nil
	}
	slog.Error("FATAL: refusing to start on mismatched schema; set ALLOW_SCHEMA_DRIFT=true to bypass "+
		"(serving /healthz diagnostics only)",
		"expected", expected, "actual", actual)
	return &schemaMismatch{Expected: expected, Actual: actual, Reason: schemaMismatchRevision}
}

func warnOnTimezoneMismatch(ctx context.Context) {
	dbOffset, hostOffset, aligned, err := db.CheckTimezoneAlignment(ctx, time.Now())
	if err != nil {
		slog.Debug("timezone diagnostic unavailable", "error", err)
		return
	}
	if aligned {
		return
	}
	slog.Warn("database session timezone differs from host timezone: "+
		"naive timestamp columns will hold MIXED semantics "+
		"(PG now() follows the session timezone, Go time.Now() follows the host), "+
		"so migrating them to timestamptz cannot use a single AT TIME ZONE; "+
		"align the two first (see internal/db/tz_diagnostic.go)",
		"db_offset_seconds", dbOffset, "host_offset_seconds", hostOffset)
}

func verifyRequiredTables(ctx context.Context, cfg *config.Config, expected, actual string) *schemaMismatch {
	missing, err := db.CheckMissingTables(ctx)
	if err != nil {
		slog.Warn("required-table check unavailable", "error", err)
		return nil
	}
	if len(missing) == 0 {
		slog.Info("required tables verified", "count", len(db.RequiredTables))
		return nil
	}
	slog.Error("database is missing required tables",
		"missing", strings.Join(missing, ", "),
		"hint", "run `alembic upgrade head` (see requirements-migrate.txt) before starting")
	if cfg.AllowSchemaDrift {
		slog.Warn("ALLOW_SCHEMA_DRIFT=true — continuing despite missing tables")
		return nil
	}
	slog.Error("FATAL: refusing to start on missing tables; set ALLOW_SCHEMA_DRIFT=true to bypass "+
		"(serving /healthz diagnostics only)",
		"missing", strings.Join(missing, ", "))
	return &schemaMismatch{
		Expected: expected,
		Actual:   actual,
		Reason:   schemaMismatchMissingTables,
		Missing:  missing,
	}
}

func parseLogLevel(level string) slog.Level {
	switch level {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func runGitAskpass(args []string) int {
	prompt := ""
	if len(args) > 0 {
		prompt = strings.ToLower(args[0])
	}
	var value string
	switch {
	case strings.Contains(prompt, "username"):
		value = os.Getenv("CHIRON_GIT_USERNAME")
	case strings.Contains(prompt, "passphrase"):
		value = os.Getenv("CHIRON_GIT_PASSPHRASE")
	default:
		value = os.Getenv("CHIRON_GIT_PASSWORD")
	}
	if value == "" {
		return 1
	}
	fmt.Print(value)
	return 0
}
