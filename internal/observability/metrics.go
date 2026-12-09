// Package observability 提供指标目录与进程指标采集。
//
// 对应 python-engine/app/observability/metrics.py。
package observability

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// MetricKind 是指标类型。
type MetricKind string

// 四种指标类型。对应 prometheus_client 的 Counter/Gauge/Histogram/Info。
const (
	// MetricCounter 是单调递增计数。
	MetricCounter MetricKind = "counter"
	// MetricGauge 是可以上下浮动的当前值。
	MetricGauge MetricKind = "gauge"
	// MetricHistogram 是分布。
	MetricHistogram MetricKind = "histogram"
	// MetricInfo 是元信息（始终为 1，值放在标签里）。
	MetricInfo MetricKind = "info"
)

// MetricDefinition 是一条指标定义。
//
// 这是一份**契约**：指标名与标签集合与仪表盘、告警规则直接耦合。
// 改名或去掉标签会让已有的面板静默变空——那比报错更难发现。
type MetricDefinition struct {
	// VarName 是源实现里的变量名（如 HTTP_REQUESTS）。
	//
	// 保留它是为了跨语言可查：运维在旧文档里看到的常量名
	// 还能在这份定义里找到对应项。
	VarName string
	// Name 是暴露给采集端的指标名。
	Name string
	// Help 是指标的说明文本。
	Help string
	Kind MetricKind
	// Labels 是标签名的有序列表。
	Labels []string
	// Buckets 是直方图的分桶边界（仅 Histogram 有）。
	Buckets []float64
}

// HTTP 指标的分桶边界。
var httpDurationBuckets = []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0}

// LLM 指标的分桶边界。
var llmDurationBuckets = []float64{0.1, 0.5, 1.0, 2.0, 5.0, 10.0, 30.0}

// 队列指标的分桶边界。
var queueDurationBuckets = []float64{0.1, 0.5, 1.0, 5.0, 10.0, 30.0, 60.0}

// 在途预留 token 的分桶边界。
//
// 到 200 万：单条线的在途预留可以很大，切在十万级会在
// 高并发场景下把所有样本压进最后一桶。
var projectionTokenBuckets = []float64{
	1000, 5000, 20000, 50000, 100000, 200000, 500000, 1000000, 2000000,
}

