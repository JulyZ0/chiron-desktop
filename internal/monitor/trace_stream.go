package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// StreamAdder 是写入器需要的最小 Redis 能力。
//
// 不直接依赖 internal/db 是**必须**的：db 的 audit.go 反过来依赖 monitor，
// 两个包互相 import 会成为循环依赖。这里只要一个 XAdd 就够，
// db.RedisClient 天然满足这个接口。
type StreamAdder interface {
	XAdd(ctx context.Context, a *redis.XAddArgs) *redis.StringCmd
}

// TracesStreamTemplate 是租户 trace stream 的键模板。
// 对应 python-engine/app/trace/writer.py:14 的 TRACES_STREAM_TPL。
//
// 按租户分片而不是单一 stream：查询某租户的 trace 时不用扫别人的数据，
// 也便于按租户做保留策略。
const TracesStreamTemplate = "chiron:traces:%s"

// TracesStreamMaxLen 是每个租户 stream 的近似上限。对应源实现的 maxlen=10000。
const TracesStreamMaxLen = 10000

// TenantStream 返回某租户的 trace stream 名。
//
// 对应 writer.py:17。tenant_id 为 0 时落到 "anonymous"——未登录/系统级
// span 不属于任何租户，但也不能丢，否则排障时缺一段。
func TenantStream(tenantID int64) string {
	if tenantID == 0 {
		return fmt.Sprintf(TracesStreamTemplate, "anonymous")
	}
	return fmt.Sprintf(TracesStreamTemplate, strconv.FormatInt(tenantID, 10))
}

// SpanRecord 是一条待写入 Redis 的 span。字段与源实现的 entry 一一对应。
type SpanRecord struct {
	TraceID      string
	SpanName     string
	DurationMS   int64
	Timestamp    float64
	TenantID     int64
	UserID       string
	Metadata     map[string]any
	SpanID       string
	ParentSpanID string
	Kind         string
}

// TraceStreamWriter 把 span 写进 Redis stream。
//
// 与内部 TraceWriter（内存 span）分工不同：
//   - memory：单进程诊断，GetCompletedSpans 直接读
//   - stream：跨实例聚合与持久化，多副本部署时靠它看到全貌
type TraceStreamWriter struct {
	rdb StreamAdder

	// NoRetention 在隐私模式打开时返回 true，此时一律不落盘。
	// 对应源实现的 is_no_retention()。nil 表示总是允许写入。
	NoRetention func() bool

	mu       sync.Mutex
	disabled bool
}

// NewTraceStreamWriter 造一个写入器。rdb 为 nil 时所有写入静默跳过
// （与源实现「Redis 不可用则跳过」一致，但会记一次 debug）。
func NewTraceStreamWriter(rdb StreamAdder, noRetention func() bool) *TraceStreamWriter {
	return &TraceStreamWriter{rdb: rdb, NoRetention: noRetention}
}

func (w *TraceStreamWriter) skip() bool {
	if w == nil {
		return true
	}
	if w.NoRetention != nil && w.NoRetention() {
		return true
	}
	w.mu.Lock()
	disabled := w.disabled
	w.mu.Unlock()
	if disabled {
		return true
	}
	return w.rdb == nil
}

// WriteSpan 写一条 span。
//
// 对应 writer.py:65 的 write_span。三道闸按顺序：
//  1. 隐私模式（no_retention）→ 不写
//  2. Redis 不可用 → 不写
//  3. 写失败 → 记警告，不影响调用方
//
// 写 trace 失败绝不该让业务请求失败——观测性组件的可用性要低于被观测对象。
func (w *TraceStreamWriter) WriteSpan(ctx context.Context, span SpanRecord) {
	if w.skip() {
		return
	}
	if span.Timestamp == 0 {
		span.Timestamp = float64(time.Now().UnixNano()) / 1e9
	}

	if err := w.xadd(ctx, span); err != nil {
		slog.Warn("trace stream write failed", "tenant", span.TenantID, "span", span.SpanName, "err", err)
	}
}

func (w *TraceStreamWriter) xadd(ctx context.Context, span SpanRecord) error {
	metadata := span.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		// metadata 序列化失败不该丢整条 span：用空对象继续。
		encoded = []byte("{}")
	}

	values := map[string]any{
		"trace_id":       span.TraceID,
		"span_name":      span.SpanName,
		"duration_ms":    strconv.FormatInt(span.DurationMS, 10),
		"timestamp":      strconv.FormatFloat(span.Timestamp, 'f', -1, 64),
		"user_id":        span.UserID,
		"metadata":       string(encoded),
		"span_id":        span.SpanID,
		"parent_span_id": span.ParentSpanID,
		"kind":           span.Kind,
	}
	// tenant_id 用字符串：源实现里 0 会写成空串，这里保留数字更便于下游过滤。
	values["tenant_id"] = strconv.FormatInt(span.TenantID, 10)

	_, err = w.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: TenantStream(span.TenantID),
		MaxLen: TracesStreamMaxLen,
		Approx: true,
		Values: values,
	}).Result()
	return err
}

// WriteBatch 批量写 span，按租户分组后各写各的 stream。
//
// 对应 writer.py:109 的 write_batch。分组是必须的：一次批量里可能混着多个
// 租户的 span，而 stream 是按租户分的。
func (w *TraceStreamWriter) WriteBatch(ctx context.Context, spans []SpanRecord) {
	if len(spans) == 0 || w.skip() {
		return
	}

	groups := map[int64][]SpanRecord{}
	for _, span := range spans {
		groups[span.TenantID] = append(groups[span.TenantID], span)
	}

	for tenantID, batch := range groups {
		for _, span := range batch {
			if span.Timestamp == 0 {
				span.Timestamp = float64(time.Now().UnixNano()) / 1e9
			}
			if err := w.xadd(ctx, span); err != nil {
				slog.Warn("trace batch write failed", "tenant", tenantID, "err", err)
				break // 该租户的 redis 大概率也不可用，不再逐条重试
			}
		}
	}
}

// Disable 永久停用写入（例如 Redis 已确认不可用时避免反复重试）。
func (w *TraceStreamWriter) Disable() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.disabled = true
	w.mu.Unlock()
}
