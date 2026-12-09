package gatewaybridge

// stream_test.go：流式桥 4b。钉住分片顺序、Flush 信号、WriteHeader 只生效一次、
// ctx 取消 / emit 失败的双向联动，以及 SSE / 101 的拒绝路径。

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// event 是 emit 收到的一次回调。
type event struct {
	chunk string
	flush bool
}

// emitter 把 emit 调用记下来，方便断言顺序与分片边界。
type emitter struct {
	events []event
	err    error // 非 nil 时第 errAt 次调用返回它
	errAt  int
	onCall func(index int, chunk []byte, isFlush bool)
}

func (e *emitter) emit(chunk []byte, isFlush bool) error {
	index := len(e.events)
	// 必须自己 copy：chunk 是 handler 的临时缓冲区，桥不做拷贝。
	e.events = append(e.events, event{chunk: string(append([]byte(nil), chunk...)), flush: isFlush})
	if e.onCall != nil {
		e.onCall(index, chunk, isFlush)
	}
	if e.err != nil && index == e.errAt {
		return e.err
	}
	return nil
}

// chunks 返回非 flush 的载荷，按顺序拼起来就是全部数据。
func (e *emitter) chunks() string {
	var builder strings.Builder
	for _, item := range e.events {
		if !item.flush {
			builder.WriteString(item.chunk)
		}
	}
	return builder.String()
}

func (e *emitter) flushes() int {
	count := 0
	for _, item := range e.events {
		if item.flush {
			count++
		}
	}
	return count
}

func TestDoStreamDeliversChunksAndFlushSignals(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", `attachment; filename="usage.csv"`)
		w.WriteHeader(http.StatusPartialContent)
		for _, chunk := range []string{"a", "bc"} {
			if _, err := w.Write([]byte(chunk)); err != nil {
				return
			}
		}
		// 直接用 Flush（http.Flusher），下游 CSV 导出就是这么调的。
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("def"))
	})

	collector := &emitter{}
	result, err := New(handler).DoStreamContext(context.Background(), http.MethodGet,
		"/v1/billing/usage/export.csv", nil, nil, collector.emit)
	if err != nil {
		t.Fatalf("DoStream 失败：%v", err)
	}
	if result.Status != http.StatusPartialContent {
		t.Errorf("状态码 = %d，应为 206", result.Status)
	}
	if got := result.Header.Get("Content-Disposition"); got != `attachment; filename="usage.csv"` {
		t.Errorf("响应头快照 = %q", got)
	}
	want := []event{{chunk: "a"}, {chunk: "bc"}, {flush: true}, {chunk: "def"}}
	if len(collector.events) != len(want) {
		t.Fatalf("emit 次数 = %d（%v），应为 %d：分片不能被合并", len(collector.events), collector.events, len(want))
	}
	for index, expected := range want {
		if collector.events[index] != expected {
			t.Errorf("第 %d 次 emit = %+v，应为 %+v", index, collector.events[index], expected)
		}
	}
}

// TestDoStreamSignature 只钉 4b 约定的签名形状：返回 (status, err)。
func TestDoStreamSignature(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	status, err := New(handler).DoStream(http.MethodGet, "/v1/x", nil, nil, (&emitter{}).emit)
	if err != nil || status != http.StatusNoContent {
		t.Fatalf("DoStream 返回 (%d, %v)，应为 (204, nil)", status, err)
	}
}

func TestDoStreamWriteHeaderOnlyOnce(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-First", "1")
		w.WriteHeader(http.StatusAccepted)
		w.WriteHeader(http.StatusInternalServerError) // 必须被忽略
		_, _ = w.Write([]byte("body"))
	})
	collector := &emitter{}
	result, err := New(handler).DoStreamContext(context.Background(), http.MethodGet, "/v1/x", nil, nil, collector.emit)
	if err != nil {
		t.Fatalf("DoStream 失败：%v", err)
	}
	if result.Status != http.StatusAccepted {
		t.Fatalf("状态码 = %d，应为 202（WriteHeader 只生效一次）", result.Status)
	}
	if collector.chunks() != "body" {
		t.Fatalf("数据 = %q，应为 body", collector.chunks())
	}
}