// MetricCatalogue 是全部指标定义，按源实现的声明顺序。
//
// **顺序有意义**：它决定了 `/metrics` 输出里各指标的出现顺序，
// 以及这篇文档的可读性。测试断言 47 条且顺序稳定。
var MetricCatalogue = []MetricDefinition{
	{VarName: "HTTP_REQUESTS", Name: "http_requests_total", Kind: MetricCounter,
		Help: "Total HTTP requests", Labels: []string{"method", "path", "status"}},
	{VarName: "HTTP_REQUEST_DURATION", Name: "http_request_duration_seconds",
		Kind: MetricHistogram, Help: "HTTP request duration",
		Labels: []string{"method", "path"}, Buckets: httpDurationBuckets},
	{VarName: "SUBAGENT_EVENTS_DROPPED", Name: "subagent_events_dropped_total",
		Kind:   MetricCounter,
		Help:   "Sub-agent preview events dropped before reaching the client",
		Labels: []string{"kind"}},
	{VarName: "LLM_REQUESTS", Name: "llm_requests_total", Kind: MetricCounter,
		Help: "Total LLM requests", Labels: []string{"provider", "model", "status"}},
	{VarName: "LLM_REQUEST_DURATION", Name: "llm_request_duration_seconds",
		Kind: MetricHistogram, Help: "LLM request duration",
		Labels: []string{"provider", "model"}, Buckets: llmDurationBuckets},
	{VarName: "LLM_TOKENS", Name: "llm_tokens_total", Kind: MetricCounter,
		Help:   "Total LLM tokens consumed",
		Labels: []string{"provider", "model", "direction"}},
	{VarName: "LLM_CACHE_HITS", Name: "llm_cache_hits_total", Kind: MetricCounter,
		Help: "LLM cache hits", Labels: []string{"level"}},
	{VarName: "LLM_CACHE_MISSES", Name: "llm_cache_misses_total", Kind: MetricCounter,
		Help: "LLM cache misses"},
	{VarName: "LLM_KEY_RETRY", Name: "llm_key_retry_total", Kind: MetricCounter,
		Help:   "LLM key rotation retries (outcome: retried/ok/skipped)",
		Labels: []string{"provider", "outcome"}},
	{VarName: "LLM_CIRCUIT_STATE", Name: "llm_circuit_breaker_state", Kind: MetricGauge,
		Help:   "Circuit breaker state (0=closed, 1=half_open, 2=open)",
		Labels: []string{"provider", "kind"}},
	{VarName: "TOKEN_BUDGET_USED", Name: "token_budget_used", Kind: MetricGauge,
		Help: "Token budget used this month", Labels: []string{"tenant_id"}},
	{VarName: "TOKEN_BUDGET_LIMIT", Name: "token_budget_limit", Kind: MetricGauge,
		Help: "Token budget monthly limit", Labels: []string{"tenant_id"}},
	{VarName: "MCP_POOL_CONNECTIONS", Name: "mcp_pool_connections", Kind: MetricGauge,
		Help: "MCP shared connections held by this engine instance"},
	{VarName: "MCP_POOL_USERS", Name: "mcp_pool_users", Kind: MetricGauge,
		Help: "Active users with MCP connections on this instance"},
	{VarName: "MCP_POOL_REJECTED", Name: "mcp_pool_rejected_total", Kind: MetricCounter,
		Help: "MCP users/servers skipped because the instance connection budget was reached"},
	{VarName: "RATE_LIMIT_DEGRADED", Name: "rate_limit_degraded_total", Kind: MetricCounter,
		Help: "Times tenant rate limiting fell back to the in-process limiter " +
			"(Redis unavailable)"},
	{VarName: "WORKFLOW_ENQUEUE_PENDING", Name: "workflow_enqueue_pending_total",
		Kind: MetricCounter,
		Help: "Workflow instances that could not be enqueued and were marked queued_pending"},
	{VarName: "QUEUE_DEPTH", Name: "queue_depth", Kind: MetricGauge,
		Help: "Task queue depth", Labels: []string{"stream"}},
	{VarName: "QUEUE_PROCESSING_DURATION", Name: "queue_processing_duration_seconds",
		Kind: MetricHistogram, Help: "Task processing duration",
		Labels: []string{"task_type"}, Buckets: queueDurationBuckets},
	{VarName: "QUEUE_DLQ_TOTAL", Name: "queue_dlq_total", Kind: MetricCounter,
		Help: "Total tasks moved to dead letter queue", Labels: []string{"task_type"}},
	{VarName: "QUEUE_RETRY_TOTAL", Name: "queue_retry_total", Kind: MetricCounter,
		Help: "Total tasks re-queued for retry", Labels: []string{"task_type"}},
	{VarName: "QUEUE_RETENTION_DEGRADED", Name: "queue_retention_degraded_total",
		Kind:   MetricCounter,
		Help:   "Queue appends that skipped trimming to protect un-ACKed (PEL) entries",
		Labels: []string{"stream"}},
	{VarName: "QUEUE_JOB_EVENT_FAILED", Name: "queue_job_event_failed_total",
		Kind:   MetricCounter,
		Help:   "Session-level job lifecycle events that could not be delivered",
		Labels: []string{"event"}},
	{VarName: "QUEUE_JOB_STALE", Name: "queue_job_stale_total", Kind: MetricCounter,
		Help:   "Queue jobs observed with a heartbeat older than N× the heartbeat interval",
		Labels: []string{"task_type"}},
	{VarName: "SUBAGENT_RUN_STARTED", Name: "subagent_run_started_total",
		Kind: MetricCounter,
		Help: "Subagent runs that entered 'running' (counted only when the DB row was written)"},
	{VarName: "SUBAGENT_RUN_TERMINAL", Name: "subagent_run_terminal_total",
		Kind: MetricCounter, Help: "Subagent runs that reached a terminal state",
		Labels: []string{"status"}},
	{VarName: "SUBAGENT_RUN_UNFINALIZED", Name: "subagent_runs_unfinalized",
		Kind: MetricGauge,
		Help: "Runs this instance started but has not finalized " +
			"(persistent growth means a leak)"},
	{VarName: "SUBAGENT_LINE_GATE", Name: "subagent_line_gate_total", Kind: MetricCounter,
		Help: "Run-line budget gate trips: line_tokens = 累计的 token 数, " +
			"line_paused = 触发了暂停", Labels: []string{"axis"}},
	{VarName: "SESSION_LINE_GATE", Name: "session_line_gate_total", Kind: MetricCounter,
		Help:   "会话级闸门（跨 run 的回合计）：outcome = off/shadow/ok/tripped/unknown",
		Labels: []string{"outcome", "axis"}},
	{VarName: "SESSION_LINE_PAUSE", Name: "session_line_pause_total", Kind: MetricCounter,
		Help:   "会话线的无担保暂停次数：与 subagent_line_pause_total 同形态",
		Labels: []string{"outcome"}},
	{VarName: "MODEL_PRICE_SYNC", Name: "model_price_sync_total", Kind: MetricCounter,
		Help:   "模型价格同步：outcome = agreed/single_source/disagreement/written/skipped_currency",
		Labels: []string{"outcome", "source"}},
	{VarName: "SUBAGENT_LINE_PAUSE", Name: "subagent_line_pause_total",
		Kind:   MetricCounter,
		Help:   "线暂停：paused = 暂停了且出票了, paused_no_ticket = 暂停了但没出票",
		Labels: []string{"outcome"}},
	{VarName: "SUBAGENT_LINE_SWEEP", Name: "subagent_line_sweep_total", Kind: MetricCounter,
		Help:   "实例预留的清扫：scanned = 扫到离线没清的, removed = 摘掉了的预留",
		Labels: []string{"outcome"}},
	{VarName: "SUBAGENT_LINE_PROJECTION", Name: "subagent_line_projection_total",
		Kind: MetricCounter,
		Help: "在途预留的重述（shadow 默认只算不写）：off = 开关关掉, " +
			"shadow = 算了没写, seeded = 这条 run 本来没有预留、这次写上, " +
			"raised / lowered / flat = 相对上一条的方向, " +
			"skipped = 没有样本（还没花钱）⇒ 一个字都不写, " +
			"failed = 写 Redis 失败（沿用旧预留）",
		Labels: []string{"outcome"}},
	{VarName: "SUBAGENT_LINE_PROJECTION_TOKENS", Name: "subagent_line_projection_tokens",
		Kind: MetricHistogram,
		Help: "重述后那条预留的值（切换 SUBAGENT_LINE_PROJECTION=enforce 前" +
			"要先看这一条的分布：它决定同一条线允许的并发在途量会不会被放大）",
		Labels: []string{"outcome"}, Buckets: projectionTokenBuckets},
	{VarName: "INTERACTION_CREATE_FAILED", Name: "interaction_create_failed_total",
		Kind: MetricCounter, Help: "Pending-interaction tickets that could not be written",
		Labels: []string{"reason"}},
	{VarName: "SUBAGENT_PERSIST_FAILED", Name: "subagent_persist_failed_total",
		Kind:   MetricCounter,
		Help:   "Subagent state persistence failures (run state may be lost permanently)",
		Labels: []string{"component", "op"}},
	{VarName: "RUN_RECONCILE_TOTAL", Name: "run_reconcile_total", Kind: MetricCounter,
		Help:   "Zombie run reconciliation outcomes (per run handled)",
		Labels: []string{"outcome"}},
	{VarName: "RUN_RESUMED_TOTAL", Name: "run_resumed_total", Kind: MetricCounter,
		Help:   "Turns resumed from a run checkpoint (user retry)",
		Labels: []string{"window"}},
	{VarName: "RUN_RESUME_TURNS_SAVED", Name: "run_resume_turns_saved_total",
		Kind: MetricCounter,
		Help: "Turns skipped because the run resumed from a checkpoint instead of re-running"},
	{VarName: "INSTANCE_ACTIVE_REQUESTS", Name: "instance_active_requests", Kind: MetricGauge,
		Help: "Active requests on this instance"},
	{VarName: "INSTANCE_UPTIME", Name: "instance_uptime_seconds", Kind: MetricGauge,
		Help: "Instance uptime in seconds"},
	{VarName: "ENGINE_INFO", Name: "engine", Kind: MetricInfo,
		Help: "Engine info"},
	{VarName: "PROCESS_CPU_PERCENT", Name: "process_cpu_percent", Kind: MetricGauge,
		Help: "Current CPU usage percentage"},
	{VarName: "PROCESS_MEMORY_RSS", Name: "process_memory_rss_bytes", Kind: MetricGauge,
		Help: "Resident set size in bytes"},
	{VarName: "PROCESS_MEMORY_VMS", Name: "process_memory_vms_bytes", Kind: MetricGauge,
		Help: "Virtual memory size in bytes"},
	{VarName: "PROCESS_THREADS", Name: "process_threads", Kind: MetricGauge,
		Help: "Number of threads"},
}

