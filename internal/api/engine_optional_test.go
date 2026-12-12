package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 这一组测试从 **HTTP 层**证明"没有引擎也能服务"：
// 路由照常注册、纯 Go 路径正常返回、只有真正依赖引擎的路径回 503 带明确错误码。
//
// 为什么要在 HTTP 层测一次：前面的测试都在函数级（components、stack），
// 而"路由有没有被注册"只有真的打一次请求才知道——漏注册会变成 SPA 兜底的
// 200 index.html，那种错误最难查。

// passthroughMW 是直通中间件（测试里不需要鉴权/限流）。
func passthroughMW(next http.Handler) http.Handler { return next }

func newEngineLessMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	// upstreamClient 显式传 nil：模拟"未配置引擎"的部署形态。
	registerProxyRoutes(mux, passthroughMW, passthroughMW, passthroughMW, nil, nil, nil)
	return mux
}

func TestProxyRouteAnswers503WithoutEngine(t *testing.T) {
	mux := newEngineLessMux(t)
	// `/v1/capabilities` 是纯代理路径（本地还没有实现）。
	request := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("应当回 503，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是 JSON：%v（%s）", err, recorder.Body.String())
	}
	if payload["code"] != "engine_not_configured" {
		t.Fatalf("错误码应当是 engine_not_configured：%+v", payload)
	}
}

func TestProxyRouteIsRegisteredWithoutEngine(t *testing.T) {
	mux := newEngineLessMux(t)
	request := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	// 区分"路由没注册"和"注册了但引擎缺失"：
	// 前者会被 ServeMux 回 404（或上游 SPA 兜底 200），后者才回 503。
	if recorder.Code == http.StatusNotFound {
		t.Fatal("代理路由必须照常注册（否则请求落到 SPA 兜底，最难排查）")
	}
}

func TestKnowledgeBaseListWorksWithoutEngine(t *testing.T) {
	mux := newEngineLessMux(t)
	// `/v1/kb` 的 GET 在 P7-3 已本地化，不依赖引擎。
	request := httptest.NewRequest(http.MethodGet, "/v1/kb", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	// 没有数据库时本地实现返回空列表（与 Python 同行为），不是 503。
	if recorder.Code != http.StatusOK && recorder.Code != http.StatusUnauthorized {
		t.Fatalf("本地路径不该因为缺引擎而失败：%d %s",
			recorder.Code, recorder.Body.String())
	}
}
