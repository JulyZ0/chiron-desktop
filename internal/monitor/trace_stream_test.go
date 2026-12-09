package monitor

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"
)

// fakeAdder 记录所有 XAdd 调用，并可按需返回错误。
type fakeAdder struct {
	mu      sync.Mutex
	calls   []*redis.XAddArgs
	failFor map[string]bool
}

func (f *fakeAdder) XAdd(_ context.Context, args *redis.XAddArgs) *redis.StringCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, args)

	cmd := redis.NewStringCmd(context.Background())
	if f.failFor != nil && f.failFor[args.Stream] {
		cmd.SetErr(context.DeadlineExceeded)
		return cmd
	}
	cmd.SetVal("1-0")
	return cmd
}

func (f *fakeAdder) snapshot() []*redis.XAddArgs {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*redis.XAddArgs, len(f.calls))
	copy(out, f.calls)
	return out
}

func TestTenantStream(t *testing.T) {
	// 0 → anonymous：未登录/系统级 span 不属于任何租户，但也不能丢。
	if got := TenantStream(0); got != "chiron:traces:anonymous" {
		t.Fatalf("tenant 0 应落到 anonymous，实际 %q", got)
	}
	if got := TenantStream(42); got != "chiron:traces:42" {
		t.Fatalf("tenant 42 应为 chiron:traces:42，实际 %q", got)
	}
}

func TestWriteSpanFields(t *testing.T) {
	rdb := &fakeAdder{}
	writer := NewTraceStreamWriter(rdb, nil)

	writer.WriteSpan(context.Background(), SpanRecord{
		TraceID:      "trace-1",
		SpanName:     "llm.call",
		DurationMS:   120,
		TenantID:     7,
		UserID:       "u-1",
		Metadata:     map[string]any{"model": "gpt-4"},
		SpanID:       "span-1",
		ParentSpanID: "span-0",
		Kind:         "client",
	})

	calls := rdb.snapshot()
	if len(calls) != 1 {
		t.Fatalf("应写 1 次，实际 %d", len(calls))
	}
	args := calls[0]
	if args.Stream != "chiron:traces:7" {
		t.Fatalf("stream 应带租户号，实际 %q", args.Stream)
	}
	if args.MaxLen != TracesStreamMaxLen || !args.Approx {
		t.Fatalf("maxlen/approx 不符：%v %v", args.MaxLen, args.Approx)
	}

	values, ok := args.Values.(map[string]any)
	if !ok {
		t.Fatalf("Values 类型不对：%T", args.Values)
	}
	for _, key := range []string{
		"trace_id", "span_name", "duration_ms", "timestamp", "tenant_id",
		"user_id", "metadata", "span_id", "parent_span_id", "kind",
	} {
		if _, exists := values[key]; !exists {
			t.Errorf("缺字段 %q", key)
		}
	}
	if values["trace_id"] != "trace-1" || values["kind"] != "client" {
		t.Fatalf("字段值不对：%v", values)
	}
	// metadata 必须是 JSON 字符串
	var metadata map[string]any
	if err := json.Unmarshal([]byte(values["metadata"].(string)), &metadata); err != nil {
		t.Fatalf("metadata 不是合法 JSON：%v", err)
	}
	if metadata["model"] != "gpt-4" {
		t.Fatalf("metadata 丢失：%v", metadata)
	}
}

// 隐私模式下一律不落盘。
func TestWriteSpanSkipsWhenNoRetention(t *testing.T) {
	rdb := &fakeAdder{}
	writer := NewTraceStreamWriter(rdb, func() bool { return true })
	writer.WriteSpan(context.Background(), SpanRecord{TraceID: "t", SpanName: "s", TenantID: 1})
	writer.WriteBatch(context.Background(), []SpanRecord{{TraceID: "t", SpanName: "s", TenantID: 1}})

	if got := len(rdb.snapshot()); got != 0 {
		t.Fatalf("no_retention 时不该写入，实际 %d 次", got)
	}
}

func TestWriteSpanSkipsWhenRedisNil(t *testing.T) {
	writer := NewTraceStreamWriter(nil, nil)
	// 不该 panic
	writer.WriteSpan(context.Background(), SpanRecord{TraceID: "t", SpanName: "s"})
	writer.WriteBatch(context.Background(), []SpanRecord{{TraceID: "t"}})
}

