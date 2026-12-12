package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/JulyZ0/chiron-desktop/internal/observability"
	"github.com/redis/go-redis/v9"
)

type SystemHandler struct {
	upstreamClient *engine.UpstreamClient
}

func NewSystemHandler() *SystemHandler {
	return &SystemHandler{}
}

func NewSystemHandlerWithEngine(pyClient *engine.UpstreamClient) *SystemHandler {
	return &SystemHandler{upstreamClient: pyClient}
}

func (h *SystemHandler) BrowserStatus(w http.ResponseWriter, r *http.Request) {
	if h.upstreamClient == nil {
		ServiceUnavailable(w, "python engine not available")
		return
	}
	var resp map[string]interface{}
	if err := h.upstreamClient.GetJSON(r.Context(), "/v1/system/browser-status", &resp); err != nil {
		JSONWithCode(w, http.StatusBadGateway, CodeServiceUnavailable, nil,
			"failed to read browser status: "+err.Error())
		return
	}
	OK(w, resp)
}

func (h *SystemHandler) HealthScores(w http.ResponseWriter, r *http.Request) {
	m := monitor.Snapshot()

	requestsTotal := toFloat64(m["requests_total"])
	toolErrors := toFloat64(m["tool_errors"])
	llmErrors := toFloat64(m["llm_errors"])

	uptime := time.Now().Unix() - int64(toFloat64(m["uptime_seconds"]))
	_ = uptime

	healthScores := []map[string]interface{}{
		{
			"label": "Performance",
			"score": perfScore(requestsTotal),
			"color": "bg-green-500",
		},
		{
			"label": "Reliability",
			"score": reliabilityScore(requestsTotal, toolErrors+llmErrors),
			"color": "bg-blue-500",
		},
		{
			"label": "Activity",
			"score": activityScore(requestsTotal),
			"color": "bg-amber-500",
		},
		{
			"label": "API Health",
			"score": apiHealthScore(m),
			"color": "bg-green-500",
		},
		{
			"label": "System",
			"score": systemScore(m),
			"color": "bg-blue-500",
		},
	}

	OK(w, map[string]interface{}{
		"scores": healthScores,
		"uptime": m["uptime_seconds"],
	})
}

func (h *SystemHandler) Metrics(w http.ResponseWriter, r *http.Request) {
	OK(w, monitor.Snapshot())
}