func TestDoStreamHeaderReadableBeforeAndAfterWriteHeader(t *testing.T) {
	var late, earlyAfter string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Early", "before")
		w.WriteHeader(http.StatusOK)
		// 写头之后 Header() 仍可读（也能写，只是不会进结果快照，与 net/http 一致）。
		earlyAfter = w.Header().Get("X-Early")
		w.Header().Set("X-Late", "after")
		late = w.Header().Get("X-Late")
	})
	result, err := New(handler).DoStreamContext(context.Background(), http.MethodGet, "/v1/x", nil, nil, (&emitter{}).emit)
	if err != nil {
		t.Fatalf("DoStream 失败：%v", err)
	}
	if earlyAfter != "before" {
		t.Errorf("写头后读 Header() 得 %q，应为 before", earlyAfter)
	}
	if late != "after" {
		t.Errorf("写头后写 Header() 得 %q，应为 after", late)
	}
	if got := result.Header.Get("X-Late"); got != "" {
		t.Errorf("写头之后的头不该进结果快照，实际 %q", got)
	}
	if got := result.Header.Get("X-Early"); got != "before" {
		t.Errorf("结果快照漏了写头前的头：%q", got)
	}
}

// TestDoStreamStopsWhenEmitFails：emit 返回错误 → Write 立刻返回错误 → handler
// 停止写；同时请求 ctx 被取消，handler 的 ctx.Done() 也能看到。
func TestDoStreamStopsWhenEmitFails(t *testing.T) {
	emitFailure := errors.New("前端消费失败（窗口已关）")
	successWrites, ctxErr := 0, error(nil)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for index := 0; index < 100; index++ {
			if _, err := w.Write([]byte("chunk")); err != nil {
				break
			}
			successWrites++
		}
		ctxErr = r.Context().Err()
	})
	collector := &emitter{err: emitFailure, errAt: 1}
	_, err := New(handler).DoStream(http.MethodGet, "/v1/media/1/download", nil, nil, collector.emit)

	if !errors.Is(err, emitFailure) {
		t.Fatalf("应返回 emit 的错误，实际 %v", err)
	}
	if successWrites != 1 {
		t.Fatalf("handler 成功写了 %d 段，应在第 2 段失败后停下", successWrites)
	}
	if len(collector.events) != 2 {
		t.Fatalf("emit 次数 = %d，第 3 次写不该发生", len(collector.events))
	}
	if !errors.Is(ctxErr, context.Canceled) {
		t.Fatalf("请求 ctx 应被取消（emit 失败要联动），实际 %v", ctxErr)
	}
}

// TestDoStreamStopsWhenCallerCancels：调用方取消 ctx（关窗/切页）→ 后续 Write
// 失败，handler 停下，DoStream 返回取消原因。
func TestDoStreamStopsWhenCallerCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writes := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for index := 0; index < 100; index++ {
			if _, err := w.Write([]byte("x")); err != nil {
				break // 写路径也必须观察到取消
			}
			writes++
		}
		if r.Context().Err() == nil {
			t.Error("handler 应看到 ctx 被取消")
		}
	})
	collector := &emitter{onCall: func(index int, _ []byte, _ bool) {
		if index == 0 {
			cancel() // 第一段送出去之后调用方就撤了
		}
	}}
	_, err := New(handler).DoStreamContext(ctx, http.MethodGet, "/v1/desktop/infer", nil, nil, collector.emit)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应返回 context.Canceled，实际 %v", err)
	}
	if writes != 1 {
		t.Fatalf("handler 写了 %d 段，取消后应停在 1 段", writes)
	}
}

func TestDoStreamRejectsEventStream(t *testing.T) {
	frames, ctxErr := 0, error(nil)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for {
			if _, err := w.Write([]byte("data: {}\n\n")); err != nil {
				ctxErr = r.Context().Err()
				return
			}
			w.(http.Flusher).Flush()
			frames++
			if frames > 1000 {
				return
			}
		}
	})
	collector := &emitter{}
	_, err := New(handler).DoStream(http.MethodGet, "/v1/events", nil, nil, collector.emit)
	if !errors.Is(err, ErrStreaming) {
		t.Fatalf("SSE 必须返回 ErrStreaming，实际 %v", err)
	}
	if len(collector.events) != 0 {
		t.Fatalf("拒绝了却还往 emit 里推了 %d 段", len(collector.events))
	}
	if frames > 1 {
		t.Fatalf("handler 写了 %d 帧，桥没及时拒绝", frames)
	}
	if !errors.Is(ctxErr, context.Canceled) {
		t.Fatalf("拒绝时要联动取消 ctx，实际 %v", ctxErr)
	}
}

func TestDoStreamRejectsUpgrade(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Upgrade", "websocket")
		w.Header().Set("Connection", "Upgrade")
		w.WriteHeader(http.StatusSwitchingProtocols)
		_, _ = w.Write([]byte("nope"))
	})
	collector := &emitter{}
	result, err := New(handler).DoStreamContext(context.Background(), http.MethodGet, "/ws/device-fs", nil, nil, collector.emit)
	if !errors.Is(err, ErrUpgrade) {
		t.Fatalf("101 必须返回 ErrUpgrade，实际 %v", err)
	}
	if len(collector.events) != 0 {
		t.Fatalf("拒绝了却还推了 %d 段", len(collector.events))
	}
	if result.Status != http.StatusSwitchingProtocols {
		t.Errorf("结果里的状态码 = %d，仍是 101（如实报告，不伪装成功）", result.Status)
	}
}

