package api

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
)

const (
	monitorStatusOK          = "ok"
	monitorStatusPartial     = "partial"
	monitorStatusUnavailable = "unavailable"
)

type MonitorComponentError struct {
	Component string `json:"component"`
	Message   string `json:"message"`
}

type MonitorSectionMeta struct {
	GeneratedAt time.Time               `json:"generated_at"`
	Status      string                  `json:"status"`
	Sources     []string                `json:"sources"`
	Errors      []MonitorComponentError `json:"errors"`
}

func newSectionMeta(sources ...string) MonitorSectionMeta {
	return MonitorSectionMeta{
		GeneratedAt: time.Now().UTC(),
		Status:      monitorStatusOK,
		Sources:     sources,
		Errors:      []MonitorComponentError{},
	}
}

func (m *MonitorSectionMeta) fail(component, msg string) {
	m.Errors = append(m.Errors, MonitorComponentError{Component: component, Message: msg})
	if m.Status == monitorStatusOK {
		m.Status = monitorStatusPartial
	}
}

func (m *MonitorSectionMeta) unavailable(component, msg string) {
	m.Errors = append(m.Errors, MonitorComponentError{Component: component, Message: msg})
	m.Status = monitorStatusUnavailable
}

func (m *MonitorSectionMeta) note(component, msg string) {
	m.Errors = append(m.Errors, MonitorComponentError{Component: component, Message: msg})
	if m.Status == monitorStatusOK {
		m.Status = monitorStatusPartial
	}
}

type MonitorRequestStats struct {
	HasSamples       bool                   `json:"has_samples"`
	Samples          int64                  `json:"samples"`
	Success          int64                  `json:"success"`
	ClientErrors     *int64                 `json:"client_errors"`
	ServerErrors     int64                  `json:"server_errors"`
	ErrorRatePercent float64                `json:"error_rate_percent"`
	P50Ms            *float64               `json:"p50_ms"`
	P95Ms            *float64               `json:"p95_ms"`
	P99Ms            *float64               `json:"p99_ms"`
	MaxMs            *float64               `json:"max_ms"`
	Note             string                 `json:"note,omitempty"`
	Buckets          []monitor.WindowBucket `json:"buckets"`
	RollupSamples    int64                  `json:"rollup_samples"`
	TailSamples      int64                  `json:"tail_samples"`
	Sources          []string               `json:"sources"`
}

type MonitorDBPool struct {
	TotalConns        int32   `json:"total_conns"`
	IdleConns         int32   `json:"idle_conns"`
	AcquiredConns     int32   `json:"acquired_conns"`
	MaxConns          int32   `json:"max_conns"`
	ConstructingConns int32   `json:"constructing_conns"`
	EmptyAcquireCount int64   `json:"empty_acquire_count"`
	AcquireDurationMs float64 `json:"acquire_duration_ms"`
	UtilizationPct    float64 `json:"utilization_percent"`
	Source            string  `json:"source"`
}

type MonitorGoRuntime struct {
	Goroutines    int     `json:"goroutines"`
	HeapAllocMB   float64 `json:"heap_alloc_mb"`
	HeapSysMB     float64 `json:"heap_sys_mb"`
	HeapInuseMB   float64 `json:"heap_inuse_mb"`
	GCRuns        uint32  `json:"gc_runs"`
	GOMAXPROCS    int     `json:"gomaxprocs"`
	CPUPercent    float64 `json:"cpu_percent"`
	UptimeSeconds int64   `json:"uptime_seconds"`
	Source        string  `json:"source"`
	CPUNote       string  `json:"cpu_note"`
}

type MonitorPerformance struct {
	MonitorSectionMeta
	WindowSeconds int                 `json:"window_seconds"`
	Window        string              `json:"window"`
	Requests      MonitorRequestStats `json:"requests"`
	DBPool        *MonitorDBPool      `json:"db_pool"`
	GoRuntime     MonitorGoRuntime    `json:"go_runtime"`
	RedisLatency  *float64            `json:"redis_latency_ms"`
	DBLatency     *float64            `json:"db_latency_ms"`
}