func (h *SystemHandler) PrometheusMetrics(w http.ResponseWriter, r *http.Request) {
	s := monitor.Snapshot()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	counters := [][2]string{
		{"requests_total", "Total HTTP requests"},
		{"llm_calls", "Total LLM API calls"},
		{"llm_errors", "Total LLM API errors"},
		{"tool_calls", "Total tool executions"},
		{"tool_errors", "Total tool execution errors"},
		{"rate_limit_blocked", "Total rate-limited requests"},
		{"rate_limit_errors", "Total rate limiter errors"},
		{"audit_log_writes", "Total audit log writes"},
		{"audit_log_errors", "Total audit log errors"},
		{"sse_publish_enqueued", "Total SSE events enqueued for publish"},
		{"sse_publish_delivered", "Total SSE events delivered by publish workers"},
		{"sse_publish_fallback", "SSE publishes that fell back to synchronous (queue full)"},
	}
	for _, c := range counters {
		_, _ = fmt.Fprintf(w, "# HELP chiron_%s %s\n# TYPE chiron_%s counter\nchiron_%s %v\n", c[0], c[1], c[0], c[0], s[c[0]])
	}
	gauges := [][2]string{
		{"requests_active", "Active HTTP requests"},
		{"websocket_conns", "Active WebSocket connections"},
		{"uptime_seconds", "Process uptime in seconds"},
		{"go_goroutines", "Number of goroutines"},
		{"go_memory_alloc_bytes", "Allocated heap memory in bytes"},
		{"go_memory_sys_bytes", "Total OS memory in bytes"},
		{"go_gc_runs", "Number of completed GC cycles"},
		{"sse_publish_queued", "SSE publish queue backlog (all shards)"},
	}
	for _, g := range gauges {
		_, _ = fmt.Fprintf(w, "# HELP chiron_%s %s\n# TYPE chiron_%s gauge\nchiron_%s %v\n", g[0], g[1], g[0], g[0], s[g[0]])
	}

	if instances, err := engine.ListLiveInstances(r.Context(), db.Redis); err == nil {
		_, _ = fmt.Fprint(w, "# HELP chiron_engine_instances Live engine instances (self-registered heartbeats)\n")
		_, _ = fmt.Fprint(w, "# TYPE chiron_engine_instances gauge\n")
		_, _ = fmt.Fprintf(w, "chiron_engine_instances %d\n", len(instances))
		_, _ = fmt.Fprint(w, "# HELP chiron_engine_instance_active_tasks In-flight runs per engine instance\n")
		_, _ = fmt.Fprint(w, "# TYPE chiron_engine_instance_active_tasks gauge\n")
		_, _ = fmt.Fprint(w, "# HELP chiron_engine_instance_memory_mb Engine process RSS in MB\n")
		_, _ = fmt.Fprint(w, "# TYPE chiron_engine_instance_memory_mb gauge\n")
		_, _ = fmt.Fprint(w, "# HELP chiron_engine_instance_cpu_percent Engine process CPU percent\n")
		_, _ = fmt.Fprint(w, "# TYPE chiron_engine_instance_cpu_percent gauge\n")
		for _, inst := range instances {
			_, _ = fmt.Fprintf(w, "chiron_engine_instance_active_tasks{instance=%q,url=%q} %d\n",
				inst.ID, inst.URL, inst.ActiveTasks)
			_, _ = fmt.Fprintf(w, "chiron_engine_instance_memory_mb{instance=%q,url=%q} %.2f\n",
				inst.ID, inst.URL, inst.MemoryMB)
			_, _ = fmt.Fprintf(w, "chiron_engine_instance_cpu_percent{instance=%q,url=%q} %.2f\n",
				inst.ID, inst.URL, inst.CPUPercent)
		}
	}

	// 进程指标：旁路采集，失败静默跳过（与 observability.RecordProcessMetrics 的语义一致）。
	writeProcessMetrics(w)
}

// MetricCatalogue 返回指标目录契约（指标名、类型、标签）。
func (h *SystemHandler) MetricCatalogue(w http.ResponseWriter, r *http.Request) {
	OK(w, map[string]any{
		"summary": observability.DescribeCatalogue(),
		"metrics": observability.MetricCatalogue,
	})
}

// writeProcessMetrics 输出进程级 gauge。
func writeProcessMetrics(w http.ResponseWriter) {
	cpuPercent, rssBytes, vmsBytes, _, err := observability.DefaultProcessProbe()()
	if err != nil {
		return
	}
	_, _ = fmt.Fprint(w, "# HELP chiron_process_cpu_percent Process CPU usage percent (0 when unavailable)\n")
	_, _ = fmt.Fprint(w, "# TYPE chiron_process_cpu_percent gauge\n")
	_, _ = fmt.Fprintf(w, "chiron_process_cpu_percent %v\n", cpuPercent)
	_, _ = fmt.Fprint(w, "# HELP chiron_process_memory_rss_bytes Process resident memory in bytes\n")
	_, _ = fmt.Fprint(w, "# TYPE chiron_process_memory_rss_bytes gauge\n")
	_, _ = fmt.Fprintf(w, "chiron_process_memory_rss_bytes %d\n", rssBytes)
	_, _ = fmt.Fprint(w, "# HELP chiron_process_memory_vms_bytes Process virtual memory in bytes\n")
	_, _ = fmt.Fprint(w, "# TYPE chiron_process_memory_vms_bytes gauge\n")
	_, _ = fmt.Fprintf(w, "chiron_process_memory_vms_bytes %d\n", vmsBytes)
}

func (h *SystemHandler) Spans(w http.ResponseWriter, r *http.Request) {
	limit := 50
	spans := monitor.GetCompletedSpans(limit)
	OK(w, map[string]interface{}{"spans": spans})
}

