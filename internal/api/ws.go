package api


import (
	"log/slog"
	"net/http"
)

func checkWebSocketOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if corsOriginAllowed(origin) {
		return true
	}
	slog.Warn("websocket origin rejected: not in allowlist",
		"origin", origin, "path", r.URL.Path)
	return false
}