// countingReader 读多少次都记得，用来证明请求体没有被预读/缓冲。
type countingReader struct {
	reader *strings.Reader
	reads  int
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads++
	return c.reader.Read(p)
}

func TestDoStreamStreamsRequestBody(t *testing.T) {
	const payload = "0123456789"
	source := &countingReader{reader: strings.NewReader(payload)}
	var contentLength int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentLength = r.ContentLength
		w.WriteHeader(http.StatusOK)
		if _, err := io.Copy(w, r.Body); err != nil {
			return
		}
	})
	collector := &emitter{}
	result, err := New(handler).DoStreamContext(context.Background(), http.MethodPost, "/v1/media/upload", source, nil, collector.emit)
	if err != nil {
		t.Fatalf("DoStream 失败：%v", err)
	}
	if result.Status != http.StatusOK {
		t.Errorf("状态码 = %d", result.Status)
	}
	if collector.chunks() != payload {
		t.Fatalf("回读的请求体 = %q，应为 %q", collector.chunks(), payload)
	}
	// 未知长度的 io.Reader → ContentLength -1（chunked），说明桥没把上传体读成 []byte。
	if contentLength != -1 {
		t.Errorf("ContentLength = %d，应为 -1（请求体按流透传）", contentLength)
	}
	if source.reads == 0 {
		t.Error("handler 一次都没读请求体")
	}
}

// TestDoStreamReassemblesCopy 模拟 ForwardRequest 的 io.Copy(w, resp.Body)。
func TestDoStreamReassemblesCopy(t *testing.T) {
	chunks := []string{"alpha", "beta", "gamma", "delta"}
	body := io.NopCloser(io.MultiReader(strings.NewReader(chunks[0]),
		strings.NewReader(chunks[1]+chunks[2]), strings.NewReader(chunks[3])))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, body)
	})
	collector := &emitter{}
	if _, err := New(handler).DoStreamContext(context.Background(), http.MethodGet, "/v1/superagent/status", nil, nil, collector.emit); err != nil {
		t.Fatalf("DoStream 失败：%v", err)
	}
	if got := collector.chunks(); got != strings.Join(chunks, "") {
		t.Fatalf("拼回来的数据 = %q", got)
	}
	if collector.flushes() != 0 {
		t.Fatalf("handler 没调 Flush，emit 不该出现 flush 信号（%d 次）", collector.flushes())
	}
}

func TestDoStreamFlushBeforeAnyWriteSendsImplicitOK(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
	})
	collector := &emitter{}
	result, err := New(handler).DoStreamContext(context.Background(), http.MethodGet, "/v1/device-webdav/x", nil, nil, collector.emit)
	if err != nil {
		t.Fatalf("DoStream 失败：%v", err)
	}
	if result.Status != http.StatusOK {
		t.Errorf("Flush 隐式写头，状态码应为 200，实际 %d", result.Status)
	}
	if collector.flushes() != 1 || len(collector.events) != 1 {
		t.Fatalf("应恰好一次 flush 信号，实际 %v", collector.events)
	}
}

func TestDoStreamSilentHandler(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Thing", "1")
	})
	collector := &emitter{}
	result, err := New(handler).DoStreamContext(context.Background(), http.MethodDelete, "/v1/media/1", nil, nil, collector.emit)
	if err != nil {
		t.Fatalf("DoStream 失败：%v", err)
	}
	if result.Status != http.StatusOK || len(collector.events) != 0 {
		t.Fatalf("静默 handler 应得 200 + 零次 emit，实际 %d / %v", result.Status, collector.events)
	}
	if result.Header.Get("X-Thing") != "1" {
		t.Errorf("没写头时结果应取活头，实际 %v", result.Header)
	}
}

func TestDoStreamRejectsBadInput(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if _, err := New(handler).DoStream(http.MethodGet, "/v1/x", nil, nil, nil); !errors.Is(err, ErrNilEmit) {
		t.Fatalf("emit 为 nil 应返回 ErrNilEmit，实际 %v", err)
	}
	if _, err := New(nil).DoStream(http.MethodGet, "/v1/x", nil, nil, (&emitter{}).emit); !errors.Is(err, ErrNoHandler) {
		t.Fatalf("没有 handler 应返回 ErrNoHandler，实际 %v", err)
	}
	if _, err := New(handler).DoStream(http.MethodGet, "v1/x", nil, nil, (&emitter{}).emit); err == nil {
		t.Fatal("缺前导 / 的 path 应报错")
	}
}
