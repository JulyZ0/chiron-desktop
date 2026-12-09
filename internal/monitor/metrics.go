package monitor

import (
	"log/slog"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)


type Histogram struct {
	mu    sync.Mutex
	name  string
	data  []time.Duration
	pos   int
	count int
	max   int
}

func NewHistogram(name string, maxSamples int) *Histogram {
	return &Histogram{
		name: name,
		data: make([]time.Duration, maxSamples),
		max:  maxSamples,
	}
}

func (h *Histogram) Record(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.data[h.pos] = d
	h.pos = (h.pos + 1) % h.max
	if h.count < h.max {
		h.count++
	}
}

func (h *Histogram) Snapshot() map[string]interface{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count == 0 {
		return map[string]interface{}{"name": h.name, "count": 0}
	}
	sorted := make([]time.Duration, h.count)
	start := h.pos - h.count
	if start < 0 {
		start += h.max
	}
	for i := 0; i < h.count; i++ {
		sorted[i] = h.data[(start+i)%h.max]
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return map[string]interface{}{
		"name":  h.name,
		"count": len(sorted),
		"p50":   sorted[len(sorted)*50/100].Milliseconds(),
		"p95":   sorted[len(sorted)*95/100].Milliseconds(),
		"p99":   sorted[len(sorted)*99/100].Milliseconds(),
		"max":   sorted[len(sorted)-1].Milliseconds(),
	}
}

var (
	LLMHistogram     = NewHistogram("llm", 1000)
	ToolHistogram    = NewHistogram("tool", 1000)
	RequestHistogram = NewHistogram("request", 1000)
)

type Metrics struct {
	RequestsTotal      atomic.Int64
	RequestsActive     atomic.Int64
	LLMCallsTotal      atomic.Int64
	LLMErrorsTotal     atomic.Int64
	ToolCallsTotal     atomic.Int64
	ToolErrorsTotal    atomic.Int64
	RateLimitBlocked   atomic.Int64
	RateLimitErrors    atomic.Int64
	AuditLogWrites     atomic.Int64
	AuditLogErrors     atomic.Int64
	WebSocketConns     atomic.Int64
	StartTime          time.Time
}

var Global = &Metrics{StartTime: time.Now()}

func IncRequests() {
	Global.RequestsTotal.Add(1)
	Global.RequestsActive.Add(1)
}

func DecRequests() {
	Global.RequestsActive.Add(-1)
}

func IncLLMCall() {
	Global.LLMCallsTotal.Add(1)
}

func RecordLLMDuration(d time.Duration) {
	LLMHistogram.Record(d)
}

func IncLLMError() {
	Global.LLMErrorsTotal.Add(1)
}

func IncToolCall() {
	Global.ToolCallsTotal.Add(1)
}

func RecordToolDuration(d time.Duration) {
	ToolHistogram.Record(d)
}

func IncToolError() {
	Global.ToolErrorsTotal.Add(1)
}

func IncRateLimitBlocked() {
	Global.RateLimitBlocked.Add(1)
}

func IncRateLimitError() {
	Global.RateLimitErrors.Add(1)
}

func IncAuditLogWrite() {
	Global.AuditLogWrites.Add(1)
}

func IncAuditLogError() {
	Global.AuditLogErrors.Add(1)
}

func IncWebSocketConn() {
	Global.WebSocketConns.Add(1)
}

func DecWebSocketConn() {
	Global.WebSocketConns.Add(-1)
}

var extraStatsMu sync.RWMutex
var extraStatsFuncs []func() map[string]interface{}

func RegisterExtraStats(fn func() map[string]interface{}) {
	extraStatsMu.Lock()
	defer extraStatsMu.Unlock()
	extraStatsFuncs = append(extraStatsFuncs, fn)
}

func Snapshot() map[string]interface{} {
	snap := map[string]interface{}{
		"requests_total":      Global.RequestsTotal.Load(),
		"requests_active":     Global.RequestsActive.Load(),
		"llm_calls":           Global.LLMCallsTotal.Load(),
		"llm_errors":          Global.LLMErrorsTotal.Load(),
		"tool_calls":          Global.ToolCallsTotal.Load(),
		"tool_errors":         Global.ToolErrorsTotal.Load(),
		"rate_limit_blocked":  Global.RateLimitBlocked.Load(),
		"rate_limit_errors":   Global.RateLimitErrors.Load(),
		"audit_log_writes":    Global.AuditLogWrites.Load(),
		"audit_log_errors":    Global.AuditLogErrors.Load(),
		"websocket_conns":     Global.WebSocketConns.Load(),
		"uptime_seconds":      time.Since(Global.StartTime).Seconds(),
		"started_at":          Global.StartTime.Format(time.RFC3339),
	}
	
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	snap["go_goroutines"] = runtime.NumGoroutine()
	snap["go_memory_alloc_bytes"] = m.Alloc
	snap["go_memory_sys_bytes"] = m.Sys
	snap["go_gc_runs"] = m.NumGC
	
	extraStatsMu.RLock()
	for _, fn := range extraStatsFuncs {
		if m := fn(); m != nil {
			for k, v := range m {
				snap[k] = v
			}
		}
	}
	extraStatsMu.RUnlock()
	return snap
}

func Init() {
	InitWithSpanStore()
	slog.Info("monitor initialized", "started_at", Global.StartTime.Format(time.RFC3339))
}


var (
	costMu           sync.Mutex
	costBySession    = make(map[string]*SessionCostWithTTL)
	maxSessionCosts  = 10000
	sessionCostRing  = make([]string, 10000)
	sessionCostHead  = 0
	sessionCostCount = 0
	sessionCostTTL   = 30 * time.Minute
)

type SessionCostWithTTL struct {
	SessionCost
	ExpiresAt time.Time
}

type SessionCost struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalCalls   int `json:"total_calls"`
}

