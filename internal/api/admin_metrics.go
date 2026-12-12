package api

import (
	"context"
	"math"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
)

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func snapInt64(v interface{}) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case uint64:
		return int64(n)
	case uint32:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}

func snapFloat64(v interface{}) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	case uint64:
		return float64(n)
	}
	return 0
}

var (
	cpuSampleMu     sync.Mutex
	lastCPUSeconds  float64
	lastCPUSampleAt time.Time
)

func init() {
	if v, ok := readCPUSeconds(); ok {
		lastCPUSeconds = v
		lastCPUSampleAt = time.Now()
	}
}

func readCPUSeconds() (float64, bool) {
	samples := []metrics.Sample{{Name: "/cpu/classes/total:cpu-seconds"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindFloat64 {
		return 0, false
	}
	return samples[0].Value.Float64(), true
}

func processCPUPercent() float64 {
	cur, ok := readCPUSeconds()
	if !ok {
		return 0
	}
	now := time.Now()
	cpuSampleMu.Lock()
	defer cpuSampleMu.Unlock()
	if lastCPUSampleAt.IsZero() {
		lastCPUSeconds, lastCPUSampleAt = cur, now
		return 0
	}
	elapsed := now.Sub(lastCPUSampleAt).Seconds()
	delta := cur - lastCPUSeconds
	lastCPUSeconds, lastCPUSampleAt = cur, now
	if elapsed <= 0 || delta < 0 {
		return 0
	}
	cores := float64(runtime.GOMAXPROCS(0))
	if cores <= 0 {
		cores = 1
	}
	return round2(delta / elapsed / cores * 100)
}

var (
	qpsMu        sync.Mutex
	lastReqTotal int64
	lastReqAt    time.Time
)

func requestsPerSecond(total int64) float64 {
	now := time.Now()
	qpsMu.Lock()
	defer qpsMu.Unlock()
	if lastReqAt.IsZero() || total < lastReqTotal {
		lastReqTotal, lastReqAt = total, now
		return 0
	}
	elapsed := now.Sub(lastReqAt).Seconds()
	delta := total - lastReqTotal
	lastReqTotal, lastReqAt = total, now
	if elapsed <= 0 {
		return 0
	}
	return round2(float64(delta) / elapsed)
}

func redisInfoSection(ctx context.Context, section string) map[string]string {
	if db.Redis == nil {
		return nil
	}
	raw, err := db.Redis.Do(ctx, "INFO", section).Text()
	if err != nil {
		return nil
	}
	out := make(map[string]string, 32)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

func infoInt64(m map[string]string, key string) int64 {
	if m == nil {
		return 0
	}
	n, err := strconv.ParseInt(m[key], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func streamLen(ctx context.Context, key string) int64 {
	if db.Redis == nil {
		return 0
	}
	n, err := db.Redis.Do(ctx, "XLEN", key).Int64()
	if err != nil {
		return 0
	}
	return n
}

type streamGroups struct {
	Groups          int
	Pending         int64
	Lag             int64
	Consumers       int
	LastDeliveredID string
}

func readStreamGroups(ctx context.Context, key string) streamGroups {
	var out streamGroups
	if db.Redis == nil {
		return out
	}
	res, err := db.Redis.Do(ctx, "XINFO", "GROUPS", key).Result()
	if err != nil {
		return out
	}
	groups, ok := res.([]interface{})
	if !ok {
		return out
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
			}
		}
	}
	return out
}

func redisToInt64(v interface{}) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	}
	return 0
}

func recentStreamTasks(ctx context.Context, key string, limit int) []QueueTask {
	out := []QueueTask{}
	if db.Redis == nil {
		return out
	}
	res, err := db.Redis.Do(ctx, "XREVRANGE", key, "+", "-", "COUNT", limit).Result()
	if err != nil {
		return out
	}
	entries, ok := res.([]interface{})
	if !ok {
		return out
	}
	for i, e := range entries {
		pair, ok := e.([]interface{})
		if !ok || len(pair) < 2 {
			continue
		}
		msgID, _ := pair[0].(string)
		task := QueueTask{
			TaskID:   msgID,
			Position: i + 1,
			QueuedAt: streamIDTime(msgID),
		}
		fields, _ := pair[1].([]interface{})
		for j := 0; j+1 < len(fields); j += 2 {
			k, _ := fields[j].(string)
			v, _ := fields[j+1].(string)
			switch k {
			case "type", "event", "event_type":
				if task.Content == "" {
					task.Content = v
				}
			case "user_id", "tenant_id":
				if task.UserID == "" {
					task.UserID = v
				}
			}
		}
		out = append(out, task)
	}
	return out
}

func streamIDTime(id string) string {
	ms, _, ok := strings.Cut(id, "-")
	if !ok {
		return ""
	}
	n, err := strconv.ParseInt(ms, 10, 64)
	if err != nil {
		return ""
	}
	return time.UnixMilli(n).Format(time.RFC3339)
}

type pyEngineInfo struct {
	Version       string  `json:"version"`
	InstanceID    string  `json:"instance_id"`
	UptimeSeconds int64   `json:"uptime_seconds"`
	MemoryMB      float64 `json:"memory_mb"`
	CPUPercent    float64 `json:"cpu_percent"`
	ActiveTasks   int     `json:"active_tasks"`
	Gateway       struct {
		Providers map[string]struct {
			CircuitState      string  `json:"circuit_state"`
			EmbedCircuitState string  `json:"embed_circuit_state"`
			AvgLatencyMs      float64 `json:"avg_latency_ms"`
		} `json:"providers"`
		Cache *struct {
			L1Hits  int64   `json:"l1_hits"`
			L2Hits  int64   `json:"l2_hits"`
			L3Hits  int64   `json:"l3_hits"`
			Misses  int64   `json:"misses"`
			HitRate float64 `json:"hit_rate"`
		} `json:"cache"`
		TenantRoutes int `json:"tenant_routes"`
	} `json:"gateway"`
}

func (h *AdminHandler) fetchPyEngineInfo(ctx context.Context) *pyEngineInfo {
	if h.upstreamClient == nil {
		return nil
	}
	var info pyEngineInfo
	if err := h.upstreamClient.GetJSON(ctx, "/info", &info); err != nil {
		return nil
	}
	return &info
}

func queueBacklog(ctx context.Context) int64 {
	return streamLen(ctx, db.RedisKey(webhookStreamName))
}

func (h *AdminHandler) cacheHitRate(ctx context.Context) float64 {
	info := h.fetchPyEngineInfo(ctx)
	if info == nil || info.Gateway.Cache == nil {
		return 0
	}
	return round2(info.Gateway.Cache.HitRate * 100)
}

func requestLatencyP99Ms() int64 {
	snap := monitor.RequestHistogram.Snapshot()
	if snap == nil {
		return 0
	}
	return snapInt64(snap["p99"])
}