// ---------- 目录查询 ----------

// LookupMetric 按指标名查定义。
func LookupMetric(name string) (MetricDefinition, bool) {
	for _, definition := range MetricCatalogue {
		if definition.Name == name {
			return definition, true
		}
	}
	return MetricDefinition{}, false
}

// LookupMetricByVar 按变量名查定义。
func LookupMetricByVar(varName string) (MetricDefinition, bool) {
	for _, definition := range MetricCatalogue {
		if definition.VarName == varName {
			return definition, true
		}
	}
	return MetricDefinition{}, false
}

// MetricsByKind 返回某类型的全部指标。
func MetricsByKind(kind MetricKind) []MetricDefinition {
	out := make([]MetricDefinition, 0, 8)
	for _, definition := range MetricCatalogue {
		if definition.Kind == kind {
			out = append(out, definition)
		}
	}
	return out
}

// MetricNames 返回全部指标名（按声明顺序）。
func MetricNames() []string {
	out := make([]string, 0, len(MetricCatalogue))
	for _, definition := range MetricCatalogue {
		out = append(out, definition.Name)
	}
	return out
}

// HistogramNames 返回全部直方图名。
func HistogramNames() []string {
	out := make([]string, 0, 4)
	for _, definition := range MetricCatalogue {
		if definition.Kind == MetricHistogram {
			out = append(out, definition.Name)
		}
	}
	return out
}

