// Package gatewaybridge 把 internal/api 的整棵 HTTP handler 树搬到进程内调用，
// 本地模式因此不必监听任何 TCP 端口（remote 模式仍走老路 ListenAndServe）。
//
// 这个包只有桥，没有别的。三条实测约束来自 docs/plans/inventory-gateway.md：
//
//  1. handler 树只能构建一次 —— Bridge 只持有别人建好的 http.Handler，绝不自己建。
//     NewGatewayRouter 构建即产生 8 处副作用，且 ServeMux 对重复 pattern 会 panic。
//  2. 鉴权必须透传真 token —— AuthMiddleware 认 chiron_token cookie / Authorization: Bearer /
//     X-API-Key，不认 X-User-Id / X-Tenant-Id。桥不注身份头、不伪造身份：
//     调用方给什么头就原样带进去，缺 token 就让它 401。
//  3. 三档桥不合并 —— 466 条普通路由走 Do（整包缓冲），27 条 chunked 路由走 DoStream
//     （Write → emit），5 条 SSE / WebSocket 两条都不走：Do / DoStream 一旦看到
//     text/event-stream 或 101 就明确报错，不装作成功。
//
// 落点是 gatewaybridge 而不是 shell/bridge：后者是 P3 的前端 shim 桥，已在用。
package gatewaybridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
)

// localAuthority 是进程内请求的假 authority。handler 树会在 r.Host / r.URL 里见到它，
// 不产生任何真实网络语义（没有监听、没有 DNS、没有 TLS）。
const localAuthority = "local"

var (
	// ErrNoHandler 表示 Bridge 没有 handler，通常是 4f 接线漏了。
	ErrNoHandler = errors.New("gatewaybridge: Bridge 没有 handler")
	// ErrNilEmit 表示 DoStream 没拿到 emit 回调。
	ErrNilEmit = errors.New("gatewaybridge: DoStream 需要 emit 回调")

	// ErrStreaming 表示 handler 返回了 SSE（text/event-stream）。这 4 条必须走
	// Wails Events（4c）：handleSSE 用 http.Flusher + for/select <-ctx.Done() 常驻，
	// 整包缓冲会死循环撑爆 body。
	ErrStreaming = errors.New("gatewaybridge: 响应是 text/event-stream，SSE 走 Events（4c），不经进程内桥")
	// ErrUpgrade 表示 handler 试图协议升级（101 Switching Protocols）。
	// /ws/device-fs 需要 http.Hijacker，进程内桥给不了（4d 改走 Service）。
	ErrUpgrade = errors.New("gatewaybridge: 响应是 101 Switching Protocols，需要 Hijacker（4d），进程内桥不支持")
)

// Bridge 是进程内 HTTP 桥。h 必须是一棵已经构建好的 handler 树（含 9 层全局中间件），
// 桥只调用它，不包中间件、不重建树。
// bridgeRemoteAddr 是桥内请求的远程地址（见 newRequest 的说明）。
// 端口给 0：进程内没有真实连接，任何具体端口都是编的。
const bridgeRemoteAddr = "127.0.0.1:0"

type Bridge struct {
	h http.Handler
}

// New 包住一棵已构建的 handler 树。同一个 h 实例可以被任意多个 Bridge 共享，
// 但全进程只应有一棵 h（见包注释第 1 条）。
func New(h http.Handler) *Bridge {
	return &Bridge{h: h}
}

// Handler 返回被桥住的 handler 树。只读用途：4f 接线时用它证明 local / remote
// 两态共用的是同一个实例。
func (b *Bridge) Handler() http.Handler {
	if b == nil {
		return nil
	}
	return b.h
}

// Resp 是整包桥的响应。
type Resp struct {
	// Status 是状态码。handler 没写头即 200（httptest.ResponseRecorder 的语义）。
	Status int
	// Body 是完整响应体。不要用它承载流式端点（那些走 DoStream）。
	Body []byte
	// Headers 是一头一值的视图：重复头按 ", " 合并。给前端看够了。
	Headers map[string]string
	// Values 是一头多值的原始视图，与 Headers 同源。Set-Cookie 这类不可合并的头
	// （/v1/auth/session 的 chiron_token）只能从这里拿到逐条原值。
	Values map[string][]string
}

// Do 用 httptest.ResponseRecorder + 原 handler 跑一次整包请求，覆盖 466 条普通路由。
//
// 它不写任何身份头：headers 里有什么就带走什么（Host 特殊处理到 req.Host），
// 调用方没给 token 就让 handler 自己的 AuthMiddleware 401。
//
// 返回 error 的三种情况：handler 树缺失、path / method 不合法、以及响应是
// SSE 或 101（见 ErrStreaming / ErrUpgrade）。后两种情况不会返回半成品 Resp。
func (b *Bridge) Do(method, path string, body []byte, headers map[string]string) (Resp, error) {
	if b == nil || b.h == nil {
		return Resp{}, ErrNoHandler
	}
	// ctx 只服务于「发现这是 SSE 时让 handler 立刻退出」：handleSSE 的
	// for/select 在 <-r.Context().Done() 上，取消它就退出来了。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := newRequest(ctx, method, path, bytes.NewReader(body), headers)
	if err != nil {
		return Resp{}, err
	}

	rec := httptest.NewRecorder()
	guard := &bufferGuard{rec: rec, cancel: cancel}
	b.h.ServeHTTP(guard, req)

	if guard.reason != nil {
		return Resp{}, fmt.Errorf("%s %s：%w", req.Method, path, guard.reason)
	}
	responseHeader := rec.Header().Clone()
	return Resp{
		Status:  rec.Code,
		Body:    rec.Body.Bytes(),
		Headers: flatten(responseHeader),
		Values:  responseHeader,
	}, nil
}

