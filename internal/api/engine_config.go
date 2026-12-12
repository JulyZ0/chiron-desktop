package api

import (
	"crypto/subtle"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

func internalTokenMW(cfg *config.Config, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Internal-Token")
		if cfg.InternalToken == "" || token == "" || subtle.ConstantTimeCompare([]byte(cfg.InternalToken), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		if r.URL.Path == "/v1/internal/db/execute" || r.URL.Path == "/v1/internal/db/batch-execute" {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				host = r.RemoteAddr
			}
			ip := net.ParseIP(host)
			if ip == nil || (!ip.IsLoopback() && !ip.IsPrivate()) {
				slog.Warn("internal db write rejected from non-local address",
					"remote", r.RemoteAddr, "path", r.URL.Path)
				http.Error(w, "forbidden: db write only allowed from local/private network", http.StatusForbidden)
				return
			}
		}

		next(w, r)
	}
}

var envFirstKeys = map[string]struct{}{
	"knowledge_service_url": {},
	"internal_token":        {},
	"jwt_secret":            {},
	"gateway_internal_url":  {},
	"sandbox_service_url":   {},
}

func pruneEnvFirstEmpty(in map[string]interface{}) map[string]interface{} {
	if len(in) == 0 {
		return in
	}
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		if _, guarded := envFirstKeys[k]; guarded {
			if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
				continue
			}
		}
		out[k] = v
	}
	return out
}

func EngineConfig(cfg *config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db.Pool == nil {
			NotFound(w, "database unavailable")
			return
		}
		store := settings.New(db.Pool, cfg.AppSecret)
		m, err := store.LoadConfig(r.Context(), "python")
		if err != nil {
			slog.Error("engine config load failed", "error", err)
			InternalError(w, "failed to load engine config")
			return
		}
		m = pruneEnvFirstEmpty(m)
		m["llm_provider_catalog"] = llmProviderCatalogPayload()
		OK(w, m)
	}
}

func KnowledgeConfig(cfg *config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db.Pool == nil {
			NotFound(w, "database unavailable")
			return
		}
		store := settings.New(db.Pool, cfg.AppSecret)
		m, err := store.LoadConfig(r.Context(), "knowledge")
		if err != nil {
			slog.Error("knowledge config load failed", "error", err)
			InternalError(w, "failed to load knowledge config")
			return
		}
		if m == nil {
			m = map[string]interface{}{}
		}
		OK(w, m)
	}
}
