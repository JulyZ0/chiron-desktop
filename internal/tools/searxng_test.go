package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFetchSearXNGJSON(t *testing.T) {
	var gotQuery, gotFormat, gotLanguage string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("q")
		gotFormat = r.URL.Query().Get("format")
		gotLanguage = r.URL.Query().Get("language")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]string{
				{"title": "第一条", "url": "https://example.com/1", "content": "摘要一"},
				{"title": "", "url": "https://example.com/skip"},
				{"title": "第二条", "url": "https://example.com/2", "content": ""},
			},
		})
	}))
	defer server.Close()

	cfg := SearchConfig{BaseURL: server.URL, Language: "zh-CN", Timeout: 5 * time.Second, AllowPrivate: true}
	results, err := fetchSearXNG(context.Background(), cfg, "golang", 5)
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	if gotQuery != "golang" || gotFormat != "json" || gotLanguage != "zh-CN" {
		t.Fatalf("请求参数不对：q=%q format=%q language=%q", gotQuery, gotFormat, gotLanguage)
	}
	if len(results) != 2 {
		t.Fatalf("空标题条目应被跳过，实际 %d 条", len(results))
	}
	snippet := results[0]["snippet"].(string)
	if !strings.Contains(snippet, externalWebNotice) || !strings.Contains(snippet, "摘要一") {
		t.Fatalf("摘要应带外部内容声明：%q", snippet)
	}
	if results[1]["snippet"] != "" {
		t.Fatalf("空摘要不应加声明：%v", results[1]["snippet"])
	}
}

func TestFetchSearXNGHTMLHint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>search</body></html>"))
	}))
	defer server.Close()

	cfg := SearchConfig{BaseURL: server.URL, Timeout: 5 * time.Second, AllowPrivate: true}
	_, err := fetchSearXNG(context.Background(), cfg, "golang", 5)
	if err == nil || !strings.Contains(err.Error(), "search.formats") {
		t.Fatalf("HTML 响应应提示开启 JSON 输出：%v", err)
	}
}

func TestFetchSearXNGForbiddenHint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()

	cfg := SearchConfig{BaseURL: server.URL, Timeout: 5 * time.Second, AllowPrivate: true}
	_, err := fetchSearXNG(context.Background(), cfg, "golang", 5)
	if err == nil || !strings.Contains(err.Error(), "search.formats") {
		t.Fatalf("403 应提示开启 JSON 输出：%v", err)
	}
}

func TestWebSearchFallsBackToDuckDuckGo(t *testing.T) {
	ddg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(ddgFixture))
	}))
	defer ddg.Close()

	// DDG 的 URL 校验走严格版 ValidateURL；测试实例在 127.0.0.1，需显式放行。
	t.Setenv(AllowPrivateHostsEnv, "127.0.0.1")
	previous := DuckDuckGoHTMLURL
	DuckDuckGoHTMLURL = ddg.URL
	defer func() { DuckDuckGoHTMLURL = previous }()

	exec := &Executor{searchCfg: SearchConfig{
		BaseURL:      "http://127.0.0.1:1",
		Timeout:      2 * time.Second,
		AllowPrivate: true,
	}}
	result, err := exec.webSearch("golang", 5)
	if err != nil {
		t.Fatalf("webSearch 不应返回 error：%v", err)
	}
	if result["provider"] != "duckduckgo" {
		t.Fatalf("应回退 DDG：%v", result["provider"])
	}
	if reason, _ := result["fallback_reason"].(string); reason == "" {
		t.Fatal("回退时应带 fallback_reason，便于诊断 SearXNG 失败原因")
	}
	if count, _ := result["count"].(int); count != 3 {
		t.Fatalf("回退结果条数不对：%v", result["count"])
	}
}