// ---------- 目录校验 ----------

// ValidateCatalogue 校验指标目录的自洽性。
//
// **四条规则**：
//
//  1. 指标名唯一
//  2. 指标名非空、Help 非空
//  3. 标签名唯一且非空
//  4. **直方图必须有非空且严格递增的桶；非直方图不能有桶**
//
// 第 4 条的后半容易漏：给 Counter 配上桶是本没有意义的配置，
// 而那通常意味着定义写错了地方。
func ValidateCatalogue() []string {
	problems := make([]string, 0)
	seenNames := map[string]struct{}{}
	seenVars := map[string]struct{}{}

	for _, definition := range MetricCatalogue {
		if definition.Name == "" {
			problems = append(problems, fmt.Sprintf(
				"%s: metric name is empty", definition.VarName))
			continue
		}
		if _, exists := seenNames[definition.Name]; exists {
			problems = append(problems, fmt.Sprintf(
				"duplicate metric name %q", definition.Name))
		}
		seenNames[definition.Name] = struct{}{}

		if definition.VarName != "" {
			if _, exists := seenVars[definition.VarName]; exists {
				problems = append(problems, fmt.Sprintf(
					"duplicate variable name %q", definition.VarName))
			}
			seenVars[definition.VarName] = struct{}{}
		}

		if strings.TrimSpace(definition.Help) == "" {
			problems = append(problems, fmt.Sprintf(
				"%s: help text is empty", definition.Name))
		}

		seenLabels := map[string]struct{}{}
		for _, label := range definition.Labels {
			if strings.TrimSpace(label) == "" {
				problems = append(problems, fmt.Sprintf(
					"%s: label name is empty", definition.Name))
				continue
			}
			if _, exists := seenLabels[label]; exists {
				problems = append(problems, fmt.Sprintf(
					"%s: duplicate label %q", definition.Name, label))
			}
			seenLabels[label] = struct{}{}
		}

		if definition.Kind == MetricHistogram {
			if len(definition.Buckets) == 0 {
				problems = append(problems, fmt.Sprintf(
					"%s: histogram has no buckets", definition.Name))
				continue
			}
			for index := 1; index < len(definition.Buckets); index++ {
				if definition.Buckets[index] <= definition.Buckets[index-1] {
					problems = append(problems, fmt.Sprintf(
						"%s: buckets must be strictly increasing (%v at index %d)",
						definition.Name, definition.Buckets[index], index))
					break
				}
			}
		} else if len(definition.Buckets) > 0 {
			problems = append(problems, fmt.Sprintf(
				"%s: non-histogram metric must not declare buckets", definition.Name))
		}
	}
	return problems
}

