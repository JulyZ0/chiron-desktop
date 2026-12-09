package gatewaybridge

// bridge_test.go：整包桥 4a。用自造的 http.Handler 做单测，不接真实路由树
// （真实接线是 4f 的事）。重点钉三件事：透传、拒绝 SSE / 101、不注身份头。

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDoPassesThrough(t *testing.T) {
	var seen struct {
		method, requestURI string
		authorization      string
		tenant, user       string
		body               string
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen.method, seen.requestURI = r.Method, r.RequestURI
		seen.authorization = r.Header.Get("Authorization")
		seen.tenant, seen.user = r.Header.Get("X-Tenant-Id"), r.Header.Get("X-User-Id")
		seen.body = string(body)

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Echo", r.URL.Query().Get("q"))
		w.Header().Add("Set-Cookie", "chiron_token=a; Path=/; HttpOnly")
		w.Header().Add("Set-Cookie", "other=b; Path=/")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	bridge := New(handler)
	resp, err := bridge.Do(http.MethodPost, "/v1/things?q=hello&n=2",
		[]byte(`{"name":"x"}`),
		map[string]string{
			"Authorization": "Bearer real-token",
			"Content-Type":  "application/json",
		})
	if err != nil {
		t.Fatalf("Do 失败：%v", err)
	}

	if resp.Status != http.StatusCreated {
		t.Errorf("状态码 = %d，应为 201", resp.Status)
	}
	if got := string(resp.Body); got != `{"ok":true}` {
		t.Errorf("响应体 = %q", got)
	}
	if resp.Headers["Content-Type"] != "application/json" || resp.Headers["X-Echo"] != "hello" {
		t.Errorf("响应头没透传：%v", resp.Headers)
	}
	// 一头多值：Headers 合并，Values 保留逐条（Set-Cookie 不能被合并吃掉）。
	if got := len(resp.Values["Set-Cookie"]); got != 2 {
		t.Errorf("Set-Cookie 条数 = %d，应为 2（Values 必须保留原值）", got)
	}

	// 请求侧：方法、路径+query、头、体全部原样到达。
	if seen.method != http.MethodPost || seen.requestURI != "/v1/things?q=hello&n=2" {
		t.Errorf("请求行 = %s %s", seen.method, seen.requestURI)
	}
	if seen.authorization != "Bearer real-token" {
		t.Errorf("Authorization = %q，桥必须原样透传真 token", seen.authorization)
	}
	if seen.body != `{"name":"x"}` {
		t.Errorf("请求体 = %q", seen.body)
	}
	// 桥不注身份头：调用方没给，handler 就该看不见（AuthMiddleware 也不认这两个）。
	if seen.user != "" || seen.tenant != "" {
		t.Errorf("桥凭空注了身份头：X-User-Id=%q X-Tenant-Id=%q", seen.user, seen.tenant)
	}
}

func TestDoKeepsCallerIdentityHeaders(t *testing.T) {
	// 反面：调用方自己带了这两个头，桥也不能删、不能改（透传就是透传）。
	var user, tenant string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, tenant = r.Header.Get("X-User-Id"), r.Header.Get("X-Tenant-Id")
	})
	if _, err := New(handler).Do(http.MethodGet, "/v1/x", nil,
		map[string]string{"X-User-Id": "u-1", "X-Tenant-Id": "7"}); err != nil {
		t.Fatalf("Do 失败：%v", err)
	}
	if user != "u-1" || tenant != "7" {
		t.Errorf("调用方给的头被改写：X-User-Id=%q X-Tenant-Id=%q", user, tenant)
	}
}

func TestDoHostHeaderReachesRequest(t *testing.T) {
	var host string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { host = r.Host })
	if _, err := New(handler).Do(http.MethodGet, "/v1/x", nil, map[string]string{"Host": "local-test"}); err != nil {
		t.Fatalf("Do 失败：%v", err)
	}
	if host != "local-test" {
		t.Fatalf("r.Host = %q，应为 local-test", host)
	}
}

func TestDoDefaultsToOKWithNoBody(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	resp, err := New(handler).Do(http.MethodGet, "/v1/silent", nil, nil)
	if err != nil {
		t.Fatalf("Do 失败：%v", err)
	}
	if resp.Status != http.StatusOK || len(resp.Body) != 0 {
		t.Fatalf("空 handler 应得 200 + 空体，实际 %d / %q", resp.Status, resp.Body)
	}
}

