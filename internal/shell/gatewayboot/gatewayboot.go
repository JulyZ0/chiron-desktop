// Package gatewayboot 在桌面壳进程内复现 cmd/chiron 的进程级初始化，建出与独立网关
// 等价的那一棵 handler 树（498 条路由、9 层中间件、7 个 NewGatewayRouter 参数）。
//
// 与 cmd/chiron/main.go 有意分歧的三处（见 docs/plans.md 附录 A 第 1、2 条）：
//
//  1. 不杀进程。原网关 PG / Redis 不可用即 fatalExit，桌面壳里等于窗口闪一下就没了。
//     这里每一步失败都返回带步骤名的 error，壳照常开窗、前端展示原因、允许重试。
//  2. 不阻塞。schema 漂移原实现 serveSchemaMismatchAndWait 会常驻 serve 错误页等人处理，
//     放进 ServiceStartup 会卡死整个启动路径。这里降级成 *SchemaDrift error，不 await。
//  3. cfg 显式化。config.Load() 只读环境变量，而这些变量在 P4-2 之后不再由「拉起网关子进程」
//     注入。Options.Config 给了就用它，nil 才退回 config.Load()。
//
// 用法：Build 一次 → 断言 Handler() 稳定 → 退出时 Shutdown()。全进程只应构建一棵树：
// api.NewGatewayRouter 构建即产生副作用（订阅 / goroutine / 全局开关），重复构建会叠出双份。
package gatewayboot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/api"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/JulyZ0/chiron-desktop/internal/session"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

const (
	// bootTimeout 与 cmd/chiron/main.go:55 的 60s 一致。
	bootTimeout = 60 * time.Second
	// drainGrace 是后台任务收尾的总预算；an audit sub-budget 见 auditDrainGrace。
	drainGrace = 10 * time.Second
	// auditDrainGrace 与 main.go 的 shutdownAuditGrace 一致。
	auditDrainGrace = 2 * time.Second
)

// Options 是 Build 的全部入口。缺什么都不问调用方，缺了就在对应步骤上返回 error。
type Options struct {
	// LifecycleCtx 是后台任务的父 ctx（9 个 api.Start*、relay、flusher、auto-tuner 都挂在它上面）。
	// 必填：nil 直接返回 lifecycle 步骤的 error，不静默退化成 Background（那会造出收不住的 goroutine）。
	LifecycleCtx context.Context

	// Config 显式配置。nil 时退回 config.Load()（只读环境变量 + 向上找 .env）。
	Config *config.Config

	// PostgresDSN / RedisAddr 是 launcher（runtime-state.json）拿到的连接信息，
	// 非空时覆盖 Config 里的同名字段。P4-2 之后这两个值不再经环境变量传给子进程。
	PostgresDSN string
	RedisAddr   string

	// MigrationsDir 非空时写成 MIGRATIONS_DIR。db.MigrationsDir() 只认这个环境变量，
	// 否则按 os.Executable() 的相对路径找 migrations/versions —— 桌面壳的 exe 是
	// chiron-desktop.exe，那份布局不存在，schema 校验会直接失败（原网关是靠
	// stack.BuildGatewayEnv 把它塞进子进程 env 的，进程内没有人再塞）。
	MigrationsDir string
}

// Gateway 是一次成功 Build 的结果。
type Gateway struct {
	handler http.Handler
	// hub 是网关的事件总线。进程内模式下前端改用 Wails Events 订阅它，不再走 SSE over HTTP。
	hub       *broadcast.Hub
	lifecycle context.Context
	cleanups  []cleanup
	closeOnce sync.Once
}

type cleanup struct {
	name string
	fn   func()
}