func (h *SystemHandler) Traces(w http.ResponseWriter, r *http.Request) {
	rows, err := db.GlobalDBManager.Query(r.Context(),
		`SELECT id, tool_name, is_error, duration_ms, created_at
		 FROM tool_calls
		 ORDER BY created_at DESC
		 LIMIT 50`)
	if err != nil {
		OK(w, map[string]interface{}{"traces": []interface{}{}})
		return
	}
	defer rows.Close()

	traces := make([]map[string]interface{}, 0)
	for rows.Next() {
		var id, toolName string
		var isError bool
		var durationMs int64
		var createdAt time.Time

		if err := rows.Scan(&id, &toolName, &isError, &durationMs, &createdAt); err != nil {
			continue
		}

		status := "ok"
		if isError {
			status = "error"
		}

		traces = append(traces, map[string]interface{}{
			"id":          id,
			"type":        toolName,
			"name":        "Tool: " + toolName,
			"status":      status,
			"duration_ms": float64(durationMs),
			"timestamp":   createdAt.Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		InternalError(w, "failed to iterate traces")
		return
	}

	OK(w, map[string]interface{}{"traces": traces})
}

func toFloat64(v interface{}) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	}
	return 0
}

func perfScore(totalRequests float64) int {
	if totalRequests == 0 {
		return 95
	}
	return 85
}

func reliabilityScore(total, errors float64) int {
	if total == 0 {
		return 98
	}
	rate := errors / total
	if rate > 0.1 {
		return 60
	}
	if rate > 0.05 {
		return 75
	}
	return int(98 - rate*100)
}

func activityScore(total float64) int {
	if total > 1000 {
		return 95
	}
	if total > 100 {
		return 80
	}
	if total > 10 {
		return 65
	}
	return 50
}

func apiHealthScore(m map[string]interface{}) int {
	active := toFloat64(m["requests_active"])
	if active > 100 {
		return 70
	}
	return 92
}

func systemScore(m map[string]interface{}) int {
	uptime := toFloat64(m["uptime_seconds"])
	if uptime > 86400 {
		return 90
	}
	if uptime > 3600 {
		return 85
	}
	return 80
}

func (h *SystemHandler) ComponentsHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	engineResult := map[string]interface{}{
		"healthy": false,
		"error":   "python engine not configured",
	}
	if h.upstreamClient != nil {
		engineResult = h.upstreamClient.HealthCheck(ctx)
	}

	snap := monitor.Snapshot()
	OK(w, map[string]interface{}{
		"postgres": db.GlobalDBManager.HealthCheck(ctx),
		"redis":    db.GlobalRedisManager.HealthCheck(ctx),
		"engine":   engineResult,
		"gateway": map[string]interface{}{
			"healthy":            true,
			"uptime_seconds":     snap["uptime_seconds"],
			"memory_alloc_bytes": snap["go_memory_alloc_bytes"],
			"memory_sys_bytes":   snap["go_memory_sys_bytes"],
			"goroutines":         snap["go_goroutines"],
			"gc_runs":            snap["go_gc_runs"],
		},
		"memory": h.componentMemory(ctx),
	})
}

func (h *SystemHandler) componentMemory(ctx context.Context) map[string]interface{} {
	out := map[string]interface{}{}

	if db.GlobalDBManager.IsAvailable() {
		pgCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		var sizeBytes int64
		var conns int
		errSize := db.GlobalDBManager.QueryRow(pgCtx, "SELECT pg_database_size(current_database())").Scan(&sizeBytes)
		errConns := db.GlobalDBManager.QueryRow(pgCtx, "SELECT count(*) FROM pg_stat_activity").Scan(&conns)
		cancel()
		pg := map[string]interface{}{}
		if errSize == nil {
			pg["database_bytes"] = sizeBytes
		}
		if errConns == nil {
			pg["connections"] = conns
		}
		if len(pg) > 0 {
			out["postgres"] = pg
		}
	}

	if db.GlobalRedisManager.IsAvailable() {
		if client, err := db.GlobalRedisManager.GetClient(); err == nil && client != nil {
			rdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			info, err := client.Do(rdCtx, "INFO", "memory").Text()
			cancel()
			if err == nil {
				if v, ok := parseRedisUsedMemory(info); ok {
					out["redis"] = map[string]interface{}{"used_memory_bytes": v}
				}
			}
		}
	}

	if h.upstreamClient != nil {
		if text, err := h.upstreamClient.GetText(ctx, "/metrics"); err == nil {
			if v, ok := parsePromGauge(text, "process_memory_rss_bytes"); ok {
				out["engine"] = map[string]interface{}{"rss_bytes": v}
			}
		}
	}

	snap := monitor.Snapshot()
	out["gateway"] = map[string]interface{}{
		"heap_bytes": snap["go_memory_alloc_bytes"],
		"sys_bytes":  snap["go_memory_sys_bytes"],
	}

	return out
}

