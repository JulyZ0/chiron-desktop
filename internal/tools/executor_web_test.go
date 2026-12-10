package tools

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebFetchRejectsUnsafeURLs(t *testing.T) {
	exec := newTestWorkspace(t)
	cases := map[string]string{
		"空 URL":     "",
		"非 http 协议": "file:///etc/passwd",
		"内网 IP":     "http://127.0.0.1:8080/x",
		"私网 IP":     "http://192.168.1.1/",
		"不允许的端口":    "http://example.com:22/",
		"云元数据地址":    "http://169.254.169.254/latest/meta-data/",
	}
	for name, rawURL := range cases {
		result, err := exec.Execute("web_fetch", map[string]any{"url": rawURL})
		if err != nil {
			t.Fatalf("%s：不该抛 Go 错误：%v", name, err)
		}
		if result["error"] == nil {
			t.Fatalf("%s 应当被拒：%+v", name, result)
		}
	}
}

// TestWebFetchSuccess 用本地 httptest 服务器验证成功路径。
//
// httptest 监听在 127.0.0.1，会被 SSRF 拦掉——所以这条测试把
// 「允许私网主机」打开（对应 Python 的 SSRF_ALLOW_PRIVATE_HOSTS）。
func TestWebFetchSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>hello world</body></html>"))
	}))
	defer server.Close()

	t.Setenv(AllowPrivateHostsEnv, "127.0.0.1")
	exec := newTestWorkspace(t)

	result, err := exec.Execute("web_fetch", map[string]any{"url": server.URL})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] != nil {
		t.Fatalf("不该失败：%+v", result)
	}
	if result["status_code"] != 200 {
		t.Fatalf("状态码不对：%+v", result["status_code"])
	}
	if !strings.Contains(result["content_type"].(string), "text/html") {
		t.Fatalf("content_type 不对：%v", result["content_type"])
	}
	content := result["content"].(string)
	if !strings.HasPrefix(content, externalWebNotice+"\n") {
		t.Fatalf("正文应当带不可信声明：%q", content[:60])
	}
	if !strings.Contains(content, "hello world") {
		t.Fatalf("正文不对：%q", content)
	}
	if result["url"] != server.URL {
		t.Fatalf("url 字段不对：%v", result["url"])
	}
}

func TestWebFetchHTTPErrorReturnsEmptyContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("not found body"))
	}))
	defer server.Close()

	t.Setenv(AllowPrivateHostsEnv, "127.0.0.1")
	exec := newTestWorkspace(t)
	result, err := exec.Execute("web_fetch", map[string]any{"url": server.URL})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["status_code"] != 404 {
		t.Fatalf("状态码应当是 404：%+v", result)
	}
	if result["content"] != "" {
		t.Fatalf("4xx 时 content 应当为空（与 Python 一致）：%q", result["content"])
	}
	if result["error"] != nil {
		t.Fatalf("4xx 不该是 error 形状：%+v", result)
	}
}

func TestWebFetchTruncatesContent(t *testing.T) {
	body := strings.Repeat("x", 5000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	t.Setenv(AllowPrivateHostsEnv, "127.0.0.1")
	exec := newTestWorkspace(t)
	result, err := exec.Execute("web_fetch", map[string]any{"url": server.URL, "max_chars": float64(100)})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	content := result["content"].(string)
	if len(content) > 100+len(externalWebNotice)+200 {
		t.Fatalf("正文应当被截断：%d 字符", len(content))
	}
	if !strings.Contains(content, "truncated") {
		t.Fatalf("应当带截断提示：%q", content[len(content)-80:])
	}
}

// TestExternalWebNoticeMatchesAgent 防止文案漂移。
//
// tools 不能 import agent（agent 反向依赖 tools），所以靠这条测试
// 直接读 agent 源码比对字面量。
func TestExternalWebNoticeMatchesAgent(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "agent", "untrusted.go"))
	if err != nil {
		t.Skipf("读不到 agent/untrusted.go：%v", err)
	}
	if !strings.Contains(string(raw), `"`+externalWebNotice+`"`) {
		t.Fatalf("tools 的 externalWebNotice 与 agent 的定义漂移了：%q", externalWebNotice)
	}
}

func TestWebFetchFailureHelper(t *testing.T) {
	if webFetchFailure(map[string]any{"content": "x"}) != nil {
		t.Fatal("没有 error 字段时应当返回 nil")
	}
	if err := webFetchFailure(map[string]any{"error": "boom"}); err == nil || err.Error() != "boom" {
		t.Fatalf("应当取出 error：%v", err)
	}
}
