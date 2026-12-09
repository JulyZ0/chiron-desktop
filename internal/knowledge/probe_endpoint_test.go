package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// **健康响应：状态码 200 且 ok 为 true**。
func TestProbeEndpointHealthy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("应请求 /healthz，实际 %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "status": "ready"}`))
	}))
	defer server.Close()

	got := ProbeEndpoint(context.Background(), server.URL, "tok", time.Second)

	if !got.OK {
		t.Fatalf("应健康：%+v", got)
	}
	if got.StatusCode != http.StatusOK {
		t.Fatalf("status_code 应是 200：%d", got.StatusCode)
	}
	// **健康时 detail 应为空**
	if got.Detail != "" {
		t.Fatalf("健康时不该有 detail：%q", got.Detail)
	}
}

// **`ok` 缺失时默认为 true**（对应 Python 的 `body.get("ok", True)`）。
//
// 这是最容易写错的一处：Go 的 `bool` 零值是 `false`，直接解析到
// `ProbeResult` 会把「没写 ok」当成「ok 为 false」。
func TestProbeEndpointOKMissingDefaultsTrue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// **没有 ok 字段**
		_, _ = w.Write([]byte(`{"status": "ready"}`))
	}))
	defer server.Close()

	got := ProbeEndpoint(context.Background(), server.URL, "", time.Second)

	if !got.OK {
		t.Fatalf("`ok` 缺失时应视为健康：%+v", got)
	}
}

// **响应不是 JSON 时，只看状态码**。
func TestProbeEndpointNonJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json at all"))
	}))
	defer server.Close()

	got := ProbeEndpoint(context.Background(), server.URL, "", time.Second)

	if !got.OK {
		t.Fatalf("非 JSON 但状态码 200 应算健康：%+v", got)
	}
	if got.StatusCode != http.StatusOK {
		t.Fatalf("status_code 应是 200：%d", got.StatusCode)
	}
}

// **`ok` 显式为 false 时不算健康，并取响应里的 detail**。
func TestProbeEndpointExplicitFalse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok": false, "detail": "索引器挂了"}`))
	}))
	defer server.Close()

	got := ProbeEndpoint(context.Background(), server.URL, "", time.Second)

	if got.OK {
		t.Fatalf("ok=false 不该算健康：%+v", got)
	}
	if got.Detail != "索引器挂了" {
		t.Fatalf("应取响应里的 detail：%q", got.Detail)
	}
}

// **状态码 >= 400 时即使 ok 为 true 也不算健康**。
func TestProbeEndpointHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	got := ProbeEndpoint(context.Background(), server.URL, "", time.Second)

	if got.OK {
		t.Fatalf("500 不该算健康：%+v", got)
	}
	if got.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status_code 应是 500：%d", got.StatusCode)
	}
}

// **不可达是业务结果，不是错误**（status_code 为 0）。
func TestProbeEndpointUnreachable(t *testing.T) {
	// **起一个服务再关掉，拿一个确定不可达的地址**
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()

	got := ProbeEndpoint(context.Background(), url, "", 500*time.Millisecond)

	if got.OK {
		t.Fatalf("不可达不该算健康：%+v", got)
	}
	if got.StatusCode != 0 {
		t.Fatalf("不可达时 status_code 应为 0：%d", got.StatusCode)
	}
	// **detail 应以「服务不可达」开头**
	//
	// **用 HasPrefix 而不是切片**：Go 的字符串切片按字节，
	// 而「服务不可达」是 15 字节（5 个 CJK 字符）。`got.Detail[:5]` 会
	// 截断成非法 UTF-8。这个错我第一版就犯了。
	if !strings.HasPrefix(got.Detail, "服务不可达") {
		t.Fatalf("detail 应说明不可达：%q", got.Detail)
	}
}

// **空地址直接返回不可达，不发请求**。
func TestProbeEndpointEmptyURL(t *testing.T) {
	got := ProbeEndpoint(context.Background(), "   ", "", time.Second)

	if got.OK {
		t.Fatalf("空地址不该算健康：%+v", got)
	}
	if got.StatusCode != 0 {
		t.Fatalf("空地址时 status_code 应为 0：%d", got.StatusCode)
	}
}

// **请求带内部凭据头**。
func TestProbeEndpointSendsInternalToken(t *testing.T) {
	var seen string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("X-Internal-Token")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	_ = ProbeEndpoint(context.Background(), server.URL, "secret-token", time.Second)

	if seen != "secret-token" {
		t.Fatalf("应带 X-Internal-Token 头：%q", seen)
	}
}

// **空凭据时不发那个头**。
func TestProbeEndpointNoTokenHeader(t *testing.T) {
	var present bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, present = r.Header["X-Internal-Token"]
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	_ = ProbeEndpoint(context.Background(), server.URL, "", time.Second)

	if present {
		t.Fatal("空凭据时不该带头")
	}
}

// **地址末尾的斜杠会被去掉，不产生 `//healthz`**。
func TestProbeEndpointTrailingSlash(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	_ = ProbeEndpoint(context.Background(), server.URL+"/", "", time.Second)

	if path != "/healthz" {
		t.Fatalf("路径应是 /healthz：%q", path)
	}
}

// **超时生效**。
func TestProbeEndpointTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	start := time.Now()
	got := ProbeEndpoint(context.Background(), server.URL, "", 50*time.Millisecond)
	elapsed := time.Since(start)

	if got.OK {
		t.Fatalf("超时不该算健康：%+v", got)
	}
	// **应该在 50ms 左右返回，不该等满 300ms**
	if elapsed > 250*time.Millisecond {
		t.Fatalf("超时未生效，耗时 %v", elapsed)
	}
}

// ProbeOutcome 的 JSON 字段名必须与 Python 的 `{ok, status_code, detail}` 一致。
func TestProbeOutcomeJSONKeys(t *testing.T) {
	raw, err := json.Marshal(ProbeOutcome{OK: true, StatusCode: 200, Detail: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ok", "status_code", "detail"} {
		if _, exists := decoded[key]; !exists {
			t.Fatalf("缺少字段 %q：%s", key, raw)
		}
	}
}
