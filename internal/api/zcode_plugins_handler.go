package api

import (
	"net/http"

	"github.com/athenavi/chiron/internal/engine"
)

// ZcodePluginsHandler 是内置 ZCode 插件包清单的只读入口。
//
// 清单与许可证门禁的真相在 Python 引擎（app/plugins/zcode_packages.py）；
// 网关只做认证与代理，避免在 Go 侧再维护一份 manifest。
type ZcodePluginsHandler struct {
	python *engine.PythonClient
}

func NewZcodePluginsHandler(python *engine.PythonClient) *ZcodePluginsHandler {
	return &ZcodePluginsHandler{python: python}
}

func (h *ZcodePluginsHandler) RegisterRoutes(
	mux *http.ServeMux,
	authMW, rlMW routeMiddleware,
) {
	mux.Handle("GET /v1/zcode-plugins", authMW(rlMW(http.HandlerFunc(h.List))))
}

func (h *ZcodePluginsHandler) List(w http.ResponseWriter, r *http.Request) {
	if h.python == nil {
		ServiceUnavailable(w, "engine unavailable")
		return
	}
	var resp map[string]interface{}
	if err := h.python.GetJSON(r.Context(), "/v1/plugins/zcode", &resp); err != nil {
		ServiceUnavailable(w, "zcode plugin list failed")
		return
	}
	OK(w, resp)
}