type MonitorStreamConsumption struct {
	HasSamples    bool    `json:"has_samples"`
	XackPerMinute float64 `json:"xack_per_minute"`
	Samples       int64   `json:"samples"`
	WindowSeconds int     `json:"window_seconds"`
	PerMinute     []int64 `json:"per_minute"`
	Source        string  `json:"source"`
}

type MonitorStreamStats struct {
	Name              string                    `json:"name"`
	Key               string                    `json:"key"`
	Depth             *int64                    `json:"depth"`
	Pending           *int64                    `json:"pending"`
	Lag               *int64                    `json:"lag"`
	Groups            *int                      `json:"groups"`
	Consumers         *int                      `json:"consumers"`
	DLQDepth          *int64                    `json:"dlq_depth"`
	OldestWaitSeconds *float64                  `json:"oldest_wait_seconds"`
	OldestTaskAt      string                    `json:"oldest_task_at,omitempty"`
	Source            string                    `json:"source"`
	Consumption       *MonitorStreamConsumption `json:"consumption"`
}

type MonitorRunCounts struct {
	Active          *int64 `json:"active"`
	AwaitingInput   *int64 `json:"awaiting_input"`
	FailedLastHour  *int64 `json:"failed_last_hour"`
	TimeoutLastHour *int64 `json:"timeout_last_hour"`
	RunLeases       *int64 `json:"run_leases"`
	Source          string `json:"source"`
}

type MonitorQueue struct {
	MonitorSectionMeta
	Streams  []MonitorStreamStats `json:"streams"`
	RunState *MonitorRunCounts    `json:"run_state"`
}

type MonitorRedisCache struct {
	UsedMemoryMB    *float64 `json:"used_memory_mb"`
	MaxMemoryMB     *float64 `json:"max_memory_mb"`
	HitRatePercent  *float64 `json:"hit_rate_percent"`
	KeyspaceHits    *int64   `json:"keyspace_hits"`
	KeyspaceMisses  *int64   `json:"keyspace_misses"`
	Keys            *int64   `json:"keys"`
	KeysWithTTL     *int64   `json:"keys_with_ttl"`
	AvgTTLMs        *int64   `json:"avg_ttl_ms"`
	EvictedKeys     *int64   `json:"evicted_keys"`
	ExpiredKeys     *int64   `json:"expired_keys"`
	MaxmemoryPolicy string   `json:"maxmemory_policy"`
	Source          string   `json:"source"`
}

// MonitorLLMCache 是 Go 侧语义缓存的真实统计（面板「LLM 缓存」卡片的数据源）。
//
// 历史实现里这个对象永远是 nil：数据来自 `fetchPyEngineInfo` → 已删除的 Python
// 引擎 → 拉不到 → 面板恒定显示"数据不可用"。现在全部当场从
// `gateway.SemanticCache` 数出来：命中分层、未命中、条目数、占用、淘汰，
// 以及"当前按什么参数在跑"（配置生效与否一眼可见）。
type MonitorLLMCache struct {
	// Available=false 表示缓存层还没建起来（进程刚起/编排器未就绪）。
	Available bool `json:"available"`
	// Enabled 是配置里的总开关。
	Enabled        bool    `json:"enabled"`
	L1Hits         int64   `json:"l1_hits"`
	L2Hits         int64   `json:"l2_hits"`
	L3Hits         int64   `json:"l3_hits"`
	SimilarHits    int64   `json:"l3_similar_hits"`
	Misses         int64   `json:"misses"`
	Requests       int64   `json:"requests"`
	HitRatePercent float64 `json:"hit_rate_percent"`
	// Entries / Bytes 是进程内 L1 的条目数与载荷字节数（JSON 长度，近似值）。
	Entries int   `json:"entries"`
	Bytes   int64 `json:"bytes"`
	// Evictions / Expirations 是 L1 因容量淘汰、因过期丢掉的次数。
	Evictions   int64 `json:"evictions"`
	Expirations int64 `json:"expirations"`
	Stores      int64 `json:"stores"`
	// 生效配置（后台「系统配置 → 缓存配置」保存后这里立刻变）。
	L1Capacity        int     `json:"l1_capacity"`
	L2TTLSeconds      float64 `json:"l2_ttl_seconds"`
	L3TTLSeconds      float64 `json:"l3_ttl_seconds"`
	SemanticThreshold float64 `json:"semantic_threshold"`
	// SemanticActive=false 表示没有 embedding 提供者，语义层（L3）不工作。
	SemanticActive bool   `json:"semantic_active"`
	ConfigSource   string `json:"config_source"`
	Source         string `json:"source"`
}

