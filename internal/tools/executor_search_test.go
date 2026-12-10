package tools

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// ddgFixture 是一个精简的 DuckDuckGo 结果页（结构照真实页面）。
const ddgFixture = `<!DOCTYPE html><html><body>
<div class="result results_links">
  <a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fa&#x26;k=v">First   Result</a>
  <a class="result__snippet" href="#">第一个摘要</a>
</div>
<div class="result results_links">
  <a class="result__a" href="https://direct.example.org/b">Second Result</a>
  <a class="result__snippet">第二个 <b>摘要</b></a>
</div>
<div class="result">
  <a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.net%2Fc">Third</a>
</div>
</body></html>`

func TestParseDuckDuckGoHTML(t *testing.T) {
	results := ParseDuckDuckGoHTML(ddgFixture, 8)
	if len(results) != 3 {
		t.Fatalf("应当解析出 3 条：%d", len(results))
	}
	first := results[0]
	if first["title"] != "First Result" {
		t.Fatalf("标题应当压缩空白：%q", first["title"])
	}
	if first["url"] != "https://example.com/a" {
		t.Fatalf("uddg 跳转没有还原：%q", first["url"])
	}
	if first["snippet"] != "第一个摘要" {
		t.Fatalf("摘要不对：%q", first["snippet"])
	}
	if results[1]["url"] != "https://direct.example.org/b" {
		t.Fatalf("直链应当原样保留：%q", results[1]["url"])
	}
	if results[1]["snippet"] != "第二个 摘要" {
		t.Fatalf("内嵌标签的摘要应当取纯文本：%q", results[1]["snippet"])
	}
	// 没有摘要的条目给空串，而不是缺字段。
	if results[2]["snippet"] != "" {
		t.Fatalf("缺摘要时应当是空串：%v", results[2]["snippet"])
	}
	if results[2]["url"] != "https://example.net/c" {
		t.Fatalf("协议相对链接应当补 https：%q", results[2]["url"])
	}
}

func TestParseDuckDuckGoHTMLLimit(t *testing.T) {
	if got := len(ParseDuckDuckGoHTML(ddgFixture, 1)); got != 1 {
		t.Fatalf("上限应当是 1：%d", got)
	}
	if got := len(ParseDuckDuckGoHTML("<html></html>", 8)); got != 0 {
		t.Fatalf("空页面应当 0 条：%d", got)
	}
	if got := len(ParseDuckDuckGoHTML(ddgFixture, 0)); got != 3 {
		t.Fatalf("maxResults=0 应当回落成默认值：%d", got)
	}
}

func TestDecodeSearchRedirect(t *testing.T) {
	cases := map[string]string{
		"//duckduckgo.com/l/?uddg=https%3A%2F%2Fa.example%2Fx": "https://a.example/x",
		"https://direct.example/y":                             "https://direct.example/y",
		"//example.com/z":                                      "https://example.com/z",
		"":                                                     "",
	}
	for input, want := range cases {
		if got := DecodeSearchRedirect(input); got != want {
			t.Fatalf("%q 应当还原成 %q，实际 %q", input, want, got)
		}
	}
}

func TestWebSearchEndToEnd(t *testing.T) {
	var gotForm string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("应当是 POST：%s", r.Method)
		}
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		gotForm = string(body)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(ddgFixture))
	}))
	defer server.Close()

	original := DuckDuckGoHTMLURL
	DuckDuckGoHTMLURL = server.URL
	defer func() { DuckDuckGoHTMLURL = original }()
	// httptest 监听在高位端口，SSRF 白名单两类检查都会拦；
	// 放行 127.0.0.1 后 ValidateURL 直接短路返回（含端口检查）。
	t.Setenv(AllowPrivateHostsEnv, "127.0.0.1")

	exec := newTestWorkspace(t)
	result, err := exec.Execute("web_search", map[string]any{"query": "chiron 迁移", "max_results": float64(2)})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] != nil {
		t.Fatalf("不该失败：%+v", result)
	}
	if result["count"] != 2 {
		t.Fatalf("应当只返回 2 条：%v", result["count"])
	}
	if result["query"] != "chiron 迁移" {
		t.Fatalf("query 回显不对：%v", result["query"])
	}
	formValues, parseErr := url.ParseQuery(gotForm)
	if parseErr != nil {
		t.Fatalf("请求体不是表单：%q", gotForm)
	}
	if formValues.Get("q") != "chiron 迁移" {
		t.Fatalf("表单 q 不对：%v", formValues)
	}

	items := result["results"].([]map[string]any)
	if !strings.HasPrefix(items[0]["snippet"].(string), externalWebNotice) {
		t.Fatalf("摘要应当带不可信声明：%q", items[0]["snippet"])
	}
}

func TestWebSearchErrors(t *testing.T) {
	exec := newTestWorkspace(t)

	empty, err := exec.Execute("web_search", map[string]any{"query": "  "})
	if err != nil {
		t.Fatalf("不该抛 Go 错误：%v", err)
	}
	if empty["error"] != "query is required" {
		t.Fatalf("空查询文案不对：%+v", empty)
	}

	// 后端 500：应当是可用的错误形状，而不是崩。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	original := DuckDuckGoHTMLURL
	DuckDuckGoHTMLURL = server.URL
	defer func() { DuckDuckGoHTMLURL = original }()

	failed, err := exec.Execute("web_search", map[string]any{"query": "x"})
	if err != nil {
		t.Fatalf("不该抛 Go 错误：%v", err)
	}
	if failed["error"] == nil || !strings.Contains(failed["error"].(string), "web search unavailable") {
		t.Fatalf("500 应当报 unavailable：%+v", failed)
	}
}

func TestSearchResultSummary(t *testing.T) {
	if got := searchResultSummary(map[string]any{"count": 3}); !strings.Contains(got, "3") {
		t.Fatalf("摘要不对：%s", got)
	}
	if got := searchResultSummary(map[string]any{"error": "boom"}); !strings.Contains(got, "boom") {
		t.Fatalf("失败摘要不对：%s", got)
	}
}
