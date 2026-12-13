package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// 桌面版分享页靠这条路径打开：网关在 127.0.0.1:<PORT> 上起真 HTTP 口，
// /s/<token> 是前端路由，必须回 index.html；API 前缀照旧交给网关。
func TestSPAOnFSServesShareDeepLink(t *testing.T) {
	dist := fstest.MapFS{
		"index.html": {Data: []byte(
			`<!doctype html><html><head><title>Chiron</title></head>` +
				`<body><script type="module" src="./assets/index-abc.js"></script></body></html>`)},
		"assets/index-abc.js": {Data: []byte("console.log('app')")},
	}

	apiHit := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHit++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	handler, err := SPAOnFS(next, dist)
	if err != nil {
		t.Fatalf("挂 SPA 回退失败：%v", err)
	}

	t.Run("深链回 index.html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, sharePathPrefix+testShareToken, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("状态码 = %d，应为 200：%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("Content-Type = %q，应为 text/html", ct)
		}
		if !strings.Contains(rec.Body.String(), "Chiron") {
			t.Fatalf("body 不是 index.html：%s", rec.Body.String())
		}
		// 桌面产物用 vite base './' 构建：深链下必须靠注入的 <base> 把资源路径拉回根。
		if !strings.Contains(rec.Body.String(), `<base href="/">`) {
			t.Fatalf("index.html 没注入 <base href=\"/\">：%s", rec.Body.String())
		}
		if apiHit != 0 {
			t.Fatalf("前端路由不该打到 API：%d", apiHit)
		}
	})

	t.Run("静态资源直出", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/index-abc.js", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("状态码 = %d，应为 200", rec.Code)
		}
		body, _ := io.ReadAll(rec.Body)
		if !strings.Contains(string(body), "console.log") {
			t.Fatalf("资源内容不对：%s", string(body))
		}
	})

	t.Run("API 前缀交给网关", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/share/"+testShareToken, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("未透传给网关：%d %s", rec.Code, rec.Body.String())
		}
		if apiHit != 1 {
			t.Fatalf("网关命中次数 = %d，应为 1", apiHit)
		}
	})

	t.Run("没有 index.html 时明确失败", func(t *testing.T) {
		if _, err := SPAOnFS(next, fstest.MapFS{}); err == nil {
			t.Fatal("缺 index.html 应返回错误，而不是起一个必然白屏的 SPA")
		}
	})
}