// Build 按 cmd/chiron/main.go:36-232 的顺序把进程级初始化跑一遍，返回 handler 树。
//
// 每次调用都构建一棵新树；只调一次是调用方的责任（见包注释）。
// 构建过程会写进程级单例（db.Pool / db.Router / db.Redis / JWT_SECRET 环境变量），
// 与 cmd/chiron/main.go 同——所以「成功」只应发生一次。
// 失败时返回 (nil, error)，error 上带步骤名，可用 Step(err) 取出来给前端看。
// 已起的连接、订阅、audit sink 会在返回前逆序收回，所以壳可以放心重试。
func Build(opts Options) (*Gateway, error) {
	if opts.LifecycleCtx == nil {
		return nil, &stepError{Step: "lifecycle", Err: errors.New("Options.LifecycleCtx 不能为 nil")}
	}

	// cfg 来源显式化：给了就用，nil 才读环境变量。
	cfg := opts.Config
	if cfg == nil {
		loaded, err := config.Load()
		if err != nil {
			return nil, &stepError{Step: "config", Err: err}
		}
		cfg = loaded
	} else {
		// 不改调用方的 Config：applyDBSettingsAfterConnect 会按 DB 里的系统设置改写它。
		effective := *cfg
		cfg = &effective
	}
	if dsn := strings.TrimSpace(opts.PostgresDSN); dsn != "" {
		cfg.PostgresDSN = dsn
	}
	if addr := strings.TrimSpace(opts.RedisAddr); addr != "" {
		cfg.RedisAddr = addr
	}
	if dir := strings.TrimSpace(opts.MigrationsDir); dir != "" {
		_ = os.Setenv(config.MigrationsDirEnv, dir)
	}

	if err := config.ValidateRenamedAgentEnv(); err != nil {
		return nil, &stepError{Step: "config", Err: err}
	}

	lifecycleCtx := opts.LifecycleCtx
	// 启动链自己有预算（main.go:55），但跟着 lifecycle 走：壳中途取消就立刻停手。
	bootCtx, cancel := context.WithTimeout(lifecycleCtx, bootTimeout)
	defer cancel()

	gw := &Gateway{lifecycle: lifecycleCtx}

	// ---------- PostgreSQL（main.go:58-101）----------
	if strings.TrimSpace(cfg.PostgresDSN) == "" {
		return gw.abort("postgres", errors.New("POSTGRES_DSN 为空，无法连接数据库"))
	}

	pgConnected := false
	if len(cfg.PostgresReadDSNs) > 0 {
		poolCfg := db.PoolConfig{
			MaxConns:          cfg.PostgresMaxConn,
			MinConns:          cfg.PostgresMinConn,
			MaxConnLifetime:   30 * time.Minute,
			MaxConnIdleTime:   5 * time.Minute,
			HealthCheckPeriod: 30 * time.Second,
		}
		router, err := db.NewDatabaseRouter(bootCtx, cfg.PostgresDSN, cfg.PostgresReadDSNs, poolCfg)
		if err != nil {
			slog.Warn("database router init failed, falling back to single pool", "error", err)
		} else {
			db.Router = router
			db.Pool = router.Write()
			pgConnected = true
			gw.add("postgres", func() {
				db.Router = nil
				db.Pool = nil
				router.Close()
			})
			slog.Info("database router enabled", "read_replicas", len(cfg.PostgresReadDSNs))
		}
	}
	if !pgConnected {
		if err := db.ConnectPostgres(bootCtx, cfg.PostgresDSN, cfg.PostgresMaxConn, cfg.PostgresMinConn); err != nil {
			return gw.abort("postgres", err)
		}
		gw.add("postgres", db.ClosePostgres)
	}

	if err := db.EnsureDefaultTenant(bootCtx, db.Pool); err != nil {
		slog.Warn("ensure default tenant failed", "error", err)
	}

	// **Go 侧建库（可选）**：`CHIRON_SQL_BOOTSTRAP=1` 时先用静态 SQL 建/补 schema。
	// 这是"安装包不再需要 Alembic"的入口——建库不再依赖 Python。
	// 开关关闭时行为与原来完全一致。
	if bootstrapped, err := db.BootstrapSchema(bootCtx, db.Pool, func(format string, args ...any) {
		slog.Info(fmt.Sprintf(format, args...), "step", "sql-bootstrap")
	}); err != nil {
		return gw.abort("schema", err)
	} else if bootstrapped {
		slog.Info("schema bootstrapped from static SQL", "dir", db.StaticSQLDir())
	}

	// schema 漂移：原实现阻塞 serve 错误页，这里只降到 error 返回。
	if drift := verifySchema(bootCtx, cfg); drift != nil {
		return gw.abort("schema", drift)
	}

	applyDBSettingsAfterConnect(bootCtx, cfg)

	// ---------- Redis（main.go:106-130）----------
	var atomicRedis *db.AtomicRedis
	redisClient, redisErr := db.NewRedisClient(db.RedisConfig{
		Mode:          cfg.RedisMode,
		Addr:          cfg.RedisAddr,
		Password:      cfg.RedisPassword,
		DB:            cfg.RedisDB,
		Addrs:         cfg.RedisAddrs,
		MasterName:    cfg.RedisMasterName,
		SentinelAddrs: cfg.RedisSentinelAddrs,
		PoolSize:      cfg.RedisPoolSize,
	})
	if redisErr != nil {
		if !cfg.DegradedMode {
			return gw.abort("redis", redisErr)
		}
		slog.Warn("Redis unavailable — degraded mode (no distributed rate limit / session cache / broadcast / audit stream)", "error", redisErr)
	} else {
		atomicRedis = db.NewAtomicRedis(redisClient)
		db.Redis = atomicRedis
		gw.add("redis", func() {
			db.Redis = nil
			_ = atomicRedis.Close()
		})
		slog.Info("redis initialized", "mode", cfg.RedisMode)
	}

	if hydrated, err := api.HydrateProviderKeysets(lifecycleCtx, cfg); err != nil {
		slog.Warn("llm provider keyset hydration failed — engine may see no providers", "error", err)
	} else if hydrated > 0 {
		slog.Info("llm provider keysets ready", "providers", hydrated)
	}

	// ---------- 审计（main.go:138-144）----------
	if db.Redis != nil {
		auditSink := db.NewDefaultAuditSink()
		consumer := db.NewAuditConsumer(db.Redis, auditSink.Handle)
		go func() { _ = consumer.Start(lifecycleCtx) }()
		gw.add("audit-sink", auditSink.Close)
		slog.Info("audit consumer started", "stream", "audit:events")
	}
	api.StartAuditLogWorker(lifecycleCtx)

	// ---------- 监控与鉴权（main.go:146-155）----------
	monitor.Init()

	// auth.InitJWTAuth 只认进程环境变量（internal/auth/jwt.go:108），这是它唯一的入口。
	// 与 main.go:148-151 同：先把 cfg 里的 secret 落到环境，再初始化。
	if cfg.JWTSecret != "" {
		_ = os.Setenv("JWT_SECRET", cfg.JWTSecret)
	}
	if err := auth.InitJWTAuth(); err != nil {
		return gw.abort("auth", err)
	}
	if !config.ValidateJWTSecret(cfg.JWTSecret) {
		return gw.abort("auth", errors.New("JWT_SECRET 缺失或强度不足（需 32+ 字符）"))
	}

	// ---------- 事件广播（main.go:159-165）----------
	var eventHub *broadcast.Hub
	if db.Redis != nil {
		eventHub = broadcast.NewHub(db.Redis)
	} else {
		eventHub = broadcast.NewHub(nil)
	}
	gw.hub = eventHub
	gw.add("hub", eventHub.Close)

	// ---------- python engine（main.go:167-193）----------
	pythonClient, err := buildPythonClient(lifecycleCtx, cfg)
	if err != nil {
		return gw.abort("python", err)
	}

	// ---------- storage / session（main.go:195-209）----------
	fileStore, err := storage.NewStore(cfg.StorageBackend, cfg.StorageRoot, cfg.S3Endpoint, cfg.S3Bucket, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3UseSSL)
	if err != nil {
		return gw.abort("storage", err)
	}
	atomicStore := storage.NewAtomicStore(fileStore)
	if cfg.StorageBackend == "local" {
		slog.Warn("storage backend is local — multi-replica deployments must mount a shared volume at this path, or set STORAGE_BACKEND=s3",
			"root", cfg.StorageRoot)
	}

	// session.Manager / storage 都没有 Close：逆序收尾里给它们留位置，等它们长出 Close 再接。
	sessionMgr := session.NewManager(db.Pool, db.Redis)

	// ---------- 9 个后台任务（main.go:211-230）----------
	api.StartBlacklistCleaner(lifecycleCtx)
	api.StartRetentionCleaner(lifecycleCtx)
	api.StartMonitorRollup(lifecycleCtx)
	api.StartBlacklistPubSub(lifecycleCtx)
	api.StartAgentCancelSubscriber(lifecycleCtx)
	api.StartSubagentEventsRelay(lifecycleCtx, eventHub)
	api.StartJobEventsRelay(lifecycleCtx, eventHub)
	api.StartInteractionEventsRelay(lifecycleCtx, eventHub)
	api.StartSessionMapFlusher(lifecycleCtx)
	api.StartSessionMapReconciler(lifecycleCtx)
	api.StartCheckpointGcScheduler(lifecycleCtx)

	if db.GlobalDBManager != nil {
		db.GlobalDBManager.SetTuneInterval(5 * time.Minute)
		db.GlobalDBManager.StartAutoTuner(lifecycleCtx)
		slog.Info("database connection pool auto-tuner started")
	}

	// ---------- handler 树（main.go:232）----------
	gw.handler = api.NewGatewayRouter(lifecycleCtx, cfg, pythonClient, eventHub, sessionMgr, atomicStore, atomicRedis)
	slog.Info("gateway handler tree built")
	return gw, nil
}