// TestDoRejectsEventStream 复刻 handleSSE 的形状：写 SSE 头 → Write + Flush →
// for/select <-r.Context().Done()。recorder 若不取消 ctx，这里会转到安全阀上限。
func TestDoRejectsEventStream(t *testing.T) {
	frames := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		for {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			if _, err := w.Write([]byte("data: {}\n\n")); err != nil {
				return
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			frames++
			if frames > 1000 {
				return // 安全阀：桥没取消 ctx 时让断言失败，而不是挂死测试
			}
		}
	})

	resp, err := New(handler).Do(http.MethodGet, "/v1/events?session_id=s1", nil, nil)
	if !errors.Is(err, ErrStreaming) {
		t.Fatalf("SSE 必须返回 ErrStreaming，实际 err=%v resp=%+v", err, resp)
	}
	if frames > 2 {
		t.Fatalf("handler 写了 %d 帧才停：桥没有及时取消 ctx（recorder 的死循环后果）", frames)
	}
}

func TestDoRejectsUpgrade(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Upgrade", "websocket")
		w.WriteHeader(http.StatusSwitchingProtocols)
		if _, err := w.Write([]byte("not-really-a-socket")); err != nil {
			return
		}
	})
	if _, err := New(handler).Do(http.MethodGet, "/ws/device-fs", nil, nil); !errors.Is(err, ErrUpgrade) {
		t.Fatalf("101 必须返回 ErrUpgrade，实际 %v", err)
	}
}

func TestDoRejectsBadTarget(t *testing.T) {
	called := false
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })
	cases := []struct{ method, path string }{
		{http.MethodGet, "v1/models"}, // 缺前导 /
		{http.MethodGet, ""},
		{"GE T", "/v1/models"},
		{http.MethodGet, "/v1/models\nHost: x"},
	}
	for _, testCase := range cases {
		if _, err := New(handler).Do(testCase.method, testCase.path, nil, nil); err == nil {
			t.Errorf("Do(%q, %q) 应报错", testCase.method, testCase.path)
		}
	}
	if called {
		t.Error("非法目标不该进到 handler（httptest.NewRequest 对非法输入是 panic）")
	}
}

func TestDoEmptyMethodDefaultsToGet(t *testing.T) {
	var method string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { method = r.Method })
	if _, err := New(handler).Do("", "/v1/x", nil, nil); err != nil {
		t.Fatalf("Do 失败：%v", err)
	}
	if method != http.MethodGet {
		t.Fatalf("空 method 应退化 GET，实际 %q", method)
	}
}

func TestDoRequiresHandler(t *testing.T) {
	if _, err := New(nil).Do(http.MethodGet, "/v1/x", nil, nil); !errors.Is(err, ErrNoHandler) {
		t.Fatalf("没有 handler 应返回 ErrNoHandler，实际 %v", err)
	}
	var nilBridge *Bridge
	if _, err := nilBridge.Do(http.MethodGet, "/v1/x", nil, nil); !errors.Is(err, ErrNoHandler) {
		t.Fatalf("nil Bridge 应返回 ErrNoHandler，实际 %v", err)
	}
}

func TestIsEventStream(t *testing.T) {
	cases := map[string]bool{
		"text/event-stream":                  true,
		"text/event-stream; charset=utf-8":   true,
		"TEXT/Event-Stream":                  true,
		" application/json":                  false,
		"text/plain":                         false,
		"":                                   false,
		"text/event-streaming":               false,
		"multipart/form-data; boundary=x":    false,
		"application/json; profile=chiron+1": false,
	}
	for contentType, want := range cases {
		if got := isEventStream(contentType); got != want {
			t.Errorf("isEventStream(%q) = %v，应为 %v", contentType, got, want)
		}
	}
}

func TestValidMethod(t *testing.T) {
	for _, valid := range []string{http.MethodGet, "PROPFIND", "M-SEARCH", "OPTIONS"} {
		if !validMethod(valid) {
			t.Errorf("%q 应是合法 method", valid)
		}
	}
	for _, invalid := range []string{"", "GE T", "GET\n", "GÉT"} {
		if validMethod(invalid) {
			t.Errorf("%q 应是非法 method", invalid)
		}
	}
}

func TestNewRequestBodyIsNotBuffered(t *testing.T) {
	// 整包桥拿的是 []byte，这里只钉「body 原样成为一个可读的请求体」。
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(strings.ToUpper(string(body))))
	})
	resp, err := New(handler).Do(http.MethodPut, "/v1/uploads/1/chunks/0", []byte("abc"), nil)
	if err != nil {
		t.Fatalf("Do 失败：%v", err)
	}
	if string(resp.Body) != "ABC" {
		t.Fatalf("响应体 = %q", resp.Body)
	}
}
