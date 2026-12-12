package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

const webhookStreamName = "webhook:events"

type QueueStats struct {
	StreamKey       string      `json:"stream_key"`
	TaskQueueLength int64       `json:"task_queue_length"`
	VIPQueueLength  int64       `json:"vip_queue_length"`
	Groups          int         `json:"groups"`
	Consumers       int         `json:"consumers"`
	Lag             int64       `json:"lag"`
	ThroughputQPS   float64     `json:"throughput_qps"`
	ActiveRequests  int64       `json:"active_requests"`
	WaitingTasks    []QueueTask `json:"waiting_tasks"`
}

type QueueTask struct {
	TaskID   string `json:"task_id"`
	UserID   string `json:"user_id"`
	Content  string `json:"content"`
	QueuedAt string `json:"queued_at"`
	Position int    `json:"position"`
	IsVIP    bool   `json:"is_vip"`
}

func (h *AdminHandler) GetQueueStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := db.RedisKey(webhookStreamName)
	stats := QueueStats{
		StreamKey:    webhookStreamName,
		WaitingTasks: []QueueTask{},
	}

	stats.TaskQueueLength = streamLen(ctx, key)
	if g := readStreamGroups(ctx, key); g.Groups > 0 {
		stats.Groups = g.Groups
		stats.Consumers = g.Consumers
		stats.VIPQueueLength = g.Pending
		stats.Lag = g.Lag
	}
	stats.WaitingTasks = recentStreamTasks(ctx, key, 20)

	snap := monitor.Snapshot()
	stats.ActiveRequests = snapInt64(snap["requests_active"])
	stats.ThroughputQPS = requestsPerSecond(snapInt64(snap["requests_total"]))

	OK(w, stats)
}

var queuePaused atomic.Bool

func (h *AdminHandler) FlushQueue(w http.ResponseWriter, r *http.Request) {
	if db.Redis == nil {
		InternalError(w, "redis not available")
		return
	}

	ctx := r.Context()
	db.Redis.Set(ctx, db.RedisKey("queue:flush"), "1", 10*time.Second)

	OK(w, map[string]string{"status": "flush_requested"})
}