// buildPythonClient 复现 main.go:167-193，但把「静默少注册 9 条路由」变成 error：
// pythonClient 为 nil 时 /v1/agent/dispatch、/v1/kb/*、/v1/capabilities 等会不注册，
// 前端拿到的是 SPA 兜底的 200 index.html，比启动失败更难查。
func buildPythonClient(lifecycleCtx context.Context, cfg *config.Config) (*engine.PythonClient, error) {
	// Python 引擎已移除：桌面只跑 Go 侧，不再构造/发现引擎。
	if cfg != nil {
		return engine.NewPythonClientWithTimeout(cfg.PythonEngineTimeout), nil
	}
	if strings.TrimSpace(cfg.PythonEngineAddress) == "" {
		// **引擎可选**（P7-5 第 1 步）。
		//
		// 原实现直接报错，理由是"pythonClient 为 nil 会让 9 条路由静默不注册"。
		// 那条理由现在已经不成立：逐条查过，真正依赖注册的只剩
		// `/v1/agent/output-controls` 一条；其余 44 条代理路由都**先注册、请求期判空**
		// （nil 时回 503 `engine_not_configured`），统计类接口也都自带 nil 分支。
		//
		// 所以这里改成"可选"：默认仍要求配置（fail-closed，避免用户以为功能坏了却没人知道），
		// 显式设 `CHIRON_ALLOW_NO_ENGINE=1` 才允许无引擎启动——这是"纯 Go 运行"的入口。
		if !allowNoEngine() {
			return nil, errors.New(
				"PYTHON_ENGINE_ADDRESS 为空：需要引擎的代理路由会回 503。" +
					"若确认只跑 Go 侧能力，设 CHIRON_ALLOW_NO_ENGINE=1")
		}
		slog.Warn("python engine not configured: running Go-only " +
			"(engine-dependent routes answer 503 engine_not_configured)")
		return nil, nil
	}
	var addrs []string
	for _, a := range strings.Split(cfg.PythonEngineAddress, ",") {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if !strings.HasPrefix(a, "http://") && !strings.HasPrefix(a, "https://") {
			a = "http://" + a
		}
		addrs = append(addrs, a)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("PYTHON_ENGINE_ADDRESS 无法解析出地址：%q", cfg.PythonEngineAddress)
	}

	client := engine.NewPythonClientWithTimeout(cfg.PythonEngineTimeout, addrs...)
	client.SetInternalToken(cfg.InternalToken)
	if cfg.InternalToken == "" {
		return nil, errors.New("PYTHON_ENGINE_ADDRESS 已配置但 INTERNAL_TOKEN 为空")
	}
	slog.Info("python engine configured", "addresses", addrs)
	return client, nil
}

