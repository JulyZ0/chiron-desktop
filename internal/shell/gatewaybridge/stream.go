package gatewaybridge

// stream.go 是 4b 流式桥：把 handler 的 Write 回调成 emit，把 Flush 回调成一次
// flush 信号。27 条不能整包缓冲的路由（ForwardRequest 透传 16、二进制直出 3、
// 请求体流式上传 3、CSV 导出 3、WebDAV / device-browser 各 1）走这里。
//
// 取舍见 DoStreamContext 的注释；一句话版本：不缓冲、不排队、不合并 flush，
// Write 阻塞就是背压。

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

// StreamResult 是流式桥的响应元数据。
//
// DoStream 的约定签名只有状态码，但 CSV 导出的 Content-Disposition、二进制直出的
// Content-Type、WebDAV 的 ETag 都在响应头里，4f 需要读它们，所以另开一个带头的
// 返回结构；DoStream 保持约定签名不变。
type StreamResult struct {
	// Status 是 handler 写下的状态码；没写头即 200（net/http 语义）。
	Status int
	// Header 是 WriteHeader 那一刻的响应头快照（未写头时是收尾时的活头）。
	// 写头之后再改 Header() 不会进这里 —— 与真实 net/http 一致。
	Header http.Header
}

// DoStream 跑一次流式请求：handler 每写一段就调一次 emit，每 Flush 一次就
// 调一次 emit(nil, true)。
//
// 没有 ctx 形参：取消通道是 emit 的返回值（返回错误即等价于调用方取消，
// handler 会立刻拿到写错误）。需要主动取消（关窗、切页）时用 DoStreamContext。
func (b *Bridge) DoStream(method, path string, body io.Reader, headers map[string]string, emit func(chunk []byte, isFlush bool) error) (status int, err error) {
	result, err := b.DoStreamContext(context.Background(), method, path, body, headers, emit)
	return result.Status, err
}

// DoStreamContext 是 DoStream 的带 ctx 版本，也是流式桥的唯一实现。
//
// ctx 与调用方联动的方式有三条，任一条生效即让 handler 停止：
//
//  1. ctx 被取消 → 请求 ctx 跟着取消，handler 的 <-r.Context().Done() 分支退出；
//     之后的 Write / Flush 一律返回 ctx 的错误，io.Copy 之类的循环立刻停。
//  2. emit 返回错误 → 请求 ctx 被取消，并且该错误回给 handler 的 Write，
//     所以「emit 失败」既能让 handler 走出 Write 循环，也能让它看到 ctx.Done。
//  3. 响应是 SSE / 101 → judge 把判决记进 reason 并取消请求 ctx，
//     本次调用返回 ErrStreaming / ErrUpgrade，不会回放已经丢掉的帧。
//
// 背压：emit 是同步调用，Write 在 emit 返回前不返回。消费方慢 → handler 慢，
// 没有任何内部缓冲队列，也不另起 goroutine，所以内存占用是 O(一次 Write 的大小)，
// 不会随流长度增长。chunk 切片就是 handler 的临时缓冲区（io.Copy 会复用），
// emit 要留存必须自己 copy。
func (b *Bridge) DoStreamContext(ctx context.Context, method, path string, body io.Reader, headers map[string]string, emit func(chunk []byte, isFlush bool) error) (StreamResult, error) {
	if b == nil || b.h == nil {
		return StreamResult{}, ErrNoHandler
	}
	if emit == nil {
		return StreamResult{}, ErrNilEmit
	}
	if ctx == nil {
		ctx = context.Background()
	}

	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := newRequest(requestCtx, method, path, body, headers)
	if err != nil {
		return StreamResult{}, err
	}

	writer := &streamWriter{
		ctx:    requestCtx,
		cancel: cancel,
		emit:   emit,
		header: make(http.Header, 8),
		status: http.StatusOK,
	}
	b.h.ServeHTTP(writer, req)

	result := writer.result()
	switch {
	case writer.reason != nil:
		return result, fmt.Errorf("%s %s：%w", req.Method, path, writer.reason)
	case writer.err != nil:
		return result, fmt.Errorf("%s %s：%w", req.Method, path, writer.err)
	case requestCtx.Err() != nil:
		return result, fmt.Errorf("%s %s：请求已取消：%w", req.Method, path, requestCtx.Err())
	}
	return result, nil
}