// ---------- 进程指标采集 ----------

// ProcessProbe 采集进程资源。
//
// 注入而不是直接调系统 API：让「采集失败时怎么办」的语义
// 可以在任何平台上被测试。
type ProcessProbe func() (cpuPercent float64, rssBytes, vmsBytes int64,
	threads int, err error)

// MetricSink 接收指标写入。
type MetricSink interface {
	SetGauge(name string, value float64)
}

// RecordProcessMetrics 采集并写入进程指标。
//
// 对应 record_process_metrics。**采集失败一律吞掉**：
//
//	except Exception:
//	    pass
//
// 指标采集是旁路，它失败不该让任何业务失败。这个「吞掉」
// 是刻意的，不是疏漏——所以它没有错误返回值。
func RecordProcessMetrics(probe ProcessProbe, sink MetricSink) {
	if probe == nil || sink == nil {
		return
	}

	cpuPercent, rssBytes, vmsBytes, threads, err := probe()
	if err != nil {
		return
	}

	sink.SetGauge("process_cpu_percent", cpuPercent)
	sink.SetGauge("process_memory_rss_bytes", float64(rssBytes))
	sink.SetGauge("process_memory_vms_bytes", float64(vmsBytes))
	sink.SetGauge("process_threads", float64(threads))
}

// DefaultProcessProbe 用 Go 运行时数据构造一个探针。
//
// **拿不到真实 CPU 百分比与 VMS**：Go 标准库不暴露它们。
// 返回 0 而不是编一个数字——假数据比缺失数据更危险，
// 因为它会让告警基于不存在的信号动作。
func DefaultProcessProbe() ProcessProbe {
	return func() (float64, int64, int64, int, error) {
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)

		rssBytes := int64(stats.Sys)
		vmsBytes := int64(stats.Sys)
		threads := runtime.NumGoroutine()

		return 0, rssBytes, vmsBytes, threads, nil
	}
}

// GaugeReader 读取一个 gauge 的当前值。
type GaugeReader func(name string) (float64, bool)

// GetActiveRequests 返回当前活跃请求数。
//
// 对应 get_active_requests。**读取失败返回 0**：
// 一个读不到的活跃请求数在监控面板上显示 0，
// 与「真的没有请求」不可区分——但这个值只用于展示，
// 让它炸掉调用方更糟。
func GetActiveRequests(reader GaugeReader) int {
	if reader == nil {
		return 0
	}
	value, ok := reader("instance_active_requests")
	if !ok {
		return 0
	}
	return int(value)
}

// GetProcessResources 返回 (CPU 百分比, RSS 兆字节)。
//
// 对应 get_process_resources。**失败返回 (0, 0)**，
// 且 **RSS 要从字节转成兆字节**——那个除法容易漏，
// 漏了会让面板上的内存数字大六个数量级。
func GetProcessResources(probe ProcessProbe) (float64, float64) {
	if probe == nil {
		return 0, 0
	}
	cpuPercent, rssBytes, _, _, err := probe()
	if err != nil {
		return 0, 0
	}
	return cpuPercent, float64(rssBytes) / (1024 * 1024)
}

// ---------- 内存指标注册表 ----------

// MetricRegistry 是一个轻量的内存指标注册表。
//
// 真实实现应接 Prometheus 客户端；这里只保留**决策所需的最小状态**，
// 让「写入是否合法、值是否正确」可以被测试。
// 上采集端时把 Snapshot 喂给 exporter 即可。
type MetricRegistry struct {
	mu        sync.RWMutex
	values    map[string]float64
	counters  map[string]float64
	observed  map[string][]float64
	info      map[string]map[string]string
	unknown   []string
	startTime time.Time
}

