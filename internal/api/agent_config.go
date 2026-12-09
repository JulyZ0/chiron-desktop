package api

import (
	"log/slog"
	"net/http"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

func AgentConfig(cfg *config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db.Pool == nil {
			NotFound(w, "database unavailable")
			return
		}
		store := settings.New(db.Pool, cfg.AppSecret)
		m, err := store.LoadConfig(r.Context(), "agent")
		if err != nil {
			slog.Error("agent config load failed", "error", err)
			InternalError(w, "failed to load agent config")
			return
		}
		if m == nil {
			m = map[string]interface{}{}
		}
		OK(w, m)
	}
}