func TestWriteSpanFillsTimestamp(t *testing.T) {
	rdb := &fakeAdder{}
	writer := NewTraceStreamWriter(rdb, nil)
	writer.WriteSpan(context.Background(), SpanRecord{TraceID: "t", SpanName: "s", TenantID: 1})

	values := rdb.snapshot()[0].Values.(map[string]any)
	ts, ok := values["timestamp"].(string)
	if !ok || ts == "" || ts == "0" {
		t.Fatalf("未给 Timestamp 时应自动填，实际 %q", ts)
	}
}

// 批量写入必须按租户分组：一次批量里可能混着多个租户的 span。
func TestWriteBatchGroupsByTenant(t *testing.T) {
	rdb := &fakeAdder{}
	writer := NewTraceStreamWriter(rdb, nil)

	writer.WriteBatch(context.Background(), []SpanRecord{
		{TraceID: "a", SpanName: "s1", TenantID: 1},
		{TraceID: "b", SpanName: "s2", TenantID: 2},
		{TraceID: "c", SpanName: "s3", TenantID: 1},
		{TraceID: "d", SpanName: "s4", TenantID: 0},
	})

	calls := rdb.snapshot()
	if len(calls) != 4 {
		t.Fatalf("4 条 span 应写 4 次，实际 %d", len(calls))
	}
	streams := map[string]int{}
	for _, call := range calls {
		streams[call.Stream]++
	}
	if streams["chiron:traces:1"] != 2 {
		t.Errorf("租户 1 应写 2 次，实际 %d", streams["chiron:traces:1"])
	}
	if streams["chiron:traces:2"] != 1 {
		t.Errorf("租户 2 应写 1 次，实际 %d", streams["chiron:traces:2"])
	}
	if streams["chiron:traces:anonymous"] != 1 {
		t.Errorf("租户 0 应落到 anonymous，实际 %v", streams)
	}
}

func TestWriteBatchEmptyIsNoop(t *testing.T) {
	rdb := &fakeAdder{}
	writer := NewTraceStreamWriter(rdb, nil)
	writer.WriteBatch(context.Background(), nil)
	if got := len(rdb.snapshot()); got != 0 {
		t.Fatalf("空批量不该写入，实际 %d", got)
	}
}

// 写 trace 失败绝不该 panic，也不该阻断调用方。
func TestWriteSpanSwallowsRedisError(t *testing.T) {
	rdb := &fakeAdder{failFor: map[string]bool{"chiron:traces:1": true}}
	writer := NewTraceStreamWriter(rdb, nil)
	// 不 panic 即通过
	writer.WriteSpan(context.Background(), SpanRecord{TraceID: "t", SpanName: "s", TenantID: 1})
}

func TestDisableStopsWrites(t *testing.T) {
	rdb := &fakeAdder{}
	writer := NewTraceStreamWriter(rdb, nil)
	writer.Disable()
	writer.WriteSpan(context.Background(), SpanRecord{TraceID: "t", SpanName: "s", TenantID: 1})
	if got := len(rdb.snapshot()); got != 0 {
		t.Fatalf("Disable 之后不该写入，实际 %d", got)
	}
}

// metadata 序列化失败时用空对象继续，不能丢整条 span。
func TestWriteSpanBadMetadataStillWrites(t *testing.T) {
	rdb := &fakeAdder{}
	writer := NewTraceStreamWriter(rdb, nil)
	writer.WriteSpan(context.Background(), SpanRecord{
		TraceID:  "t",
		SpanName: "s",
		TenantID: 1,
		// 函数无法序列化成 JSON
		Metadata: map[string]any{"fn": func() {}},
	})
	calls := rdb.snapshot()
	if len(calls) != 1 {
		t.Fatalf("应仍然写入，实际 %d", len(calls))
	}
	values := calls[0].Values.(map[string]any)
	if !strings.HasPrefix(values["metadata"].(string), "{") {
		t.Fatalf("metadata 应退化成 JSON 对象，实际 %q", values["metadata"])
	}
}
