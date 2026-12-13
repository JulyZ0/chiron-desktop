package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/im"
	imfactory "github.com/JulyZ0/chiron-desktop/internal/im/factory"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/JulyZ0/chiron-desktop/internal/session"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

func metricsAuthMW(cfg *config.Config, authMW routeMiddleware, h http.HandlerFunc) http.Handler {
	if cfg == nil || cfg.MetricsToken == "" {
		return authMW(RequirePermission(auth.PermAdminRead)(h))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+cfg.MetricsToken)) == 1 {
			h(w, r)
			return
		}
		authMW(RequirePermission(auth.PermAdminRead)(h)).ServeHTTP(w, r)
	})
}

var sessionCancels sync.Map

type sessionCancel struct {
	userID string
	cancel context.CancelFunc
}

type routeMiddleware func(http.Handler) http.Handler

func middlewareChain(h http.Handler, mws ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

func requestIDHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			nano := time.Now().UnixNano()
			for i := range buf {
				buf[i] = byte(nano >> (i * 8))
			}
		}
		id := hex.EncodeToString(buf[:])
		r.Header.Set("X-Request-ID", id)
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r)
	})
}

func isTrustedProxyPeer(remoteAddr string, trustedCIDRs []string) bool {
	if len(trustedCIDRs) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	for _, c := range trustedCIDRs {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil && n.Contains(ip) {
			return true
		}
	}
	return false
}

