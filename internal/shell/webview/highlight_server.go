package webview

// 高亮 HTTP 服务：frontend-vue/electron/browser-highlight-server.cjs 的 Go 对等实现。
//
// 契约（按 .cjs 逐条对齐）：
//
//	POST /highlight  其它方法 405 / 其它路径 404
//	body > 32KiB     413
//	非 JSON          400 bad-json
//	校验失败         403 + reason（bad-body / bad-token / no-action）
//	执行成功         200 {ok:true, result}
//	执行失败         200 {ok:false, error}
//
// 响应头固定为 application/json; charset=utf-8 + content-length + cache-control:no-store。
// 端口 0 由系统分配，监听 127.0.0.1。
//
// 调用方是 python 引擎（python-engine/app/tools/browser.py:613-641）：它用 0.2s 超时
// POST 一次并**忽略响应体**（纯通知），所以这里的响应快慢不影响工具结果。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

const (
	// MaxHighlightBodyBytes 抄自 browser-highlight-server.cjs:7。
	MaxHighlightBodyBytes = 32 * 1024

	// highlightPath 抄自 browser-highlight-server.cjs:36。
	highlightPath = "/highlight"
)

// HighlightHandler 是实际执行高亮的回调（对应 .cjs 的 onHighlight）。
// 返回值会被放进 {ok:true, result}；错误会变成 {ok:false, error}。
type HighlightHandler func(HighlightRequest) (any, error)

// HighlightServerOptions 对应 startHighlightServer 的 options。
type HighlightServerOptions struct {
	Token       string
	OnHighlight HighlightHandler
	Host        string
	Port        int
}

// HighlightServer 对应 startHighlightServer 解析出来的对象。
type HighlightServer struct {
	URL   string
	Port  int
	Token string

	ln  net.Listener
	srv *http.Server
}

// StartHighlightServer 移植 browser-highlight-server.cjs:9-92。
func StartHighlightServer(options HighlightServerOptions) (*HighlightServer, error) {
	token := options.Token
	if token == "" {
		return nil, errors.New("高亮服务需要 token")
	}
	if options.OnHighlight == nil {
		return nil, errors.New("高亮服务需要 onHighlight 回调")
	}
	host := options.Host
	if host == "" {
		host = "127.0.0.1"
	}

	server := &HighlightServer{Token: token}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		reply := func(status int, payload any) {
			body, err := json.Marshal(payload)
			if err != nil {
				body = []byte(`{"ok":false,"error":"encode-failed"}`)
			}
			w.Header().Set("content-type", "application/json; charset=utf-8")
			w.Header().Set("content-length", fmt.Sprintf("%d", len(body)))
			w.Header().Set("cache-control", "no-store")
			w.WriteHeader(status)
			_, _ = w.Write(body)
		}

		if r.Method != http.MethodPost {
			reply(http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method-not-allowed"})
			return
		}
		if r.URL.Path != highlightPath {
			reply(http.StatusNotFound, map[string]any{"ok": false, "error": "not-found"})
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, MaxHighlightBodyBytes+1))
		if err != nil {
			reply(http.StatusBadRequest, map[string]any{"ok": false, "error": "bad-json"})
			return
		}
		if len(body) > MaxHighlightBodyBytes {
			reply(http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "too-large"})
			return
		}
		var parsed map[string]any
		if err := json.Unmarshal(body, &parsed); err != nil || parsed == nil {
			reply(http.StatusBadRequest, map[string]any{"ok": false, "error": "bad-json"})
			return
		}
		check := ValidateHighlightRequest(body, token)
		if !check.OK {
			reply(http.StatusForbidden, map[string]any{"ok": false, "error": check.Reason})
			return
		}
		result, err := options.OnHighlight(check.Request)
		if err != nil {
			reply(http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		reply(http.StatusOK, map[string]any{"ok": true, "result": result})
	})

	addr := fmt.Sprintf("%s:%d", host, options.Port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	server.ln = listener
	if tcp, ok := listener.Addr().(*net.TCPAddr); ok {
		server.Port = tcp.Port
	}
	server.URL = fmt.Sprintf("http://%s:%d", host, server.Port)
	server.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 64 << 10}
	go func() {
		// 关闭时的 ErrServerClosed 属正常退出；其它错误只影响高亮，不影响主流程。
		_ = server.srv.Serve(listener)
	}()
	return server, nil
}

// Close 对应 .cjs 返回对象上的 close()（含 closeAllConnections 语义）。
func (s *HighlightServer) Close() error {
	if s == nil || s.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := s.srv.Shutdown(ctx)
	if s.ln != nil {
		_ = s.ln.Close()
	}
	return err
}