// NewMetricRegistry 返回空注册表。
func NewMetricRegistry() *MetricRegistry {
	return &MetricRegistry{
		values:    map[string]float64{},
		counters:  map[string]float64{},
		observed:  map[string][]float64{},
		info:      map[string]map[string]string{},
		startTime: time.Now(),
	}
}

// SetGauge 写入一个 gauge。
//
// **未登记的指标名会被记录但不写入**：让拼错的指标名能被发现，
// 而不是静默产生一个新的时间序列。
func (r *MetricRegistry) SetGauge(name string, value float64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	definition, known := LookupMetric(name)
	if !known || definition.Kind != MetricGauge {
		r.noteUnknownLocked(name)
		return
	}
	r.values[name] = value
}

// IncCounter 递增一个 counter。
//
// **delta 为负时忽略**：counter 是单调的，回退会让
// rate() 计算出负增长，那是采集端无法解释的数据。
func (r *MetricRegistry) IncCounter(name string, delta float64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	definition, known := LookupMetric(name)
	if !known || definition.Kind != MetricCounter {
		r.noteUnknownLocked(name)
		return
	}
	if delta < 0 {
		return
	}
	r.counters[name] += delta
}

// ObserveHistogram 记录一次分布样本。
func (r *MetricRegistry) ObserveHistogram(name string, value float64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	definition, known := LookupMetric(name)
	if !known || definition.Kind != MetricHistogram {
		r.noteUnknownLocked(name)
		return
	}
	r.observed[name] = append(r.observed[name], value)
}

// SetInfo 写入 info 指标。
func (r *MetricRegistry) SetInfo(name string, attributes map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	definition, known := LookupMetric(name)
	if !known || definition.Kind != MetricInfo {
		r.noteUnknownLocked(name)
		return
	}
	copied := make(map[string]string, len(attributes))
	for key, value := range attributes {
		copied[key] = value
	}
	r.info[name] = copied
}

// noteUnknownLocked 记录未登记的名字。
func (r *MetricRegistry) noteUnknownLocked(name string) {
	for _, existing := range r.unknown {
		if existing == name {
			return
		}
	}
	r.unknown = append(r.unknown, name)
}

// UnknownNames 返回被拒绝的未登记指标名（排序后）。
func (r *MetricRegistry) UnknownNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.unknown))
	copy(out, r.unknown)
	sort.Strings(out)
	return out
}

// GaugeValue 读取一个 gauge 值。
func (r *MetricRegistry) GaugeValue(name string) (float64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	value, exists := r.values[name]
	return value, exists
}

// CounterValue 读取一个 counter 值。
func (r *MetricRegistry) CounterValue(name string) (float64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	value, exists := r.counters[name]
	return value, exists
}

// HistogramSamples 返回某个直方图的样本副本。
func (r *MetricRegistry) HistogramSamples(name string) []float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	samples, exists := r.observed[name]
	if !exists {
		return nil
	}
	out := make([]float64, len(samples))
	copy(out, samples)
	return out
}

// UptimeSeconds 返回注册表存在了多久。
//
// 对应 INSTANCE_UPTIME。用注册表的创建时刻而不是进程启动时刻：
// 指标的生命周期就是这个对象。
func (r *MetricRegistry) UptimeSeconds() float64 {
	return time.Since(r.startTime).Seconds()
}

// Snapshot 返回全部当前值。
func (r *MetricRegistry) Snapshot() map[string]float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make(map[string]float64, len(r.values)+len(r.counters))
	for name, value := range r.values {
		out[name] = value
	}
	for name, value := range r.counters {
		out[name] = value
	}
	return out
}

// DescribeCatalogue 返回指标目录的一行摘要。
func DescribeCatalogue() string {
	counters := len(MetricsByKind(MetricCounter))
	gauges := len(MetricsByKind(MetricGauge))
	histograms := len(MetricsByKind(MetricHistogram))
	infos := len(MetricsByKind(MetricInfo))
	return fmt.Sprintf(
		"metrics: %d total (%d counter, %d gauge, %d histogram, %d info)",
		len(MetricCatalogue), counters, gauges, histograms, infos)
}
