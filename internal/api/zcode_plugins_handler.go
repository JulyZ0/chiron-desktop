package api

import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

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
	mux.Handle("GET /v1/commands", authMW(rlMW(http.HandlerFunc(h.ListCommands))))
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

func (h *ZcodePluginsHandler) ListCommands(w http.ResponseWriter, r *http.Request) {
	if h.python == nil {
		ServiceUnavailable(w, "engine unavailable")
		return
	}
	var resp map[string]interface{}
	if err := h.python.GetJSON(r.Context(), "/v1/commands", &resp); err != nil {
		ServiceUnavailable(w, "plugin command list failed")
		return
	}
	OK(w, resp)
}
