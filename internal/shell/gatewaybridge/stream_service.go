package gatewaybridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
)

// SSEEventName 是推给前端的 Wails 事件名。前端用它替代 EventSource。
const SSEEventName = "chiron:sse"

// SSEPayload 是一次推送的载荷：前端按 subId 分辨自己订阅的那一路。
type SSEPayload struct {
	SubID string          `json:"subId"`
	Event broadcast.Event `json:"event"`
}

// StreamService 把网关的 SSE 端点换成 Wails Events。
//
// 为什么需要它：SSE 的 handler 用 http.Flusher + 常驻 for/select，进程内桥的
// ResponseRecorder 不支持 Flush 阻塞语义，走桥会死循环撑爆 body。所以 SSE 不走桥，
// 而是由这里直接订阅 broadcast.Hub，再用 Events.Emit 推给前端。
//
// 与 HTTP SSE 的差异（可接受）：
//   - 没有 Last-Event-ID 自动重放，前端需要补发时显式调 Replay
//   - 没有 HTTP 层的断线重连，前端靠 Events 的连接状态自己重建订阅
type StreamService struct {
	mu   sync.RWMutex
	hub  *broadcast.Hub
	subs map[string]*streamSub
	seq  int64
}

// streamSub 是一次订阅的停止信号。
//
// done 会被两个方向关闭：推送 goroutine 退出时（Hub 关了通道），以及前端调用
// Unsubscribe 时。两边可能同时发生，所以关闭必须幂等 —— 直接 close 会 panic
// "close of closed channel" 并带崩整个桌面进程。
type streamSub struct {
	done chan struct{}
	once sync.Once
}

func (s *streamSub) stop() {
	s.once.Do(func() { close(s.done) })
}

// NewStreamService 返回未注入 hub 的 Service。
func NewStreamService() *StreamService {
	return &StreamService{subs: make(map[string]*streamSub)}
}

// ServiceName 让 Wails 日志能认出这组。
func (s *StreamService) ServiceName() string { return "ChironStream" }

// SetHub 注入事件总线。本地栈就绪后由聚合层调用。
func (s *StreamService) SetHub(h *broadcast.Hub) {
	s.mu.Lock()
	s.hub = h
	s.mu.Unlock()
}

// Subscribe 订阅某会话的事件流，返回订阅 id。
//
// sessionID 为空表示订阅全部事件（等价于原来的 /events 全量流）。
// 事件以 Events.Emit(SSEEventName, SSEPayload) 推出，前端按 subId 过滤。
func (s *StreamService) Subscribe(sessionID string) (string, error) {
	s.mu.Lock()
	hub := s.hub
	s.mu.Unlock()
	if hub == nil {
		return "", ErrNotReady
	}

	// 订阅 id 用递增序号：Hub 内部按 id 管理 channel，重复 id 会关掉旧通道。
	subID := fmt.Sprintf("wails-%d", atomic.AddInt64(&s.seq, 1))
	ch := hub.Subscribe(subID)

	sub := &streamSub{done: make(chan struct{})}
	s.mu.Lock()
	s.subs[subID] = sub
	s.mu.Unlock()

	go func() {
		defer sub.stop()
		for {
			select {
			case <-sub.done:
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				// Hub 会把事件广播给所有订阅者，按 session 过滤是订阅方的责任
				// （HTTP SSE 也是这么做的）。
				if sessionID != "" && ev.SessionID != sessionID {
					continue
				}
				if app := application.Get(); app != nil && app.Event != nil {
					app.Event.Emit(SSEEventName, SSEPayload{SubID: subID, Event: ev})
				}
			}
		}
	}()

	// 同一 subID 重复订阅时先解掉旧的，避免 Hub 里留下被关掉但没注销的通道。
	return subID, nil
}

// Unsubscribe 停掉一路订阅。重复调用安全。
func (s *StreamService) Unsubscribe(subID string) {
	s.mu.Lock()
	hub := s.hub
	sub, ok := s.subs[subID]
	if ok {
		delete(s.subs, subID)
	}
	s.mu.Unlock()

	if !ok {
		return
	}
	// stop 是幂等的：推送 goroutine 可能已经先一步退出并关了 done。
	sub.stop()
	if hub != nil {
		hub.Unsubscribe(subID)
	}
}

// Replay 补发某会话在 after 之后的事件。
//
// HTTP SSE 靠 Last-Event-ID 自动重放；Wails Events 没有这个语义，
// 前端断线重连后要自己调一次它把缺口补上。
func (s *StreamService) Replay(sessionID, after string) ([]broadcast.Event, error) {
	s.mu.RLock()
	hub := s.hub
	s.mu.RUnlock()
	if hub == nil {
		return nil, ErrNotReady
	}
	if sessionID == "" {
		return nil, errors.New("gatewaybridge: replay 需要 sessionId")
	}
	events, _, err := hub.ReplayAfterWithGap(context.Background(), sessionID, after)
	if err != nil {
		slog.Warn("sse replay failed", "session", sessionID, "after", after, "err", err)
		return nil, err
	}
	return events, nil
}