func realIPHeader(trustedCIDRs []string) func(http.Handler) http.Handler {
	var trusted []*net.IPNet
	for _, c := range trustedCIDRs {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil {
			trusted = append(trusted, n)
		}
	}
	peerTrusted := func(remoteAddr string) bool {
		if len(trusted) == 0 {
			return false
		}
		host, _, err := net.SplitHostPort(remoteAddr)
		if err != nil {
			host = remoteAddr
		}
		ip := net.ParseIP(strings.TrimSpace(host))
		if ip == nil {
			return false
		}
		for _, n := range trusted {
			if n.Contains(ip) {
				return true
			}
		}
		return false
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if peerTrusted(r.RemoteAddr) {
				if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
					if idx := strings.Index(fwd, ","); idx >= 0 {
						r.RemoteAddr = strings.TrimSpace(fwd[:idx])
					} else {
						r.RemoteAddr = strings.TrimSpace(fwd)
					}
				} else if realIP := r.Header.Get("X-Real-IP"); realIP != "" {
					r.RemoteAddr = realIP
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func NewGatewayRouter(
	lifecycleCtx context.Context,
	cfg *config.Config,
	upstreamClient *engine.UpstreamClient,
	eventHub *broadcast.Hub,
	sessionMgr *session.Manager,
	fileStore *storage.AtomicStore,
	atomicRedis *db.AtomicRedis,
) http.Handler {
	mux := http.NewServeMux()

	SetCORSAllowOrigin(cfg.CORSOrigins)

	if eventHub != nil {
		monitor.RegisterExtraStats(func() map[string]interface{} {
			s := eventHub.Stats()
			return map[string]interface{}{
				"sse_publish_enqueued":  s.Enqueued,
				"sse_publish_delivered": s.Delivered,
				"sse_publish_fallback":  s.Fallback,
				"sse_publish_queued":    s.Queued,
			}
		})
	}

	var rlMW func(http.Handler) http.Handler
	var distLimiter *DistributedRateLimiter
	rateLimitRPM := cfg.RateLimitRPM
	if rateLimitRPM <= 0 {
		slog.Warn("RateLimitRPM is 0 or unset, using default 60 RPM")
		rateLimitRPM = 60
	}
	globalLimit := cfg.RateLimitGlobal
	if globalLimit <= 0 {
		globalLimit = rateLimitRPM
	}
	tenantLimit := globalLimit / 10
	if tenantLimit < rateLimitRPM {
		tenantLimit = rateLimitRPM
	}
	if atomicRedis != nil {
		distLimiter = NewDistributedRateLimiter(
			atomicRedis.LoadRaw(),
			globalLimit,
			tenantLimit,
			rateLimitRPM,
		)
		rlMW = DistributedRateLimitMiddleware(distLimiter)
		slog.Info("distributed token-bucket rate limiter enabled",
			"global", globalLimit, "tenant", tenantLimit, "user", rateLimitRPM)
	} else if cfg.RateLimitFailClose {
		rlMW = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && r.Method != http.MethodHead {
					http.Error(w, "rate limiter unavailable (redis down)", http.StatusServiceUnavailable)
					return
				}
				next.ServeHTTP(w, r)
			})
		}
		slog.Warn("Redis unavailable + fail-close enabled: write operations rejected")
	} else {
		rateLimiter := NewRateLimiter(rateLimitRPM)
		rateLimiter.CleanupVisitors(5 * time.Minute)
		rlMW = rateLimiter.Middleware
		slog.Warn("local rate limiter enabled (no Redis); not safe for multi-replica production")
	}

	inputSanitizer := NewInputSanitizer()
	sanitizeMW := SanitizeMiddleware(inputSanitizer)

	publicMW := func(next http.Handler) http.Handler {
		return middlewareChain(next,
			RecoverMiddleware,
			TracingMiddleware,
			LoggingMiddleware,
			SecurityHeadersMiddleware,
			CORSMiddleware(),
			MonitoringMiddleware,
			requestIDHeader,
			realIPHeader(cfg.TrustedProxyCIDRs),
			SanitizeResponseMiddleware,
		)
	}

	projectsRoot := strings.TrimSpace(cfg.ProjectsRoot)
	if projectsRoot == "" && cfg.IsTeamMode() {
		projectsRoot = filepath.Join(cfg.StorageRoot, "projects")
	}
	SetProjectIsolationRoot(projectsRoot)
	if projectsRoot != "" {
		slog.Info("project directory isolation enabled", "root", projectsRoot)
	}

	serviceModeEnabled.Store(cfg.IsTeamMode())
	authenticator := auth.NewAuthenticator(cfg.JWTSecret, cfg.JWTExpiration)
	authHandler := NewAuthHandler(cfg)
	authMW := AuthMiddleware(authenticator)

	if cfg.EmailBloomEnabled {
		emailBloom := newUserEmailBloom(cfg.EmailBloomCapacity, cfg.EmailBloomFPRate)
		authHandler.SetEmailBloomHandler(emailBloom)
		go emailBloom.Warmup(lifecycleCtx, pgBloomQuerier{})
		StartUserEmailBloomSubscriber(lifecycleCtx, emailBloom)
	}

	agentSem := NewSharedSemaphore(atomicRedis, "agent", cfg.AgentMaxConcurrency)
	userSem := NewUserSemaphorePool(atomicRedis, cfg.AgentMaxConcurrencyPerUser)
	if atomicRedis != nil {
		StartDeviceFSRouting(lifecycleCtx, atomicRedis)
	}

	submitHandler := NewSubmitHandler(upstreamClient, sessionMgr, eventHub, cfg)

	// 标题生成 / 上下文压缩都用"当前配置下"的编排器。
	//
	// 这里必须走 localOrchestrator 而不是 llm.BuildFromEnv：桌面版的 key 全在
	// 后台「服务商管理」里，环境变量里没有；只读 env 的构建结果永远是"无 provider"，
	// 标题与压缩就会一直停留在"未启用"。编排器按配置指纹缓存，管理员换 key 后
	// 下一次调用就换成新的（标题回调里每次重新取，不缓存指针）。
	if orchestrator, orchErr := localOrchestrator(context.Background(), cfg.AppSecret); orchErr != nil {
		slog.Info("session title: 本地生成未启用", "reason", orchErr.Error())
	} else {
		if chat, envModelFn, ok := llm.TitleRuntime(orchestrator, nil); ok {
			submitHandler.titleChat = func(callCtx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
				// 每轮取一次：管理员换 key / 改端点后不必重启。
				current, err := localOrchestrator(callCtx, cfg.AppSecret)
				if err != nil || current == nil {
					// 拿不到当前配置就退回启动时那一份，别让标题生成整段消失。
					return chat(callCtx, req)
				}
				return current.Chat(callCtx, req)
			}
			submitHandler.titleModel = func() string {
				if value := envModelFn(); value != "" {
					return value
				}
				return firstEnabledModelName(context.Background())
			}
			slog.Info("session title: 已切到 Go 本地生成")
			// **P7-5 第 0 步：只报告就绪度，不自动切默认。**
			//
			// 为什么不自动切：自检能验证"结构齐备"（编排器对象、工具目录、工作区、
			// 干跑），但**验证不了 provider 真有 key**——编排器对象在无 key 时照样存在，
			// 真正的失败发生在第一次模型调用。自动切会把首启用户的第一次对话变成报错。
			//
			// 所以：默认值仍由 `CHIRON_GO_AGENT_LOOP` 控制；启动时把自检结论写进日志，
			// 让运维/用户在切换前有可读的依据。
			submitHandler.LogAgentLoopReadiness("")
		}
		// 上下文压缩：同源（一个模型调用 + 字符串处理）。模型名缺失时
		// CondenseSummarizer 返回 nil，压缩保持走抽取式实现。
		if summarizer := llm.CondenseSummarizer(orchestrator, submitHandler.titleModel); summarizer != nil {
			SetLocalCondense(summarizer)
			slog.Info("context condense: 已切到 Go 本地压缩")
		}
	}

	pluginHandler := NewPluginHandler(cfg, authenticator, upstreamClient)
	zcodePluginsHandler := NewZcodePluginsHandler()

	searchHandler := NewSearchHandler()

	conversationHandler := NewConversationHandler(authenticator, sessionMgr, upstreamClient)
	shareHandler := NewShareHandler(authenticator, sessionMgr, cfg)
	planHandler := NewPlanHandler(db.Redis, sessionMgr)

	toolHandler := NewToolHandler(upstreamClient, authenticator)

	systemHandler := NewSystemHandlerWithEngine(upstreamClient)

	mediaHandler := NewMediaHandler(fileStore, authenticator)
	mediaHandler.SetMediaRoot(cfg.StorageRoot + "/media")

	uploadHandler := NewUploadHandler(authenticator, cfg.StorageRoot, fileStore)
	uploadHandler.RegisterRoutes(mux, authMW, rlMW)

	mux.Handle("GET /v1/models", authMW(rlMW(ListUserModels(cfg.AppSecret))))

	onboardingHandler := NewOnboardingHandler()

	apiKeyHandler := NewAPIKeyHandler()

	var settingsStore *settings.Store
	if db.Pool != nil {
		settingsStore = settings.New(db.Pool, cfg.AppSecret)
	}
	applyStorageFromSettings(context.Background(), settingsStore, fileStore)

	StartSettingsSubscriber(lifecycleCtx, atomicRedis, distLimiter, settingsStore, fileStore)

	isolationHandler := NewIsolationHandler(upstreamClient, settingsStore)
	isolationHandler.RegisterRoutes(mux, authMW, rlMW)
	searchSettingsHandler := NewSearchSettingsHandler(settingsStore)
	searchSettingsHandler.RegisterRoutes(mux, authMW, rlMW)
	SetShadowUpstreamClient(upstreamClient)

	skillHandler := NewSkillHandler(upstreamClient)

	var traceHandler *TraceHandler
	if atomicRedis != nil {
		traceHandler = NewTraceHandler(atomicRedis.LoadRaw())
	}

	var kbRateRedis db.RedisClient
	if atomicRedis != nil {
		kbRateRedis = atomicRedis.LoadRaw()
	}
	kbRateLimiter := NewTenantRateLimiter(kbRateRedis, 50, 100)
	kbRateMW := kbRateLimiter.Middleware

	adminHandler := NewAdminHandler(cfg, authenticator, fileStore, atomicRedis, upstreamClient)
	adminHandler.rateLimiter = distLimiter
	adminHandler.appSecret = cfg.AppSecret
	adminHandler.settingsStore = settingsStore
	// 本地知识库服务是**本进程拉起的子进程**：挂到 lifecycleCtx 上，
	// 应用退出（或网关收到 SIGTERM）时一起杀掉，不留孤儿占端口。
	adminHandler.WatchKnowledgeLocalService(lifecycleCtx)

	registerPublicEndpoints(mux, authMW, rlMW, publicMW, searchHandler, shareHandler, systemHandler, mediaHandler, cfg, fileStore)
	registerAgentRoutes(mux, authMW, rlMW, publicMW, sanitizeMW, submitHandler, agentSem, userSem, eventHub, sessionMgr, authenticator, cfg.AgentSubmitTimeout, upstreamClient, atomicRedis)

	mux.Handle("POST /v1/conversations/{id}/fork", authMW(rlMW(ForkConversationHandler(sessionMgr))))
	mux.Handle("POST /v1/conversations/{id}/branch", authMW(rlMW(BranchConversationHandler(sessionMgr, upstreamClient))))
	mux.Handle("POST /v1/conversations/{id}/branch/retry", authMW(rlMW(BranchRetryHandler(sessionMgr, upstreamClient))))
	registerAuthRoutes(mux, authHandler, authMW, rlMW)

	registerSystemRoutes(mux, authMW, rlMW, sanitizeMW, toolHandler, systemHandler, traceHandler, upstreamClient, NewRuntimeHandler())
	mux.Handle("GET /v1/activities", authMW(rlMW(http.HandlerFunc(handleActivities))))
	NewNotificationHandler().RegisterRoutes(mux, authMW, rlMW)
	registerConversationRoutes(mux, conversationHandler, shareHandler, planHandler, authMW, rlMW)
	registerMediaRoutes(mux, mediaHandler, authMW, rlMW, cfg.StorageRoot)
	registerPluginRoutes(mux, pluginHandler, authMW, rlMW)
	zcodePluginsHandler.RegisterRoutes(mux, authMW, rlMW)
	onboardingHandler.RegisterRoutes(mux, authMW, rlMW)
	apiKeyHandler.RegisterRoutes(mux, authMW, rlMW)
	gitCredHandler := NewGitCredentialHandler(cfg.AppSecret)
	gitCredHandler.RegisterRoutes(mux, authMW, rlMW)
	NewProjectGitDeliveryHandler(gitCredHandler, upstreamClient).RegisterRoutes(mux, authMW, rlMW)
	registerProxyRoutes(mux, authMW, rlMW, kbRateMW, upstreamClient, userSem, fileStore)
	registerDesktopRoutes(mux, authMW, rlMW, upstreamClient)
	mux.Handle("POST /v1/audio/transcribe", authMW(rlMW(AudioTranscribeHandler(upstreamClient))))
	mux.Handle("GET /v1/audio/availability", authMW(rlMW(AudioAvailabilityHandler(upstreamClient))))
	registerOpenAICompatRoutes(mux, authMW, rlMW, upstreamClient)

	agentHandler := NewAgentHandler(authenticator, upstreamClient, agentSem)
	mux.Handle("GET /v1/agents", authMW(rlMW(http.HandlerFunc(agentHandler.List))))
	mux.Handle("POST /v1/agents", authMW(rlMW(http.HandlerFunc(agentHandler.Create))))
	mux.Handle("GET /v1/agents/{id}", authMW(rlMW(http.HandlerFunc(agentHandler.Get))))
	mux.Handle("PUT /v1/agents/{id}", authMW(rlMW(http.HandlerFunc(agentHandler.Update))))
	mux.Handle("DELETE /v1/agents/{id}", authMW(rlMW(http.HandlerFunc(agentHandler.Delete))))
	mux.Handle("PUT /v1/agents/{id}/visibility", authMW(rlMW(http.HandlerFunc(agentHandler.SetVisibility))))
	mux.Handle("POST /v1/agents/{id}/run", authMW(rlMW(http.HandlerFunc(agentHandler.Run))))
	mux.Handle("GET /v1/agents/sessions", authMW(rlMW(http.HandlerFunc(agentHandler.ListSessions))))
	mux.Handle("GET /v1/agents/sessions/{id}", authMW(rlMW(http.HandlerFunc(agentHandler.GetSession))))

	superagentHandler := NewSuperagentHandler(upstreamClient)
	superagentHandler.RegisterRoutes(mux, authMW, rlMW)

	sessionRuntimeHandler := NewSessionRuntimeHandler(db.Redis, sessionMgr)
	mux.Handle("GET /v1/sessions/{session_id}/runtime", authMW(rlMW(http.HandlerFunc(sessionRuntimeHandler.GetRuntime))))
	mux.Handle("PUT /v1/sessions/{session_id}/runtime", authMW(rlMW(http.HandlerFunc(sessionRuntimeHandler.PutRuntime))))
	mux.Handle("GET /v1/sessions/{session_id}/metrics", authMW(rlMW(http.HandlerFunc(sessionRuntimeHandler.GetMetrics))))

	mux.Handle("GET /v1/billing/usage", authMW(rlMW(http.HandlerFunc(GetUsage))))
	mux.Handle("GET /v1/billing/usage/export.csv", authMW(rlMW(http.HandlerFunc(ExportUsageCSV))))
	mux.Handle("POST /v1/billing/backfill-provider", authMW(rlMW(http.HandlerFunc(BackfillUsageProvider))))
	mux.Handle("GET /v1/billing/prices", authMW(rlMW(http.HandlerFunc(ListModelPrices))))
	mux.Handle("GET /v1/billing/routing-suggestions", authMW(rlMW(http.HandlerFunc(GetRoutingSuggestions))))
	mux.Handle("POST /v1/agents/dispatch", authMW(rlMW(sanitizeMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if upstreamClient == nil {
			InternalError(w, "python engine not available")
			return
		}
		var body map[string]interface{}
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, "invalid request")
			return
		}
		if claims := auth.GetClaims(r.Context()); claims != nil {
			body["tenant_id"] = claims.TenantID
			body["user_id"] = claims.UserID
		}
		var resp map[string]interface{}
		if err := upstreamClient.PostJSON(r.Context(), "/v1/agents/dispatch", body, &resp); err != nil {
			InternalError(w, "python agent dispatch failed")
			return
		}
		OK(w, resp)
	})))))

	skillHandler.RegisterRoutes(mux, authMW, rlMW, sanitizeMW)

	marketSvc := newMarketService(cfg, upstreamClient, settingsStore)
	marketHandler := NewMarketHandler(marketSvc)
	marketHandler.RegisterRoutes(mux, authMW, rlMW)

	NewMarketInstallHandler(marketSvc, upstreamClient, pluginHandler, cfg, fileStore).
		RegisterRoutes(mux, authMW, rlMW)

	registerAdminRoutes(mux, authMW, rlMW, adminHandler, upstreamClient)

	if cfg != nil {
		webRoot := strings.TrimSpace(cfg.WebRoot)
		if webRoot == "" {
			webRoot = config.WebRoot()
		}
		mountSPA(mux, webRoot)
	}

	if db.Pool != nil && eventHub != nil {
		imStore := im.NewStore(db.GlobalDBManager, settings.New(db.Pool, cfg.AppSecret))
		imAPI := func(conn im.Connection) (im.API, error) {
			email, role, err := imStore.UserIdentity(context.Background(), conn.UserID)
			if err != nil {
				return nil, err
			}
			return im.NewLocalAPI(mux, authenticator, conn.UserID, email, role, conn.TenantID), nil
		}
		imRuntime := im.NewRuntime(im.RuntimeConfig{
			Store: imStore, Hub: eventHub, Adapter: imfactory.Adapter(cfg.DataDir), API: imAPI,
			Logger: slog.Default(),
		})
		NewIMHandler(imStore, imRuntime, cfg.DataDir).RegisterRoutes(mux, authMW, rlMW)
		imRuntime.Start(lifecycleCtx)
		go func() {
			<-lifecycleCtx.Done()
			imRuntime.StopAll()
		}()
	}

	return publicMW(mux)
}