type MonitorCache struct {
	MonitorSectionMeta
	Redis *MonitorRedisCache `json:"redis"`
	LLM   *MonitorLLMCache   `json:"llm"`
}

type MonitorOverview struct {
	GeneratedAt   time.Time          `json:"generated_at"`
	WindowSeconds int                `json:"window_seconds"`
	Window        string             `json:"window"`
	Partial       bool               `json:"partial"`
	Performance   MonitorPerformance `json:"performance"`
	Queue         MonitorQueue       `json:"queue"`
	Cache         MonitorCache       `json:"cache"`
}

func parseMonitorWindow(raw string) (time.Duration, string, bool) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "", "15m":
		return 15 * time.Minute, "15m", true
	case "5m":
		return 5 * time.Minute, "5m", true
	case "60m", "1h":
		return 60 * time.Minute, "60m", true
	}
	return 0, "", false
}

func (h *AdminHandler) GetMonitorOverview(w http.ResponseWriter, r *http.Request) {
	window, label, ok := parseMonitorWindow(r.URL.Query().Get("window"))
	if !ok {
		BadRequest(w, "invalid window: must be one of 5m, 15m, 60m")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	out := MonitorOverview{
		GeneratedAt:   time.Now().UTC(),
		WindowSeconds: int(window.Seconds()),
		Window:        label,
	}
	out.Performance = h.collectMonitorPerformance(ctx, window)
	out.Queue = h.collectMonitorQueue(ctx)
	out.Cache = h.collectMonitorCache(ctx)
	out.Partial = out.Performance.Status != monitorStatusOK ||
		out.Queue.Status != monitorStatusOK ||
		out.Cache.Status != monitorStatusOK
	OK(w, out)
}

func (h *AdminHandler) collectMonitorPerformance(ctx context.Context, window time.Duration) MonitorPerformance {
	meta := newSectionMeta(
		"monitor.RequestWindowStats（MonitoringMiddleware 逐请求采样）",
		"monitor.Snapshot() + runtime.ReadMemStats",
		"pgxpool.Stat()",
	)
	p := MonitorPerformance{
		MonitorSectionMeta: meta,
		WindowSeconds:      int(window.Seconds()),
		Window:             windowLabel(window),
	}

	snap := monitor.RequestWindowStats.Snapshot(window)
	now := time.Now()
	split := splitRollupWindow(now, window)
	tail := monitor.RequestWindowStats.SnapshotInterval(split.TailFrom, split.TailTo)
	rollupRows, rollupErr := rollupReads.Rows(ctx, split.RollupFrom, split.RollupTo)
	rollupAgg := aggregateRollupRows(rollupRows)
	usedRollup := rollupErr == nil && rollupAgg.Rows > 0

	p.Requests = MonitorRequestStats{
		RollupSamples: rollupAgg.Count,
		TailSamples:   tail.Count,
	}
	switch {
	case usedRollup:
		merged := mergeRollupWithTail(rollupAgg, tail)
		p.Requests.HasSamples = merged.HasSamples
		p.Requests.Samples = merged.Count
		p.Requests.ClientErrors = nil
		p.Requests.ServerErrors = merged.Errors
		p.Requests.Success = merged.Count - merged.Errors
		p.Requests.ErrorRatePercent = 0
		if merged.Count > 0 {
			p.Requests.ErrorRatePercent = round2(float64(merged.Errors) / float64(merged.Count) * 100)
		}
		if merged.P95Ms > 0 {
			p.Requests.P95Ms = floatPtr(merged.P95Ms)
		}
		if snap.HasSamples {
			p.Requests.P50Ms = floatPtr(snap.P50Ms)
			p.Requests.P99Ms = floatPtr(snap.P99Ms)
			p.Requests.MaxMs = floatPtr(snap.MaxMs)
		}
		buckets := aggregateRollupBuckets(rollupRows, bucketWidthSeconds(window, 24))
		p.Requests.Buckets = appendTailBucket(buckets, split.RollupTo, tail)
		p.Requests.Sources = []string{
			fmt.Sprintf("postgres metrics_rollup_minute（已走完的分钟；%s，跨重启合计）",
				rollupReplicaLabel(rollupAgg)),
			"monitor.RequestWindowStats（本进程当前分钟的实时尾巴）",
		}
		p.Sources = append(p.Sources,
			"postgres metrics_rollup_minute（窗口内分钟聚合）")
		p.Requests.Note = fmt.Sprintf(
			"合计 = rollup %d 条（%s）+ 实时尾巴 %d 条；错误率 = 5xx / 合计（rollup 只存 5xx，成功数含 4xx）。"+
				"p95 为 rollup 与尾巴的较大值（分位数不可加，属保守近似）；p50/p99/max 仅来自本进程样本。"+
				"rollup 路径下 4xx 计数未知，面板显示「—」。",
			rollupAgg.Count, rollupReplicaLabel(rollupAgg), tail.Count)
	case rollupErr == nil:
		fillLocalRequestStats(&p, snap, window)
		p.Requests.Sources = []string{"monitor.RequestWindowStats（本进程实时窗口）"}
		p.Requests.Note = fmt.Sprintf(
			"近 %s 无 rollup 行（分钟落库可能刚启用），以下仅本进程实时窗口：%d 条样本。",
			windowLabel(window), snap.Samples)
	default:
		fillLocalRequestStats(&p, snap, window)
		p.Requests.Sources = []string{"monitor.RequestWindowStats（本进程实时窗口）"}
		p.note("postgres", "rollup 查询失败，退回本进程实时窗口: "+rollupErr.Error())
	}
	if snap.HasSamples && snap.Samples >= int64(monitor.RequestSampleWindowMax) {
		p.note("request-sampler", "样本量已达环形缓冲上限，分位数只覆盖最近 20000 条请求")
	}

	runtimeSnap := monitor.Snapshot()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	p.GoRuntime = MonitorGoRuntime{
		Goroutines:    int(snapInt64(runtimeSnap["go_goroutines"])),
		HeapAllocMB:   round2(float64(mem.Alloc) / (1024 * 1024)),
		HeapSysMB:     round2(float64(mem.Sys) / (1024 * 1024)),
		HeapInuseMB:   round2(float64(mem.HeapInuse) / (1024 * 1024)),
		GCRuns:        mem.NumGC,
		GOMAXPROCS:    runtime.GOMAXPROCS(0),
		CPUPercent:    processCPUPercent(),
		UptimeSeconds: int64(snapFloat64(runtimeSnap["uptime_seconds"])),
		Source:        "runtime.ReadMemStats + runtime/metrics",
		CPUNote:       "本进程 CPU 占用率 = 两次采样间 CPU 秒差 / 墙钟 / GOMAXPROCS；首次与长时间无请求时可读作 0。",
	}

	if pool, err := db.GlobalDBManager.GetPool(); err != nil {
		p.fail("postgres", "连接池不可用: "+err.Error())
	} else {
		st := pool.Stat()
		util := 0.0
		if st.MaxConns() > 0 {
			util = round2(float64(st.AcquiredConns()) / float64(st.MaxConns()) * 100)
		}
		p.DBPool = &MonitorDBPool{
			TotalConns:        st.TotalConns(),
			IdleConns:         st.IdleConns(),
			AcquiredConns:     st.AcquiredConns(),
			MaxConns:          st.MaxConns(),
			ConstructingConns: st.ConstructingConns(),
			EmptyAcquireCount: st.EmptyAcquireCount(),
			AcquireDurationMs: round2(float64(st.AcquireDuration().Microseconds()) / 1000),
			UtilizationPct:    util,
			Source:            "pgxpool.Stat()",
		}
	}

	if db.Redis != nil {
		start := time.Now()
		if err := db.Redis.Ping(ctx).Err(); err != nil {
			p.fail("redis", "PING 失败: "+err.Error())
		} else {
			p.RedisLatency = floatPtr(round2(float64(time.Since(start).Microseconds()) / 1000))
		}
	} else {
		p.fail("redis", "Redis 未配置")
	}
	start := time.Now()
	if err := db.GlobalDBManager.Ping(ctx); err != nil {
		p.fail("postgres", "PING 失败: "+err.Error())
	} else {
		p.DBLatency = floatPtr(round2(float64(time.Since(start).Microseconds()) / 1000))
	}

	return p
}

func fillLocalRequestStats(p *MonitorPerformance, snap monitor.WindowSnapshot, window time.Duration) {
	p.Requests.HasSamples = snap.HasSamples
	p.Requests.Samples = snap.Samples
	p.Requests.Success = snap.Success
	p.Requests.ClientErrors = int64Ptr(snap.ClientErrors)
	p.Requests.ServerErrors = snap.ServerErrors
	p.Requests.ErrorRatePercent = snap.ErrorRatePct
	p.Requests.TailSamples = snap.Samples
	p.Requests.RollupSamples = 0
	p.Requests.Buckets = snap.Buckets
	if len(snap.Buckets) == 0 {
		p.Requests.Buckets = []monitor.WindowBucket{}
	}
	if snap.HasSamples {
		p.Requests.P50Ms = floatPtr(snap.P50Ms)
		p.Requests.P95Ms = floatPtr(snap.P95Ms)
		p.Requests.P99Ms = floatPtr(snap.P99Ms)
		p.Requests.MaxMs = floatPtr(snap.MaxMs)
		p.Requests.Note = fmt.Sprintf("错误率 = 5xx / 全部样本（4xx 只计数、不计错误率）；窗口内共 %d 条样本（上限 %d）。",
			snap.Samples, monitor.RequestSampleWindowMax)
		return
	}
	p.Requests.Note = fmt.Sprintf("近 %s 无请求采样数据（MonitoringMiddleware 未采到任何请求）。", windowLabel(window))
	p.note("request-sampler", "无采样数据")
}

func rollupReplicaLabel(agg rollupWindowAgg) string {
	switch {
	case agg.Instances <= 0:
		return "副本数未知（这些分钟行没有记录写入者）"
	case agg.Instances == 1:
		return "1 个副本参与落库"
	default:
		return fmt.Sprintf("%d 个副本参与落库", agg.Instances)
	}
}

type monitorStreamSpec struct {
	name string
	key  string
	dlq  string
}

func monitorStreamSpecs() []monitorStreamSpec {
	return []monitorStreamSpec{
		{name: "engine", key: db.RedisKey("engine:tasks"), dlq: db.RedisKey("engine:tasks:dlq")},
		{name: "kb", key: db.RedisKey("engine:tasks:kb"), dlq: db.RedisKey("engine:tasks:kb:dlq")},
		{name: "webhook", key: db.RedisKey(webhookStreamName)},
	}
}

func (h *AdminHandler) collectMonitorQueue(ctx context.Context) MonitorQueue {
	meta := newSectionMeta(
		"Redis XLEN/XINFO GROUPS/XRANGE（engine:tasks、engine:tasks:kb、webhook:events）",
		"agent_runs / subagent_runs 状态计数",
		"Redis engine:run:* 归属租约（run_registry）",
	)
	q := MonitorQueue{MonitorSectionMeta: meta, Streams: []MonitorStreamStats{}}

	if db.Redis == nil {
		q.unavailable("redis", "Redis 未配置，队列深度未知")
	} else {
		for _, spec := range monitorStreamSpecs() {
			st := MonitorStreamStats{
				Name:   spec.name,
				Key:    spec.key,
				Source: "Redis XLEN/XINFO GROUPS/XRANGE",
			}
			if n, err := redisInt64Cmd(ctx, "XLEN", spec.key); err != nil {
				q.fail("redis", fmt.Sprintf("XLEN %s 失败: %v", spec.key, err))
			} else {
				st.Depth = &n
			}
			if spec.dlq != "" {
				if n, err := redisInt64Cmd(ctx, "XLEN", spec.dlq); err == nil {
					st.DLQDepth = &n
				}
			}
			var lastID string
			if g, err := readStreamGroupsStrict(ctx, spec.key); err == nil {
				groups, consumers := g.Groups, g.Consumers
				pending, lag := g.Pending, g.Lag
				st.Groups, st.Consumers = &groups, &consumers
				st.Pending, st.Lag = &pending, &lag
				lastID = g.LastDeliveredID
			}
			if wait, at, err := oldestStreamWait(ctx, spec.key, lastID); err == nil {
				st.OldestWaitSeconds, st.OldestTaskAt = wait, at
			}
			rate := monitor.XackStats.Rate(spec.key, 5*time.Minute)
			st.Consumption = &MonitorStreamConsumption{
				HasSamples:    rate.HasSamples,
				XackPerMinute: rate.PerMinutePerSecond,
				Samples:       rate.Samples,
				WindowSeconds: rate.WindowSeconds,
				PerMinute:     monitor.XackStats.PerMinute(spec.key, 15),
				Source:        "本进程 XACK 采样（仅统计网关自己 ack 的流；引擎消费不在其中）",
			}
			q.Streams = append(q.Streams, st)
		}
	}

	counts := MonitorRunCounts{Source: ""}
	if active, awaiting, failed, err := queryAgentRunCounts(ctx); err != nil {
		q.fail("postgres", "读 agent_runs 状态计数失败: "+err.Error())
	} else {
		counts.Active, counts.AwaitingInput, counts.FailedLastHour = &active, &awaiting, &failed
		counts.Source = "agent_runs：active=running/checkpointed/resuming；failed=status='failed' 且 updated_at 近 1h"
	}
	if timeouts, err := querySubagentTimeouts(ctx); err != nil {
		q.fail("postgres", "读 subagent_runs 超时计数失败: "+err.Error())
	} else {
		counts.TimeoutLastHour = &timeouts
		if counts.Source != "" {
			counts.Source += "；timeout=subagent_runs.error_code='timeout' 且 finished_at 近 1h"
		}
	}
	if db.Redis != nil {
		if leases, err := countRunLeases(ctx); err != nil {
			q.fail("redis", "统计 engine:run:* 租约失败: "+err.Error())
		} else {
			counts.RunLeases = &leases
		}
	}
	if counts.Active != nil || counts.RunLeases != nil {
		q.RunState = &counts
	}

	if len(q.Streams) == 0 && q.RunState == nil && q.Status == monitorStatusOK {
		q.unavailable("redis", "队列与 run 计数均不可用")
	}
	if q.Status == monitorStatusUnavailable && q.RunState != nil {
		q.Status = monitorStatusPartial
	}
	return q
}

func redisInt64Cmd(ctx context.Context, args ...string) (int64, error) {
	if db.Redis == nil {
		return 0, fmt.Errorf("redis 未配置")
	}
	ifaces := make([]interface{}, len(args))
	for i, a := range args {
		ifaces[i] = a
	}
	return db.Redis.Do(ctx, ifaces...).Int64()
}

func readStreamGroupsStrict(ctx context.Context, key string) (streamGroups, error) {
	var out streamGroups
	if db.Redis == nil {
		return out, fmt.Errorf("redis 未配置")
	}
	res, err := db.Redis.Do(ctx, "XINFO", "GROUPS", key).Result()
	if err != nil {
		return out, err
	}
	groups, ok := res.([]interface{})
	if !ok {
		return out, fmt.Errorf("XINFO GROUPS 返回形状未知: %T", res)
	}
	out.Groups = len(groups)
	for _, g := range groups {
		fields, ok := g.([]interface{})
		if !ok {
			continue
		}
		for i := 0; i+1 < len(fields); i += 2 {
			name, _ := fields[i].(string)
			switch name {
			case "pending":
				out.Pending += redisToInt64(fields[i+1])
			case "lag":
				out.Lag += redisToInt64(fields[i+1])
			case "consumers":
				out.Consumers += int(redisToInt64(fields[i+1]))
			case "last-delivered-id":
				id, _ := fields[i+1].(string)
				if id != "" && (out.LastDeliveredID == "" || streamIDLess(id, out.LastDeliveredID)) {
					out.LastDeliveredID = id
				}
			}
		}
	}
	return out, nil
}

func streamIDLess(a, b string) bool {
	ams, aseq, _ := strings.Cut(a, "-")
	bms, bseq, _ := strings.Cut(b, "-")
	an, aerr := strconv.ParseInt(ams, 10, 64)
	bn, berr := strconv.ParseInt(bms, 10, 64)
	if aerr != nil || berr != nil {
		return a < b
	}
	if an != bn {
		return an < bn
	}
	as, _ := strconv.ParseInt(aseq, 10, 64)
	bs, _ := strconv.ParseInt(bseq, 10, 64)
	return as < bs
}

func oldestStreamWait(ctx context.Context, key, afterID string) (*float64, string, error) {
	if db.Redis == nil {
		return nil, "", fmt.Errorf("redis 未配置")
	}
	start := "-"
	if afterID != "" {
		start = "(" + afterID
	}
	res, err := db.Redis.Do(ctx, "XRANGE", key, start, "+", "COUNT", 1).Result()
	if err != nil && afterID != "" {
		res, err = db.Redis.Do(ctx, "XRANGE", key, "-", "+", "COUNT", 1).Result()
	}
	if err != nil {
		return nil, "", err
	}
	entries, ok := res.([]interface{})
	if !ok || len(entries) == 0 {
		return nil, "", nil
	}
	pair, ok := entries[0].([]interface{})
	if !ok || len(pair) < 1 {
		return nil, "", nil
	}
	id, _ := pair[0].(string)
	ms, _, hasDash := strings.Cut(id, "-")
	if !hasDash {
		return nil, "", nil
	}
	n, err := strconv.ParseInt(ms, 10, 64)
	if err != nil {
		return nil, "", nil
	}
	at := time.UnixMilli(n)
	wait := round2(time.Since(at).Seconds())
	if wait < 0 {
		wait = 0
	}
	return &wait, at.UTC().Format(time.RFC3339), nil
}

func queryAgentRunCounts(ctx context.Context) (active, awaiting, failed int64, err error) {
	err = db.GlobalDBManager.QueryRow(ctx, `
		SELECT
		  COUNT(*) FILTER (WHERE status IN ('running','checkpointed','resuming'))              AS active,
		  COUNT(*) FILTER (WHERE status = 'awaiting_input')                                    AS awaiting,
		  COUNT(*) FILTER (WHERE status = 'failed' AND updated_at > now() - interval '1 hour') AS failed
		FROM agent_runs`).Scan(&active, &awaiting, &failed)
	return
}

func querySubagentTimeouts(ctx context.Context) (int64, error) {
	var n int64
	err := db.GlobalDBManager.QueryRow(ctx, `
		SELECT COUNT(*) FROM subagent_runs
		 WHERE status = 'failed'
		   AND error_code = 'timeout'
		   AND finished_at > now() - interval '1 hour'`).Scan(&n)
	return n, err
}

func countRunLeases(ctx context.Context) (int64, error) {
	keys, err := db.Redis.ScanAll(ctx, db.RedisKey("engine:run:")+"*", 500)
	if err != nil {
		return 0, err
	}
	return int64(len(keys)), nil
}

// Hits 是分层命中合计（含近邻命中）。
func (m MonitorLLMCache) Hits() int64 {
	return m.L1Hits + m.L2Hits + m.L3Hits + m.SimilarHits
}

func (h *AdminHandler) collectMonitorCache(ctx context.Context) MonitorCache {
	meta := newSectionMeta(
		"Redis INFO memory/stats/keyspace",
		"gateway.SemanticCache.Snapshot()（Go 侧缓存命中/条目/淘汰）",
	)
	c := MonitorCache{MonitorSectionMeta: meta}

	if db.Redis == nil {
		c.fail("redis", "Redis 未配置，Redis 内存与命中率未知")
	} else {
		rc, err := collectRedisCacheStats(ctx)
		if err != nil {
			c.fail("redis", "INFO 采集失败: "+err.Error())
		} else {
			c.Redis = rc
		}
	}

	// LLM 缓存：Go 进程内的语义缓存自己报数（桌面版没有 Python 引擎可问）。
	c.LLM = llmCacheStats()

	if c.Redis == nil && c.LLM == nil {
		c.Status = monitorStatusUnavailable
	} else if c.Status == monitorStatusUnavailable {
		c.Status = monitorStatusPartial
	}
	return c
}

// llmCacheStats 把语义缓存快照转成面板载荷。
//
// 缓存层还没建起来（进程刚起）时返回 nil —— 那是"未就绪"，不是"没数据源"：
// 前端据此显示提示，而不是把 0 当成真实命中率。
func llmCacheStats() *MonitorLLMCache {
	cache := currentSemanticCache()
	if cache == nil {
		return nil
	}
	snap := cache.Snapshot()
	source := "Go gateway.SemanticCache（本进程实测）"
	if !snap.Enabled {
		source += "；配置里缓存已关闭"
	}
	if !snap.SemanticActive {
		source += "；语义层未启用（未配置 embedding 提供者，L3 不参与）"
	}
	return &MonitorLLMCache{
		Available:         true,
		Enabled:           snap.Enabled,
		L1Hits:            snap.L1Hits,
		L2Hits:            snap.L2Hits,
		L3Hits:            snap.L3Hits,
		SimilarHits:       snap.SimilarHits,
		Misses:            snap.Misses,
		Requests:          snap.Requests(),
		HitRatePercent:    snap.HitRatePercent(),
		Entries:           snap.L1Entries,
		Bytes:             snap.L1Bytes,
		Evictions:         snap.Evictions,
		Expirations:       snap.Expirations,
		Stores:            snap.Stores,
		L1Capacity:        snap.Config.L1Capacity,
		L2TTLSeconds:      snap.Config.L2TTL.Seconds(),
		L3TTLSeconds:      snap.Config.L3TTL.Seconds(),
		SemanticThreshold: snap.Config.SemanticThreshold,
		SemanticActive:    snap.SemanticActive,
		ConfigSource:      snap.ConfigSource,
		Source:            source,
	}
}

func collectRedisCacheStats(ctx context.Context) (*MonitorRedisCache, error) {
	stats := redisInfoSection(ctx, "stats")
	memory := redisInfoSection(ctx, "memory")
	keyspace := redisInfoSection(ctx, "keyspace")
	if stats == nil && memory == nil && keyspace == nil {
		return nil, fmt.Errorf("INFO 全部为空")
	}
	out := &MonitorRedisCache{Source: "Redis INFO memory/stats/keyspace"}
	if memory != nil {
		if v, ok := infoFloat(memory, "used_memory"); ok {
			mb := round2(v / (1024 * 1024))
			out.UsedMemoryMB = &mb
		}
		if v, ok := infoFloat(memory, "maxmemory"); ok && v > 0 {
			mb := round2(v / (1024 * 1024))
			out.MaxMemoryMB = &mb
		}
		out.MaxmemoryPolicy = memory["maxmemory_policy"]
	}
	if stats != nil {
		hits := infoInt64(stats, "keyspace_hits")
		misses := infoInt64(stats, "keyspace_misses")
		out.KeyspaceHits, out.KeyspaceMisses = &hits, &misses
		if total := hits + misses; total > 0 {
			rate := round2(float64(hits) / float64(total) * 100)
			out.HitRatePercent = &rate
		}
		evicted := infoInt64(stats, "evicted_keys")
		expired := infoInt64(stats, "expired_keys")
		out.EvictedKeys, out.ExpiredKeys = &evicted, &expired
	}
	var keys, expires, totalTTL int64
	var ttlCount int64
	for k, v := range keyspace {
		if !strings.HasPrefix(k, "db") {
			continue
		}
		for _, part := range strings.Split(v, ",") {
			name, val, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				continue
			}
			switch name {
			case "keys":
				keys += n
			case "expires":
				expires += n
			case "avg_ttl":
				totalTTL += n
				ttlCount++
			}
		}
	}
	out.Keys, out.KeysWithTTL = &keys, &expires
	if ttlCount > 0 {
		avg := totalTTL / ttlCount
		out.AvgTTLMs = &avg
	}
	return out, nil
}

func infoFloat(m map[string]string, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	raw, ok := m[key]
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func floatPtr(v float64) *float64 { return &v }

func int64Ptr(v int64) *int64 { return &v }

func windowLabel(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}
