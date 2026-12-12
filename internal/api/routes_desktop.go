package api

import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func registerDesktopRoutes(
	mux *http.ServeMux,
	authMW, rlMW routeMiddleware,
	upstreamClient *engine.UpstreamClient,
) {
	mux.Handle("POST /v1/desktop/infer", authMW(rlMW(DesktopInferHandler(upstreamClient))))
}