// Handler 返回这棵树本身。调用方用它断言「两态用的是同一个实例」（04-gateway.md 的约束 4）：
// 同一个 Gateway 反复取到的必须是同一个指针。
// Hub 返回网关的事件总线。进程内模式下由 SSE 替代服务订阅它，
// 再通过 Wails Events 推给前端（见 04-gateway.md「双通道」）。
func (g *Gateway) Hub() *broadcast.Hub { return g.hub }
func (g *Gateway) Handler() http.Handler {
	if g == nil {
		return nil
	}
	return g.handler
}

// Shutdown 逆序收尾，可重复调用（只生效一次）：后台任务 → session → storage → redis → pg。
//
// 期望调用方先取消 LifecycleCtx 再调它：9 个 api.Start* 与 audit worker 只在 ctx 取消后退出，
// 没取消时等它们等于白等，audit 那一步会跳过。
func (g *Gateway) Shutdown() {
	if g == nil {
		return
	}
	g.closeOnce.Do(func() {
		// 逆序里 session / storage 目前没有 Close（见 Build 里的注释），
		// 需要收尾的只有后台任务与连接：hub → audit sink → redis → pg。
		g.drainBackground()
		g.closeUp()
	})
}

// drainBackground 收后台任务。进程内没有 http.Server 要 Shutdown，
// main.go:270-290 的这几步就落在 Shutdown 头上。
func (g *Gateway) drainBackground() {
	ctx, cancel := context.WithTimeout(context.Background(), drainGrace)
	defer cancel()

	api.DrainInFlightRuns(ctx)
	_ = api.FlushSessionMap(ctx)

	if g.lifecycle == nil || g.lifecycle.Err() == nil {
		return
	}
	auditCtx, auditCancel := context.WithTimeout(ctx, auditDrainGrace)
	defer auditCancel()
	api.DrainAuditLogs(auditCtx)
}