func (h *AdminHandler) PauseQueue(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pause bool `json:"pause"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}

	queuePaused.Store(body.Pause)

	if db.Redis != nil {
		ctx := r.Context()
		if body.Pause {
			db.Redis.Set(ctx, db.RedisKey("queue:paused"), "1", 0)
		} else {
			db.Redis.Del(ctx, db.RedisKey("queue:paused"))
		}
	}

	OK(w, map[string]interface{}{"paused": body.Pause})
}

type CacheStats struct {
	TotalHitRate  float64 `json:"total_hit_rate"`
	TotalRequests int64   `json:"total_requests"`
	TotalHits     int64   `json:"total_hits"`
	TotalMisses   int64   `json:"total_misses"`
	L1Hits        int64   `json:"l1_hits"`
	L2Hits        int64   `json:"l2_hits"`
	L3Hits        int64   `json:"l3_hits"`

	RedisHitRate        float64 `json:"redis_hit_rate"`
	RedisKeyspaceHits   int64   `json:"redis_keyspace_hits"`
	RedisKeyspaceMisses int64   `json:"redis_keyspace_misses"`
	RedisMemoryMB       float64 `json:"redis_memory_mb"`
	RedisMaxMemoryMB    float64 `json:"redis_max_memory_mb"`

	HotQueries []HotQuery `json:"hot_queries"`
}

type HotQuery struct {
	Query        string  `json:"query"`
	Hits         int     `json:"hits"`
	HitRate      float64 `json:"hit_rate"`
	AvgLatencyMs float64 `json:"avg_latency_ms"`
}

func (h *AdminHandler) GetCacheStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	stats := CacheStats{HotQueries: []HotQuery{}}

	if info := h.fetchPyEngineInfo(ctx); info != nil && info.Gateway.Cache != nil {
		c := info.Gateway.Cache
		stats.L1Hits, stats.L2Hits, stats.L3Hits = c.L1Hits, c.L2Hits, c.L3Hits
		stats.TotalMisses = c.Misses
		stats.TotalHits = c.L1Hits + c.L2Hits + c.L3Hits
		stats.TotalRequests = stats.TotalHits + c.Misses
		stats.TotalHitRate = round2(c.HitRate * 100)
	}

	if s := redisInfoSection(ctx, "stats"); s != nil {
		stats.RedisKeyspaceHits = infoInt64(s, "keyspace_hits")
		stats.RedisKeyspaceMisses = infoInt64(s, "keyspace_misses")
		if total := stats.RedisKeyspaceHits + stats.RedisKeyspaceMisses; total > 0 {
			stats.RedisHitRate = round2(float64(stats.RedisKeyspaceHits) / float64(total) * 100)
		}
	}
	if m := redisInfoSection(ctx, "memory"); m != nil {
		stats.RedisMemoryMB = round2(float64(infoInt64(m, "used_memory")) / (1024 * 1024))
		if max := infoInt64(m, "maxmemory"); max > 0 {
			stats.RedisMaxMemoryMB = round2(float64(max) / (1024 * 1024))
		}
	}

	OK(w, stats)
}

type PerformanceStats struct {
	Gateway GatewayStats `json:"gateway"`
	// `python_engine` 是**对外 JSON 字段名**（前端已按此读取），
	// 引擎退场后含义变为"运行时统计"：`mode=go-only` 表示纯 Go 运行。
	// 改名需要前端同步发版，故保留字段名并在文档中说明。
	Python PythonStats `json:"python_engine"`
}

type GatewayStats struct {
	Instances      int     `json:"instances"`
	CPUPercent     float64 `json:"cpu_percent"`
	MemoryMB       float64 `json:"memory_mb"`
	Goroutines     int     `json:"goroutines"`
	Connections    int     `json:"connections"`
	RedisLatencyMs float64 `json:"redis_latency_ms"`
	DBLatencyMs    float64 `json:"db_latency_ms"`
	UptimeSeconds  int64   `json:"uptime_seconds"`
	Version        string  `json:"version"`
}

type PythonStats struct {
	// Mode 说明当前运行时形态：
	//   "engine"   引擎已配置（下面的指标来自引擎）
	//   "go-only"  纯 Go 模式（未配置引擎，指标只有网关侧）
	//
	// **为什么要这个字段**：管理面原来在 nil client 时显示一排 0，
	// 看起来像"引擎挂了"；实际上这是合法的纯 Go 运行形态。
	Mode           string  `json:"mode"`
	Pods           int     `json:"pods"`
	CPUPercent     float64 `json:"cpu_percent"`
	MemoryMB       float64 `json:"memory_mb"`
	ActiveTasks    int     `json:"active_tasks"`
	AvgInferenceMs float64 `json:"avg_inference_ms"`
	RedisLatencyMs float64 `json:"redis_latency_ms"`
	UptimeSeconds  int64   `json:"uptime_seconds"`
	Version        string  `json:"version"`
}

// performanceStats 组装性能统计（从 GetPerformance 里抽出，便于测试）。
//
// 抽出的原因：纯 Go 模式与引擎模式的差别全在这段分支里，
// 而 HTTP handler 不方便断言（要构造 request/recorder 再解 JSON）。
func (h *AdminHandler) performanceStats(ctx context.Context) PerformanceStats {

	snap := monitor.Snapshot()

	stats := PerformanceStats{
		Gateway: GatewayStats{
			Instances:     1,
			Version:       Version,
			Connections:   int(snapInt64(snap["requests_active"])),
			Goroutines:    int(snapInt64(snap["go_goroutines"])),
			MemoryMB:      round2(float64(snapInt64(snap["go_memory_alloc_bytes"])) / (1024 * 1024)),
			CPUPercent:    processCPUPercent(),
			UptimeSeconds: int64(snapFloat64(snap["uptime_seconds"])),
		},
	}

	if db.Redis != nil {
		start := time.Now()
		if err := db.Redis.Ping(ctx); err == nil {
			stats.Gateway.RedisLatencyMs = round2(float64(time.Since(start).Microseconds()) / 1000)
		}
	}

	start := time.Now()
	if err := db.GlobalDBManager.Ping(ctx); err == nil {
		stats.Gateway.DBLatencyMs = round2(float64(time.Since(start).Microseconds()) / 1000)
	}

	if h.upstreamClient != nil {
		stats.Python.Mode = "engine"
		stats.Python.Pods = len(h.upstreamClient.StaticAddresses())
		stats.Python.RedisLatencyMs = stats.Gateway.RedisLatencyMs
		if info := h.fetchPyEngineInfo(ctx); info != nil {
			stats.Python.Version = info.Version
			stats.Python.UptimeSeconds = info.UptimeSeconds
			stats.Python.MemoryMB = round2(info.MemoryMB)
			stats.Python.CPUPercent = round2(info.CPUPercent)
			stats.Python.ActiveTasks = info.ActiveTasks
			var sum float64
			var n int
			for _, p := range info.Gateway.Providers {
				if p.AvgLatencyMs > 0 {
					sum += p.AvgLatencyMs
					n++
				}
			}
			if n > 0 {
				stats.Python.AvgInferenceMs = round2(sum / float64(n))
			}
		}
	} else {
		// 未配置引擎：这是**合法形态**，不是故障。Redis 延迟仍然有意义
		// （网关自己也用 Redis），所以照常带上。
		stats.Python.Mode = "go-only"
		stats.Python.RedisLatencyMs = stats.Gateway.RedisLatencyMs
	}

	return stats
}

func (h *AdminHandler) GetPerformance(w http.ResponseWriter, r *http.Request) {
	stats := h.performanceStats(r.Context())
	OK(w, stats)
}

type GatewayBreaker struct {
	Provider     string  `json:"provider"`
	Chat         string  `json:"chat"`
	Embed        string  `json:"embed"`
	AvgLatencyMs float64 `json:"avg_latency_ms"`
}

func (h *AdminHandler) GetGatewayBreakers(w http.ResponseWriter, r *http.Request) {
	if h.upstreamClient == nil {
		InternalError(w, "python engine not available")
		return
	}
	info := h.fetchPyEngineInfo(r.Context())
	if info == nil {
		JSON(w, http.StatusBadGateway, APIResponse{Success: false, Error: "python engine unreachable"})
		return
	}

	names := make([]string, 0, len(info.Gateway.Providers))
	for name := range info.Gateway.Providers {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]GatewayBreaker, 0, len(names))
	for _, name := range names {
		p := info.Gateway.Providers[name]
		out = append(out, GatewayBreaker{
			Provider:     name,
			Chat:         p.CircuitState,
			Embed:        p.EmbedCircuitState,
			AvgLatencyMs: round2(p.AvgLatencyMs),
		})
	}
	OK(w, map[string]interface{}{"breakers": out})
}

func (h *AdminHandler) ResetGatewayBreaker(w http.ResponseWriter, r *http.Request) {
	if h.upstreamClient == nil {
		InternalError(w, "python engine not available")
		return
	}
	var body struct {
		Provider string `json:"provider"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request body")
		return
	}
	provider := strings.TrimSpace(body.Provider)
	if provider == "" {
		BadRequest(w, "provider is required")
		return
	}

	var resp map[string]interface{}
	err := h.upstreamClient.PostJSON(r.Context(), "/v1/gateway/reset-breaker",
		map[string]string{"provider": provider}, &resp)
	if err != nil {
		if strings.Contains(err.Error(), "returned 404") {
			NotFound(w, "provider not found: "+provider)
			return
		}
		logAndRespond(w, err, http.StatusBadGateway, "python engine error")
		return
	}

	userID := ""
	var tenantID int16
	if claims := auth.GetClaims(r.Context()); claims != nil {
		userID = claims.UserID
		tenantID = claims.TenantID
	}
	db.AuditLog(r.Context(), userID, tenantID, "gateway.reset_breaker",
		"provider:"+provider, "manual circuit breaker reset", r.RemoteAddr, nil)

	OK(w, resp)
}