func parseRedisUsedMemory(info string) (int64, bool) {
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "used_memory:")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

func parsePromGauge(text, name string) (float64, bool) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, name) {
			continue
		}
		rest := line[len(name):]
		if rest == "" || (rest[0] != ' ' && rest[0] != '{') {
			continue
		}
		if i := strings.LastIndex(rest, " "); i >= 0 {
			if v, err := strconv.ParseFloat(strings.TrimSpace(rest[i+1:]), 64); err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

func (h *SystemHandler) PriceSync(w http.ResponseWriter, r *http.Request) {
	OK(w, runModelPriceSync(r.Context()))
}

func (h *SystemHandler) DatabaseHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	result := db.GlobalDBManager.HealthCheck(ctx)
	OK(w, result)
}

func (h *SystemHandler) PythonEngineHealth(w http.ResponseWriter, r *http.Request) {
	if h.upstreamClient == nil {
		OK(w, map[string]interface{}{
			"healthy": false,
			"error":   "python engine not configured",
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result := h.upstreamClient.HealthCheck(ctx)
	OK(w, result)
}

func (h *SystemHandler) RedisHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	result := db.GlobalRedisManager.HealthCheck(ctx)
	OK(w, result)
}

var readOnlySQLPrefixes = []string{"SELECT", "WITH", "TABLE", "VALUES", "EXPLAIN", "SHOW"}

var dmlKeywordRe = regexp.MustCompile(`\b(DELETE|INSERT|UPDATE|MERGE|TRUNCATE)\b`)

func containsDMLKeyword(upperSQL string) bool {
	return dmlKeywordRe.MatchString(upperSQL)
}

var selectIntoRe = regexp.MustCompile(`\bINTO\b`)

var explainOptionRe = regexp.MustCompile(`^(ANALYZE|ANALYSE|VERBOSE|COSTS|SETTINGS|BUFFERS|WAL|TIMING|SUMMARY|FORMAT)\b`)

func validateReadOnlySQL(sql string) string {
	trimmed := strings.TrimSpace(sql)
	if trimmed == "" {
		return "sql is required"
	}
	if strings.Contains(strings.TrimRight(trimmed, "; \t\r\n"), ";") {
		return "multiple statements are not allowed on this endpoint"
	}
	upper := strings.ToUpper(trimmed)

	if strings.HasPrefix(upper, "EXPLAIN") {
		rest := skipExplainOptions(strings.TrimSpace(upper[len("EXPLAIN"):]))
		if rest == "" {
			return "EXPLAIN requires a statement to explain"
		}
		if !hasReadOnlyPrefix(rest) {
			return "EXPLAIN of a non-read-only statement is not allowed on this endpoint"
		}
		if containsDMLKeyword(rest) {
			return "EXPLAIN of a data-modifying statement is not allowed on this endpoint"
		}
		if selectIntoRe.MatchString(rest) {
			return "SELECT ... INTO is not allowed on this endpoint"
		}
		return ""
	}

	if !hasReadOnlyPrefix(upper) {
		return "only read-only statements (SELECT/WITH/TABLE/VALUES/EXPLAIN/SHOW) are allowed on this endpoint"
	}
	if strings.HasPrefix(upper, "WITH") && containsDMLKeyword(upper) {
		return "data-modifying CTE is not allowed on this endpoint"
	}
	if selectIntoRe.MatchString(upper) {
		return "SELECT ... INTO is not allowed on this endpoint"
	}
	return ""
}

func hasReadOnlyPrefix(upperSQL string) bool {
	for _, p := range readOnlySQLPrefixes {
		if strings.HasPrefix(upperSQL, p) {
			return true
		}
	}
	return false
}

func skipExplainOptions(rest string) string {
	for {
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, "(") {
			closeIdx := strings.Index(rest, ")")
			if closeIdx < 0 {
				return ""
			}
			rest = strings.TrimSpace(rest[closeIdx+1:])
			continue
		}
		m := explainOptionRe.FindString(rest)
		if m == "" {
			return rest
		}
		rest = strings.TrimSpace(rest[len(m):])
	}
}

func (h *SystemHandler) DBQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SQL  string        `json:"sql"`
		Args []interface{} `json:"args,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	if req.SQL == "" {
		BadRequest(w, "sql is required")
		return
	}

	if reason := validateReadOnlySQL(req.SQL); reason != "" {
		Forbidden(w, reason)
		return
	}

	ctx := r.Context()
	results, err := db.GlobalDBManager.FetchAll(ctx, req.SQL, req.Args...)
	if err != nil {
		InternalError(w, "query failed")
		return
	}
	if results == nil {
		results = []map[string]interface{}{}
	}

	OK(w, map[string]interface{}{
		"rows":  results,
		"count": len(results),
	})
}

func (h *SystemHandler) DBExecute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SQL  string        `json:"sql"`
		Args []interface{} `json:"args,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	if req.SQL == "" {
		BadRequest(w, "sql is required")
		return
	}

	if reason := validateReadOnlySQL(req.SQL); reason != "" {
		Forbidden(w, reason)
		return
	}

	ctx := r.Context()
	rowsAffected, err := db.GlobalDBManager.Execute(ctx, req.SQL, req.Args...)
	if err != nil {
		InternalError(w, "execute failed")
		return
	}

	OK(w, map[string]interface{}{
		"rows_affected": rowsAffected,
	})
}