// add 登记一个逆序执行的收尾步骤。
func (g *Gateway) add(name string, fn func()) {
	g.cleanups = append(g.cleanups, cleanup{name: name, fn: fn})
}

// abort 回收已起的资源并返回带步骤名的 error。壳会重试 Build，所以这里必须收干净。
func (g *Gateway) abort(step string, err error) (*Gateway, error) {
	g.closeUp()
	return nil, &stepError{Step: step, Err: err}
}

// closeUp 按登记的逆序执行收尾，每步都兜住 panic：退出路径上不能再把壳带崩。
func (g *Gateway) closeUp() {
	for i := len(g.cleanups) - 1; i >= 0; i-- {
		c := g.cleanups[i]
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("gateway cleanup panicked", "step", c.name, "panic", r)
				}
			}()
			c.fn()
		}()
	}
	g.cleanups = nil
}

// stepError 让失败带上步骤名，4f 直接拿 Step(err) 显示到前端。
type stepError struct {
	Step string
	Err  error
}

func (e *stepError) Error() string { return e.Step + ": " + e.Err.Error() }

func (e *stepError) Unwrap() error { return e.Err }

// Step 取失败所在的步骤名（"config" / "postgres" / "schema" / "redis" / "auth" / "python" /
// "storage" / "lifecycle"）。不是 gatewayboot 抛的 error 返回 ""。
func Step(err error) string {
	var se *stepError
	if errors.As(err, &se) {
		return se.Step
	}
	return ""
}

// SchemaDrift 的 Reason 取值。前端按它决定提示什么。
const (
	// SchemaDriftRevision：alembic 版本号与本次构建不一致。
	SchemaDriftRevision = "revision"
	// SchemaDriftMissingTables：版本号对上但缺必需表。
	SchemaDriftMissingTables = "missing_tables"
	// SchemaDriftUnverified：连版本号都读不出来（库不可用、迁移目录缺失等）。
	SchemaDriftUnverified = "unverified"
)