type ApiKey struct {
	ID         string `json:"id"`
	Provider   string `json:"provider"`
	KeyPreview string `json:"key_preview"`
	Status     string `json:"status"`
	Weight     int    `json:"weight"`
	Failures   int    `json:"failures"`
	LastUsed   string `json:"last_used"`
	Remark     string `json:"remark"`
}

func (h *AdminHandler) ListApiKeys(w http.ResponseWriter, r *http.Request) {
	if h.upstreamClient == nil {
		OK(w, map[string]interface{}{"keys": []ApiKey{}, "stats": map[string]interface{}{"total": 0, "active": 0, "rate_limited": 0, "circuit_open": 0}})
		return
	}
	h.upstreamClient.ForwardRequest(w, r, "/v1/admin/api-keys")
}

func (h *AdminHandler) AddApiKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider string `json:"provider"`
		Key      string `json:"key"`
		Remark   string `json:"remark"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}

	if body.Provider == "" || body.Key == "" {
		BadRequest(w, "provider and key are required")
		return
	}

	if h.upstreamClient == nil {
		InternalError(w, "python engine not available")
		return
	}
	var resp interface{}
	if err := h.upstreamClient.PostJSON(r.Context(), "/v1/admin/api-keys", body, &resp); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "python engine error")
		return
	}
	OK(w, resp)
}

func (h *AdminHandler) UpdateApiKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	if h.upstreamClient == nil {
		InternalError(w, "python engine not available")
		return
	}
	h.upstreamClient.ForwardRequest(w, r, "/v1/admin/api-keys/"+id)
}

func (h *AdminHandler) DeleteApiKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	if h.upstreamClient == nil {
		InternalError(w, "python engine not available")
		return
	}
	h.upstreamClient.ForwardRequest(w, r, "/v1/admin/api-keys/"+id)
}

var settingsCategories = []string{
	"rate_limit", "degradation", "cache", "api_key",
	"agent", "llm", "storage", "payment", "redis", "postgres", "cors", "s3",
	"python",
	"market",
	"service",
	"knowledge",
	"retention",
	"mail",
	"quota",
}

func validSettingsCategory(c string) bool {
	for _, v := range settingsCategories {
		if v == c {
			return true
		}
	}
	return false
}

var settingsCategoryList = strings.Join(settingsCategories, ", ")

func intFromValue(v interface{}, fallback int) int {
	switch n := v.(type) {
	case float64:
		i := int(n)
		if i > 0 {
			return i
		}
	case int:
		if n > 0 {
			return n
		}
	case string:
		var i int
		if _, err := fmt.Sscanf(n, "%d", &i); err == nil && i > 0 {
			return i
		}
	}
	return fallback
}

func (h *AdminHandler) SaveSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Category string                 `json:"category"`
		Config   map[string]interface{} `json:"config"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Category == "" {
		BadRequest(w, "category is required: "+settingsCategoryList)
		return
	}
	if body.Config == nil {
		BadRequest(w, "config is required")
		return
	}
	if !validSettingsCategory(body.Category) {
		BadRequest(w, "invalid category: must be one of "+settingsCategoryList)
		return
	}

	ctx := r.Context()
	s := h.ensureSettingsStore()
	if s == nil {
		InternalError(w, "settings store unavailable")
		return
	}

	userID := ""
	if claims := auth.GetClaims(r.Context()); claims != nil {
		userID = claims.ID
	}

	var retentionOld, retentionNew retentionConfig
	var retentionReason string
	if body.Category == "retention" {
		current := loadRetentionConfig(ctx)
		proposed, err := validateRetentionSave(ctx, body.Config)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		retentionOld, retentionNew = current, proposed
		retentionReason = strFromValue(body.Config["reason"])
	}

	if err := s.SaveConfig(ctx, body.Category, body.Config, userID); err != nil {
		slog.Error("save settings failed", "category", body.Category, "error", err)
		if err == settings.ErrEncryptedKeyNotFound {
			InternalError(w, "APP_SECRET not configured; cannot encrypt sensitive settings")
			return
		}
		InternalError(w, "failed to save settings")
		return
	}

	if body.Category == "rate_limit" && h.rateLimiter != nil {
		global := intFromValue(body.Config["global"], 0)
		tenant := intFromValue(body.Config["tenant"], 0)
		user := intFromValue(body.Config["user"], 0)
		if global > 0 || tenant > 0 || user > 0 {
			h.rateLimiter.Configure(global, tenant, user)
			slog.Info("rate limiter hot-reloaded", "global", global, "tenant", tenant, "user", user)
		}
	}

	if body.Category == "redis" {
		h.hotReloadRedis(body.Config)
	}

	if body.Category == "cors" {
		if v, ok := body.Config["origins"].(string); ok {
			SetCORSAllowOrigin(v)
			slog.Info("cors allowlist hot-reloaded", "origins", v)
		}
	}

	if err := PublishSettingsChanged(ctx, body.Category, body.Config); err != nil {
		slog.Warn("publish settings changed failed", "category", body.Category, "error", err)
	}

	if body.Category == "retention" {
		ip := r.Header.Get("X-Forwarded-For")
		if ip == "" {
			ip = r.RemoteAddr
		}
		auditRetentionChange(ctx, nil, retentionOld, retentionNew, retentionReason, ip)
	}

	slog.Info("settings saved", "category", body.Category, "keys", len(body.Config))
	OK(w, map[string]interface{}{"status": "saved", "category": body.Category})
}