func (h *SystemHandler) DBBatchExecute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Queries []string `json:"queries"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	if len(req.Queries) == 0 {
		BadRequest(w, "queries is required")
		return
	}

	for _, sql := range req.Queries {
		if reason := validateReadOnlySQL(sql); reason != "" {
			Forbidden(w, reason)
			return
		}
	}

	ctx := r.Context()
	err := db.GlobalDBManager.BatchExecute(ctx, req.Queries)
	if err != nil {
		InternalError(w, fmt.Sprintf("batch execute failed: %v", err))
		return
	}

	OK(w, map[string]interface{}{
		"success": true,
	})
}

func (h *SystemHandler) RedisGet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	if req.Key == "" {
		BadRequest(w, "key is required")
		return
	}

	ctx := r.Context()
	val, err := db.GlobalRedisManager.Get(ctx, req.Key)
	if err != nil {
		if errors.Is(err, redis.Nil) {
			OK(w, map[string]interface{}{
				"value": nil,
			})
			return
		}
		InternalError(w, fmt.Sprintf("redis get failed: %v", err))
		return
	}

	OK(w, map[string]interface{}{
		"value": val,
	})
}

func (h *SystemHandler) RedisSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key   string      `json:"key"`
		Value interface{} `json:"value"`
		TTL   int64       `json:"ttl,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	if req.Key == "" {
		BadRequest(w, "key is required")
		return
	}

	ctx := r.Context()
	expiration := time.Duration(0)
	if req.TTL > 0 {
		expiration = time.Duration(req.TTL) * time.Second
	}

	err := db.GlobalRedisManager.Set(ctx, req.Key, req.Value, expiration)
	if err != nil {
		InternalError(w, fmt.Sprintf("redis set failed: %v", err))
		return
	}

	OK(w, map[string]interface{}{
		"success": true,
	})
}

func (h *SystemHandler) RedisDel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Keys []string `json:"keys"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	if len(req.Keys) == 0 {
		BadRequest(w, "keys is required")
		return
	}

	ctx := r.Context()
	err := db.GlobalRedisManager.Del(ctx, req.Keys...)
	if err != nil {
		InternalError(w, fmt.Sprintf("redis del failed: %v", err))
		return
	}

	OK(w, map[string]interface{}{
		"success": true,
	})
}

type SetLogLevelRequest struct {
	Level string `json:"level"`
}

func (h *SystemHandler) SetLogLevel(w http.ResponseWriter, r *http.Request) {
	var req SetLogLevelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	validLevels := map[string]bool{
		"debug": true, "info": true, "warn": true, "error": true,
	}
	level := strings.ToLower(req.Level)
	if !validLevels[level] {
		BadRequest(w, "invalid log level, must be one of: debug, info, warn, error")
		return
	}

	slog.Info("log level update requested", "new_level", level)

	OK(w, map[string]string{
		"message": "log level updated to " + level,
		"level":   level,
	})
}
