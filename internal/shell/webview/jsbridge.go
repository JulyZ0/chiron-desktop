package webview

// JS 往返桥：把「对某个窗口执行 JS 并取回结果」这件事做成外部可用。
//
// 背景（G6）：Wails 的 ExecJS 签名是 `func (w *WebviewWindow) ExecJS(js string)`，只发不收，
// 而 browser-view.cjs:224 / device-browser.cjs 的 7 处 executeJavaScript 都要返回值。
// 实测（见 _probe/P3、P3b）有两条把结果送回来的通道：
//
//	1. loopback HTTP POST：页面 fetch(BASE+'/re', {mode:'no-cors'})。不需要 CORS 头、
//	   不需要预检，实测可用。缺点：从公网 https 页面打 127.0.0.1 可能被 Chromium 的
//	   Private Network Access 拦下（本机只能用 loopback→loopback 验证，见 gaps.md）。
//	2. RawMessageHandler：页面 window.chrome.webview.postMessage('chiron:js:'+json)。
//	   与页面 origin 无关，最稳；但 application.Options.RawMessageHandler 只能由
//	   cmd/chiron-desktop/main.go 装（Wails 没有运行期 setter），需要接线一次
//	   （见 service.go 的 WireOptions）。
//
// 两条通道同时打，谁先到用谁。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// defaultEvalTimeout 抄自 device-browser.cjs:4 的 DEFAULT_TIMEOUT_MS。
	defaultEvalTimeout = 15000 * time.Millisecond

	// rawResultPrefix 是页面用 postMessage 回送结果时的前缀（非 wails: 前缀，
	// 因此会进 RawMessageHandler 而不是 Wails 的保留消息分支）。
	rawResultPrefix = "chiron:js:"

	// maxBridgeBody 限制回送体大小（一次 read 的上限）。
	maxBridgeBody = 8 << 20

	// bridgePathResult / bridgePathReady 是 loopback 服务上的两个端点。
	bridgePathResult = "/re"
	bridgePathReady  = "/ready"
)

// ErrEvalTimeout 表示页面在超时前没有回送结果。
var ErrEvalTimeout = errors.New("javascript result timed out")

// jsTarget 是 jsBridge 需要的最小窗口能力面（application.Window 满足它）。
type jsTarget interface {
	Name() string
	ExecJS(js string)
}

type bridgeResult struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
}

type bridgePayload struct {
	ID    string          `json:"id"`
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
}

// jsBridge 是一个本地回环 HTTP 服务 + 结果路由表。
type jsBridge struct {
	base string
	ln   net.Listener
	srv  *http.Server

	mu      sync.Mutex
	pending map[string]chan bridgeResult
	ready   map[string][]chan struct{}
	readyOn map[string]bool
	closed  bool
}

// newJSBridge 起一个 127.0.0.1 临时端口服务。
func newJSBridge() (*jsBridge, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback: %w", err)
	}
	bridge := &jsBridge{
		ln:      listener,
		pending: make(map[string]chan bridgeResult),
		ready:   make(map[string][]chan struct{}),
		readyOn: make(map[string]bool),
	}
	port := listener.Addr().(*net.TCPAddr).Port
	bridge.base = fmt.Sprintf("http://127.0.0.1:%d", port)

	mux := http.NewServeMux()
	mux.HandleFunc(bridgePathResult, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBridgeBody))
		if err == nil {
			bridge.Deliver(body)
		}
		// no-cors 请求读不到响应，仍然照原实现返回 204。
		w.Header().Set("access-control-allow-origin", "*")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc(bridgePathReady, func(w http.ResponseWriter, r *http.Request) {
		bridge.MarkReady(r.URL.Query().Get("w"))
		w.Header().Set("content-type", "image/gif")
		_, _ = w.Write(sentinelGIF)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	bridge.srv = srv
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 端口被回收/关闭都不可恢复，但不该把进程带崩：失败只会让 Eval 超时。
			_ = err
		}
	}()
	return bridge, nil
}

var sentinelGIF = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00, 0x80, 0x00,
	0x00, 0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0x21, 0xf9, 0x04, 0x01, 0x00,
	0x00, 0x00, 0x00, 0x2c, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00,
	0x00, 0x02, 0x02, 0x44, 0x01, 0x00, 0x3b,
}

// Base 返回回环服务地址（给 EngineEnv 与哨兵页用）。
func (b *jsBridge) Base() string { return b.base }

