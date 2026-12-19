// Package gatewaybridge 把 internal/api 的 handler 树在进程内复用，替代本地 HTTP 往返。
//
// 三档设计见 docs/plans.md 附录 A 第 3 条：
//   - Do          整包请求（466 条普通路由）
//   - DoStream(C) 流式请求（27 条不能整包缓冲的路由）
//   - SSE / 101   不走桥，必须报错（见 ErrStreaming / ErrUpgrade）
package gatewaybridge

import (
	"errors"
	"sync"
	"time"
)

// ErrNotReady 表示网关 handler 树还没构建好（本地栈仍在启动）。
// 前端应据此显示「后端启动中」，不要当成网络故障。
var ErrNotReady = errors.New("gateway not ready")

// notReadyWait 是"等桥注入"的上限。
//
// 为什么要有等待：首屏请求只比 gatewayboot.Build 完成早几十毫秒到几百毫秒。
// 立刻回 ErrNotReady 会被前端当成"后端启动中"并放弃，表现就是会话/项目列表与
// 健康面板一直是空的（实测 8 个请求全部撞在这个窗口里）。
const notReadyWait = 15 * time.Second

// Service 是暴露给前端 Wails 绑定的薄壳。
//
// 桥本身在 gatewayboot 构建出 handler 之后才存在，所以这里用可变引用：
// 启动早期 Service 已注册，桥在本地栈 ready 之后才注入。桥未就绪时 Do 会**先等**
// 一小段时间（见 notReadyWait），仍然等不到才返回 ErrNotReady。
type Service struct {
	mu        sync.RWMutex
	bridge    *Bridge
	ready     chan struct{}
	readyOnce sync.Once
}

// NewService 返回未注入桥的 Service。调用方随后用 SetBridge 注入。
func NewService() *Service { return &Service{ready: make(chan struct{})} }

// ServiceName 让 Wails 日志能认出这组。
func (s *Service) ServiceName() string { return "ChironGateway" }

// SetBridge 注入桥。重复注入会替换（重试启动时使用）。
func (s *Service) SetBridge(b *Bridge) {
	s.mu.Lock()
	s.bridge = b
	channel := s.ready
	s.mu.Unlock()
	if b == nil {
		return
	}
	// 关闭 ready 唤醒所有正在等待的请求；多次注入只会关一次。
	s.readyOnce.Do(func() {
		if channel != nil {
			close(channel)
		}
	})
}

// Ready 表示桥是否就绪。前端可用它决定是否显示「后端启动中」。
func (s *Service) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bridge != nil
}

func (s *Service) current() (*Bridge, error) {
	s.mu.RLock()
	bridge := s.bridge
	channel := s.ready
	s.mu.RUnlock()
	if bridge != nil {
		return bridge, nil
	}

	// 桥还没注入：等它，而不是立刻失败。零值 Service（没有 ready 通道）直接判定未就绪。
	if channel != nil {
		select {
		case <-channel:
			s.mu.RLock()
			bridge = s.bridge
			s.mu.RUnlock()
			if bridge != nil {
				return bridge, nil
			}
		case <-time.After(notReadyWait):
		}
	}
	return nil, ErrNotReady
}

// Request 是前端发起的一次进程内请求。
//
// Body 用 []byte：Wails 绑定走 JSON，[]byte 会自动 base64，二进制上传不会坏。
type Request struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Body    []byte            `json:"body"`
	Headers map[string]string `json:"headers"`
}

// Response 是桥的返回。
//
// Headers 是单值形式（多值用 ", " 合并），Values 保留逐条原值——
// Set-Cookie 这类多值头必须用 Values，否则会被合并坏。
type Response struct {
	Status  int                 `json:"status"`
	Body    []byte              `json:"body"`
	Headers map[string]string   `json:"headers"`
	Values  map[string][]string `json:"values"`
}

// Do 执行一次整包请求。
//
// 鉴权靠调用方在 Headers 里带的 token（前端持 device token），桥不注任何身份头：
// api.AuthMiddleware 只认 Authorization/cookie/X-API-Key，伪造身份头等于开后门。
func (s *Service) Do(req Request) (Response, error) {
	b, err := s.current()
	if err != nil {
		return Response{}, err
	}
	resp, err := b.Do(req.Method, req.Path, req.Body, req.Headers)
	if err != nil {
		return Response{}, err
	}
	return Response(resp), nil
}