func (h *AdminHandler) ensureSettingsStore() *settings.Store {
	if h.settingsStore == nil && db.Pool != nil {
		h.settingsStore = settings.New(db.Pool, h.appSecret)
	}
	return h.settingsStore
}

func (h *AdminHandler) hotReloadRedis(cfg map[string]interface{}) {
	if h.redis == nil {
		return
	}
	addr := strFromValue(cfg["addr"])
	if addr == "" {
		return
	}
	rc := db.RedisConfig{
		Mode:     "single",
		Addr:     addr,
		Password: strFromValue(cfg["password"]),
		DB:       intFromValue(cfg["db"], 0),
		PoolSize: intFromValue(cfg["pool_size"], 50),
	}
	client, err := db.NewRedisClient(rc)
	if err != nil {
		slog.Error("redis hot-swap failed", "addr", addr, "error", err)
		return
	}
	oldClient := h.redis.LoadRaw()
	h.redis.Swap(client)
	if oldClient != nil {
		if err := oldClient.Close(); err != nil {
			slog.Warn("failed to close old redis connection", "error", err)
		}
	}
	slog.Info("redis hot-swapped", "addr", addr)
}

func strFromValue(v interface{}) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func (h *AdminHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	if category == "" {
		BadRequest(w, "category is required: "+settingsCategoryList)
		return
	}
	if !validSettingsCategory(category) {
		BadRequest(w, "invalid category: must be one of "+settingsCategoryList)
		return
	}
	s := h.ensureSettingsStore()
	if s == nil {
		OK(w, map[string]interface{}{"category": category, "config": map[string]interface{}{}})
		return
	}
	config, err := s.LoadConfig(r.Context(), category)
	if err != nil {
		OK(w, map[string]interface{}{"category": category, "config": map[string]interface{}{}})
		return
	}
	OK(w, map[string]interface{}{"category": category, "config": config})
}