// streamWriter 是最小的 http.ResponseWriter 实现，只服务流式桥。
//
//	Header()            写头前后都能读；返回活头，永远不是 nil
//	WriteHeader(code)   只生效一次；此刻快照响应头并判定 SSE / 101
//	Write(p)            → emit(p, false)；emit 出错即取消 ctx 并把错误回给 handler
//	Flush() / FlushError() → emit(nil, true)；每次调用一次信号，不合并、不吞
type streamWriter struct {
	ctx    context.Context
	cancel context.CancelFunc
	emit   func(chunk []byte, isFlush bool) error

	header     http.Header // handler 写的活头
	sentHeader http.Header // WriteHeader 那一刻的快照
	status     int
	headerSent bool

	err    error // 粘住的第一个错误（emit 失败 / ctx 取消）
	reason error // SSE / 101 这类「本桥不承载」的判决
}

func (w *streamWriter) Header() http.Header { return w.header }

func (w *streamWriter) WriteHeader(code int) {
	if w.headerSent {
		// 与 net/http 一致：多余的 WriteHeader 静默忽略（只生效一次）。
		return
	}
	w.headerSent = true
	w.status = code
	w.sentHeader = w.header.Clone()
	switch {
	case code == http.StatusSwitchingProtocols:
		w.refuse(ErrUpgrade)
	case isEventStream(w.header.Get("Content-Type")):
		w.refuse(ErrStreaming)
	}
}

func (w *streamWriter) Write(p []byte) (int, error) {
	if !w.headerSent {
		w.WriteHeader(http.StatusOK) // 隐式 200
	}
	if err := w.blocked(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.emit(p, false); err != nil {
		w.fail(err)
		return 0, w.err
	}
	return len(p), nil
}

// Flush 满足 http.Flusher（handleSSE / CSV 导出 / WebDAV 的包装都按这个接口做类型断言）。
func (w *streamWriter) Flush() { _ = w.FlushError() }

// FlushError 优先于 Flush 被 http.ResponseController 使用，能把错误递给调用方。
func (w *streamWriter) FlushError() error {
	if !w.headerSent {
		w.WriteHeader(http.StatusOK)
	}
	if err := w.blocked(); err != nil {
		return err
	}
	if err := w.emit(nil, true); err != nil {
		w.fail(err)
		return w.err
	}
	return nil
}

// blocked 返回「现在不该再往外出数据」的理由，没有则 nil。
func (w *streamWriter) blocked() error {
	if w.err != nil {
		return w.err
	}
	if w.reason != nil {
		w.fail(w.reason)
		return w.err
	}
	if err := w.ctx.Err(); err != nil {
		w.fail(err)
		return w.err
	}
	return nil
}

// fail 粘住第一个错误并取消请求 ctx，让 handler 的 ctx.Done() 分支也退出。
// 第一个错误优先：后面来的 ctx 取消不会把真正的失败原因盖掉。
func (w *streamWriter) fail(err error) {
	if w.err == nil {
		w.err = err
	}
	w.cancel()
}

// refuse 记录「这条响应不归这个桥」并立刻停掉 handler。
func (w *streamWriter) refuse(reason error) {
	if w.reason == nil {
		w.reason = reason
	}
	w.cancel()
}

// result 收尾时取状态码与响应头。没写过头就取活头（handler 可能只改了 Header 没写 body）。
func (w *streamWriter) result() StreamResult {
	header := w.sentHeader
	if header == nil {
		header = w.header
	}
	return StreamResult{Status: w.status, Header: header.Clone()}
}