// Close 停掉服务并让所有等待方失败。
func (b *jsBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	pending := b.pending
	b.pending = make(map[string]chan bridgeResult)
	b.mu.Unlock()

	for _, ch := range pending {
		select {
		case ch <- bridgeResult{OK: false, Error: "bridge closed"}:
		default:
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = b.srv.Shutdown(ctx)
	_ = b.ln.Close()
}

func (b *jsBridge) closedState() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// SentinelHTML 生成哨兵页：它做两件事——
//
//  1. 回发 wails:runtime:ready，把 Wails 的 runtimeLoaded 置位（否则 ExecJS 会静默排队）；
//  2. 用 <img> 打点回环服务，给宿主一个不依赖事件的就绪信号。
//
// 为什么需要它：runtimeLoaded 只在页面回发 wails:runtime:ready 时才置位，而只有加载我方
// asset 服务的页面才会自己回发。远端页面的浏览器视图永远等不到它 → ExecJS 永不执行。
// 实测见 _probe/P2（反证）与 P2b/P2c（握手后可用）。
func (b *jsBridge) SentinelHTML(windowName string) string {
	readyURL := fmt.Sprintf("%s%s?w=%s", b.base, bridgePathReady, urlQueryEscape(windowName))
	return `<!doctype html><html><head><meta charset="utf-8"><title>chiron-browser-sentinel</title></head>
<body style="margin:0;background:` + viewBackground + `">
<script>
  try { window.chrome.webview.postMessage('wails:runtime:ready'); } catch (e) {}
  try { window.chrome.webview.postMessage('chiron:ready'); } catch (e) {}
</script>
<img src="` + readyURL + `" width="1" height="1" alt="">
</body></html>`
}

// AwaitReady 等待某个窗口的哨兵握手（WindowRuntimeReady 事件或 img 打点都算）。
func (b *jsBridge) AwaitReady(windowName string, timeout time.Duration) error {
	if b == nil {
		return ErrViewportUnavailable
	}
	b.mu.Lock()
	if b.readyOn[windowName] {
		b.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	b.ready[windowName] = append(b.ready[windowName], ch)
	b.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return nil
	case <-timer.C:
		return fmt.Errorf("browser view sentinel handshake timed out after %s", timeout)
	}
}

// MarkReady 记录握手完成（可被 WindowRuntimeReady 事件与 img 打点两处调用）。
func (b *jsBridge) MarkReady(windowName string) {
	if b == nil || windowName == "" {
		return
	}
	b.mu.Lock()
	if b.readyOn[windowName] {
		b.mu.Unlock()
		return
	}
	b.readyOn[windowName] = true
	waiters := b.ready[windowName]
	delete(b.ready, windowName)
	b.mu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
}

// IsReady 报告某个窗口是否已握手。
func (b *jsBridge) IsReady(windowName string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.readyOn[windowName]
}

// ResetReady 清掉某个窗口的握手状态（窗口销毁后重建时必须清，否则新窗口会被误判成已就绪，
// 于是 ExecJS 又静默排队）。等待中的调用方会收到「未就绪」而不是挂死。
func (b *jsBridge) ResetReady(windowName string) {
	if b == nil || windowName == "" {
		return
	}
	b.mu.Lock()
	delete(b.readyOn, windowName)
	waiters := b.ready[windowName]
	delete(b.ready, windowName)
	b.mu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
}

// Eval 在目标窗口里执行脚本并等结果。
//
// script 是一段 JS 表达式（可以是 async 箭头函数的函数体）；返回值必须是 JSON 可序列化的。
func (b *jsBridge) Eval(target jsTarget, script string, timeout time.Duration) ([]byte, error) {
	if b == nil {
		return nil, ErrViewportUnavailable
	}
	if target == nil {
		return nil, ErrViewNotFound
	}
	if timeout <= 0 {
		timeout = defaultEvalTimeout
	}
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	ch := make(chan bridgeResult, 1)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, errors.New("js bridge closed")
	}
	b.pending[id] = ch
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
	}()

	target.ExecJS(buildEvalScript(id, b.base, script))

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-ch:
		if !result.OK {
			return nil, fmt.Errorf("javascript error: %s", result.Error)
		}
		return result.Value, nil
	case <-timer.C:
		return nil, ErrEvalTimeout
	}
}

// Deliver 解析一条回送结果并唤醒等待方（HTTP 与 RawMessageHandler 共用）。
func (b *jsBridge) Deliver(payload []byte) {
	if b == nil {
		return
	}
	var msg bridgePayload
	if err := json.Unmarshal(payload, &msg); err != nil || msg.ID == "" {
		return
	}
	b.mu.Lock()
	ch, ok := b.pending[msg.ID]
	if ok {
		delete(b.pending, msg.ID)
	}
	b.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- bridgeResult{OK: msg.OK, Value: msg.Value, Error: msg.Error}:
	default:
	}
}

// AcceptRawMessage 把 RawMessageHandler 收到的消息接到桥上（需 WireOptions 接线）。
func (b *jsBridge) AcceptRawMessage(message string) {
	if b == nil {
		return
	}
	if !strings.HasPrefix(message, rawResultPrefix) {
		return
	}
	b.Deliver([]byte(strings.TrimPrefix(message, rawResultPrefix)))
}

// buildEvalScript 把用户脚本包成「执行 → 序列化 → 双通道回送」的 IIFE。
func buildEvalScript(id, base, script string) string {
	return `(async () => {
  const id = ` + quoteJS(id) + `;
  let body;
  try {
    const value = await (` + script + `);
    body = JSON.stringify({ id: id, ok: true, value: value === undefined ? null : value });
  } catch (e) {
    body = JSON.stringify({ id: id, ok: false, error: String((e && e.message) || e) });
  }
  try { window.chrome.webview.postMessage(` + quoteJS(rawResultPrefix) + ` + body); } catch (e) {}
  try { await fetch(` + quoteJS(base+bridgePathResult) + `, { method: 'POST', mode: 'no-cors', body: body }); } catch (e) {}
})()`
}

func randomID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// quoteJS 用 JSON 字符串字面量给 JS 源码转义（等价 JSON.stringify 的产物）。
func quoteJS(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

// urlQueryEscape 只转义哨兵页拼 URL 需要的字符，避免引入额外依赖。
func urlQueryEscape(value string) string {
	var out strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r == '~':
			out.WriteRune(r)
		default:
			out.WriteString(fmt.Sprintf("%%%02X", r))
		}
	}
	return out.String()
}