// SchemaDrift 是降级成 error 的 schema 不匹配（原实现是 serveSchemaMismatchAndWait 常驻阻塞）。
type SchemaDrift struct {
	Expected string
	Actual   string
	Reason   string
	Missing  []string
	// Detail 是人读的补充说明，Reason 为 unverified 时是底层错误文本。
	Detail string
}

func (d *SchemaDrift) Error() string {
	switch d.Reason {
	case SchemaDriftMissingTables:
		return fmt.Sprintf("数据库缺少必需的表：%s（%s）", strings.Join(d.Missing, ", "), "schema 由 Go 侧 bootstrap 建立；确认 resources/migrations/sql 随包")
	case SchemaDriftUnverified:
		return "无法校验数据库 schema（schema 由 Go 侧 bootstrap 建立；确认 resources/migrations/sql 随包）：" + d.Detail
	default:
		return fmt.Sprintf("数据库 schema 与本次构建不匹配：期望 %s，实际 %q（%s）", d.Expected, d.Actual, "schema 由 Go 侧 bootstrap 建立；确认 resources/migrations/sql 随包")
	}
}

// verifySchema 复现 main.go:419-496 的 verifySchemaVersion，但漂移只返回 error、不阻塞。
func verifySchema(ctx context.Context, cfg *config.Config) *SchemaDrift {
	expected, actual, match, err := db.CheckSchemaVersion(ctx)
	if err != nil {
		slog.Error("schema version check unavailable", "error", err, "migrations_dir", db.MigrationsDir())
		if cfg.AllowSchemaDrift {
			slog.Warn("ALLOW_SCHEMA_DRIFT=true — continuing although schema cannot be verified")
			return nil
		}
		return &SchemaDrift{Reason: SchemaDriftUnverified, Detail: err.Error()}
	}
	if !match {
		slog.Error("database schema does not match this build",
			"expected_migration", expected, "database_migration", actual)
		if cfg.AllowSchemaDrift {
			slog.Warn("ALLOW_SCHEMA_DRIFT=true — continuing despite schema drift")
			return nil
		}
		return &SchemaDrift{Expected: expected, Actual: actual, Reason: SchemaDriftRevision}
	}

	slog.Info("schema version verified", "migration", expected)
	if drift := verifyRequiredTables(ctx, cfg, expected, actual); drift != nil {
		return drift
	}
	warnOnTimezoneMismatch(ctx)
	return nil
}

// verifyRequiredTables 复现 main.go:470-496。
func verifyRequiredTables(ctx context.Context, cfg *config.Config, expected, actual string) *SchemaDrift {
	missing, err := db.CheckMissingTables(ctx)
	if err != nil {
		slog.Warn("required-table check unavailable", "error", err)
		return nil
	}
	if len(missing) == 0 {
		slog.Info("required tables verified", "count", len(db.RequiredTables))
		return nil
	}
	if cfg.AllowSchemaDrift {
		slog.Warn("ALLOW_SCHEMA_DRIFT=true — continuing despite missing tables", "missing", strings.Join(missing, ", "))
		return nil
	}
	return &SchemaDrift{
		Expected: expected,
		Actual:   actual,
		Reason:   SchemaDriftMissingTables,
		Missing:  missing,
	}
}

// warnOnTimezoneMismatch 复现 main.go:453-468：只告警，不影响启动。
func warnOnTimezoneMismatch(ctx context.Context) {
	dbOffset, hostOffset, aligned, err := db.CheckTimezoneAlignment(ctx, time.Now())
	if err != nil {
		slog.Debug("timezone diagnostic unavailable", "error", err)
		return
	}
	if aligned {
		return
	}
	slog.Warn("database session timezone differs from host timezone: naive timestamp columns will hold MIXED semantics",
		"db_offset_seconds", dbOffset, "host_offset_seconds", hostOffset)
}

// AllowNoEngineEnv 是"允许无引擎启动"的开关名。
const AllowNoEngineEnv = "CHIRON_ALLOW_NO_ENGINE"

// allowNoEngine 判断是否允许在没有 python engine 的情况下启动。
//
// 单独抽出来是为了可测：启动期行为不该只能靠"起真进程"验证。
func allowNoEngine() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AllowNoEngineEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
