package webview

// 高亮 HTTP 服务的契约测试：状态码、响应体、token 校验、body 上限。
// 全部按 browser-highlight-server.cjs 的分支逐条对齐。

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func startTestHighlightServer(t *testing.T, handler HighlightHandler) *HighlightServer {
	t.Helper()
	server, err := StartHighlightServer(HighlightServerOptions{Token: "tok", OnHighlight: handler})
	if err != nil {
		t.Fatalf("StartHighlightServer 失败: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server
}

func postHighlight(t *testing.T, server *HighlightServer, body string) (int, map[string]any) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post(server.URL+highlightPath, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST 失败: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var payload map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	return resp.StatusCode, payload
}

func TestHighlightServerRequiresTokenAndHandler(t *testing.T) {
	if _, err := StartHighlightServer(HighlightServerOptions{}); err == nil {
		t.Fatal("缺 token 必须报错")
	}
	if _, err := StartHighlightServer(HighlightServerOptions{Token: "t"}); err == nil {
		t.Fatal("缺 onHighlight 必须报错")
	}
}

func TestHighlightServerHappyPath(t *testing.T) {
	var got HighlightRequest
	server := startTestHighlightServer(t, func(request HighlightRequest) (any, error) {
		got = request
		return map[string]any{"ok": true, "found": true, "painted": "element"}, nil
	})
	status, payload := postHighlight(t, server, `{"token":"tok","action":"click","selector":"#a","label":"点击","seq":3}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if payload["ok"] != true {
		t.Fatalf("payload = %v", payload)
	}
	result, _ := payload["result"].(map[string]any)
	if result["painted"] != "element" {
		t.Fatalf("result = %v", result)
	}
	if got.Action != "click" || got.Selector != "#a" || got.Label != "点击" || got.Seq != 3 {
		t.Fatalf("请求体没有正确解析: %+v", got)
	}
}

func TestHighlightServerMethodAndPath(t *testing.T) {
	server := startTestHighlightServer(t, func(HighlightRequest) (any, error) { return nil, nil })

	resp, err := http.Get(server.URL + highlightPath)
	if err != nil {
		t.Fatalf("GET 失败: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", resp.StatusCode)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	resp2, err := client.Post(server.URL+"/nope", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST 失败: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("未知路径 status = %d, want 404", resp2.StatusCode)
	}
}

func TestHighlightServerRejectsBadTokenAndBody(t *testing.T) {
	server := startTestHighlightServer(t, func(HighlightRequest) (any, error) { return nil, nil })

	status, payload := postHighlight(t, server, `{"token":"bad","action":"click"}`)
	if status != http.StatusForbidden || payload["error"] != "bad-token" {
		t.Fatalf("错 token: status=%d payload=%v", status, payload)
	}

	status, payload = postHighlight(t, server, `{"token":"tok","action":"  "}`)
	if status != http.StatusForbidden || payload["error"] != "no-action" {
		t.Fatalf("空 action: status=%d payload=%v", status, payload)
	}

	status, payload = postHighlight(t, server, `not json`)
	if status != http.StatusBadRequest || payload["error"] != "bad-json" {
		t.Fatalf("坏 JSON: status=%d payload=%v", status, payload)
	}
}

func TestHighlightServerRejectsOversizeBody(t *testing.T) {
	server := startTestHighlightServer(t, func(HighlightRequest) (any, error) { return nil, nil })
	big := `{"token":"tok","action":"click","pad":"` + strings.Repeat("x", MaxHighlightBodyBytes) + `"}`
	status, payload := postHighlight(t, server, big)
	if status != http.StatusRequestEntityTooLarge || payload["error"] != "too-large" {
		t.Fatalf("超大 body: status=%d payload=%v", status, payload)
	}
}

func TestHighlightServerReportsHandlerError(t *testing.T) {
	server := startTestHighlightServer(t, func(HighlightRequest) (any, error) {
		return nil, errors.New("inject failed")
	})
	status, payload := postHighlight(t, server, `{"token":"tok","action":"click"}`)
	// .cjs: onHighlight 失败仍然是 200，只是 ok:false。
	if status != http.StatusOK || payload["ok"] != false || payload["error"] != "inject failed" {
		t.Fatalf("status=%d payload=%v", status, payload)
	}
}

// TestHighlightEndToEnd 走 Service 的真实接线：高亮服务 → Host 无视图 → {skipped:'no-view'}。
func TestHighlightEndToEndWithoutView(t *testing.T) {
	service := New()
	url, token, err := service.EnsureHighlightServer()
	if err != nil {
		t.Fatalf("EnsureHighlightServer 失败: %v", err)
	}
	defer func() { _ = service.ServiceShutdown() }()
	if token == "" || len(token) != highlightTokenBytes*2 {
		t.Fatalf("token 长度异常: %q", token)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post(url+highlightPath, "application/json",
		strings.NewReader(`{"token":"`+token+`","action":"click"}`))
	if err != nil {
		t.Fatalf("POST 失败: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if payload["ok"] != true {
		t.Fatalf("payload = %v", payload)
	}
	result, _ := payload["result"].(map[string]any)
	if result["skipped"] != "no-view" {
		t.Fatalf("没有视图时应回 skipped=no-view, got %v", result)
	}

	// 幂等：再要一次还是同一个实例。
	url2, token2, err := service.EnsureHighlightServer()
	if err != nil || url2 != url || token2 != token {
		t.Fatalf("EnsureHighlightServer 不幂等: %q %q %v", url2, token2, err)
	}
}