// bufferGuard 是 httptest.ResponseRecorder 外面的一层看门人：它只干两件事 ——
// 认出 SSE / 101 并把请求 ctx 取消，以及认出来之后不再往 rec.Body 里堆数据。
//
// 为什么要这一层：handleSSE 的 Flush 在 recorder 上不阻塞、ctx 不取消，
// 直接放行就是死循环 + 内存暴涨。这里取消 ctx 后，handleSSE 的 select 立刻返回。
type bufferGuard struct {
	rec     *httptest.ResponseRecorder
	cancel  context.CancelFunc
	reason  error // 非 nil 表示这条响应本桥不承载
	started bool  // 是否已经「写过头」（含隐式 200）
}

func (g *bufferGuard) Header() http.Header { return g.rec.Header() }

func (g *bufferGuard) WriteHeader(code int) {
	if !g.started {
		g.started = true
		g.judge(code, g.rec.Header().Get("Content-Type"))
	}
	g.rec.WriteHeader(code)
}

func (g *bufferGuard) Write(p []byte) (int, error) {
	if !g.started {
		// handler 没调 WriteHeader：net/http 语义是隐式 200，先按 200 判一次。
		g.started = true
		g.judge(http.StatusOK, g.rec.Header().Get("Content-Type"))
	}
	if g.reason != nil {
		// 丢数据但报成功：不让 handler 因为写失败额外吐一段 500，退出交给 ctx 取消。
		return len(p), nil
	}
	return g.rec.Write(p)
}

// Flush 保留 recorder 的语义（置位 Flushed），只是不再具备「把流推出去」的意义 ——
// 该走 DoStream 的端点不该出现在这里。
func (g *bufferGuard) Flush() { g.rec.Flush() }

func (g *bufferGuard) judge(code int, contentType string) {
	switch {
	case code == http.StatusSwitchingProtocols:
		g.reason = ErrUpgrade
	case isEventStream(contentType):
		g.reason = ErrStreaming
	default:
		return
	}
	g.cancel()
}

// flatten 把多值头压成一头一值。Set-Cookie 也会被合并，需要逐条原值时看 Resp.Values。
func flatten(header http.Header) map[string]string {
	out := make(map[string]string, len(header))
	for key, values := range header {
		out[key] = strings.Join(values, ", ")
	}
	return out
}

// isEventStream 判断 Content-Type 是不是 SSE。参数、大小写都容忍。
func isEventStream(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.EqualFold(strings.TrimSpace(strings.Split(contentType, ";")[0]), "text/event-stream")
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}

// newRequest 造一个进程内请求。先校验再交给 httptest：httptest.NewRequest 对非法
// method / target 直接 panic，而桥是被 Wails 绑定调用的，panic 会越过 handler 树的
// RecoverMiddleware，所以这两种情况在桥侧就返回 error。
func newRequest(ctx context.Context, method, path string, body io.Reader, headers map[string]string) (*http.Request, error) {
	if path == "" || !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("gatewaybridge: path 必须以 / 开头，收到 %q", path)
	}
	if method == "" {
		method = http.MethodGet
	}
	if !validMethod(method) {
		return nil, fmt.Errorf("gatewaybridge: method 不合法 %q", method)
	}
	target := "http://" + localAuthority + path
	if _, err := url.ParseRequestURI(target); err != nil {
		return nil, fmt.Errorf("gatewaybridge: path 不合法 %q：%w", path, err)
	}

	req := httptest.NewRequestWithContext(ctx, method, target, body)
	// httptest 把 RequestURI 设成了完整的绝对 URL，真实服务端是 "/path?query"。
	// 有些 handler（新的与旧的都有）会读 RequestURI 做日志/转发，这里改回原形。
	req.RequestURI = path
	// httptest 默认给 RemoteAddr = "192.0.2.1:1234"（TEST-NET-1）。那既不是回环、
	// 也不在 TrustedProxyCIDRs 里，后果是：本地限流把所有桥内请求按同一个「外网 IP」
	// 累计（批量 RPC 容易撞 429），审计日志里的客户端 IP 也是假的。
	// 进程内没有真实客户端地址，用回环表示「本地用户」与真实来源语义一致。
	req.RemoteAddr = bridgeRemoteAddr
	for key, value := range headers {
		if strings.EqualFold(key, "Host") {
			// Header 里的 Host 不会被 handler 读到（r.Host 才是），这里补上，
			// 其余头一律原样透传。
			req.Host = value
			continue
		}
		req.Header.Set(key, value)
	}
	return req, nil
}

// tchar 是 RFC 9110 的 token 字符集，method 只能是这些字符。
const tchar = "!#$%&'*+-.^_`|~0123456789" +
	"ABCDEFGHIJKLMNOPQRSTUVWXYZ" +
	"abcdefghijklmnopqrstuvwxyz"

func validMethod(method string) bool {
	if method == "" {
		return false
	}
	for i := 0; i < len(method); i++ {
		if !strings.ContainsRune(tchar, rune(method[i])) {
			return false
		}
	}
	return true
}