func RecordSessionUsage(sessionID string, inputTokens, outputTokens int) {
	costMu.Lock()
	defer costMu.Unlock()
	s, ok := costBySession[sessionID]
	if !ok || time.Now().After(s.ExpiresAt) {
		if len(costBySession) >= maxSessionCosts {
			oldest := sessionCostRing[sessionCostHead]
			delete(costBySession, oldest)
			sessionCostHead = (sessionCostHead + 1) % maxSessionCosts
			sessionCostCount--
		}
		s = &SessionCostWithTTL{
			SessionCost: SessionCost{},
			ExpiresAt:   time.Now().Add(sessionCostTTL),
		}
		costBySession[sessionID] = s
		tail := (sessionCostHead + sessionCostCount) % maxSessionCosts
		sessionCostRing[tail] = sessionID
		sessionCostCount++
	} else {
		s.ExpiresAt = time.Now().Add(sessionCostTTL)
	}
	s.InputTokens += inputTokens
	s.OutputTokens += outputTokens
	s.TotalCalls++
}

func GetSessionCost(sessionID string) SessionCost {
	costMu.Lock()
	defer costMu.Unlock()
	if s, ok := costBySession[sessionID]; ok && !time.Now().After(s.ExpiresAt) {
		return s.SessionCost
	}
	return SessionCost{}
}

func AllSessionCosts() map[string]SessionCost {
	costMu.Lock()
	defer costMu.Unlock()
	result := make(map[string]SessionCost, len(costBySession))
	now := time.Now()
	for k, v := range costBySession {
		if now.After(v.ExpiresAt) {
			delete(costBySession, k)
			continue
		}
		result[k] = v.SessionCost
	}
	return result
}

func SnapshotSessionCosts() []map[string]interface{} {
	all := AllSessionCosts()
	result := make([]map[string]interface{}, 0, len(all))
	for sid, cost := range all {
		result = append(result, map[string]interface{}{
			"session_id":    sid,
			"input_tokens":  cost.InputTokens,
			"output_tokens": cost.OutputTokens,
			"total_calls":   cost.TotalCalls,
		})
	}
	return result
}
