package sandbox

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// HTTP 契约与 `sandbox-service/service.py` 逐字段一致：
//
//	GET  /v1/internal/exec/health  → {"status":"ok","service":"chiron-sandbox"}
//	GET  /v1/internal/exec/stats   → {max_inflight, queue_timeout_seconds, inflight, queued, executed_total, rejected_total}
//	POST /v1/internal/exec/run     → {stdout, stderr, exit_code, truncated}
//
// 令牌走 `X-Internal-Token` 头；未配置令牌返回 503，令牌不匹配返回 401。

// Handler 返回适配的 http.Handler。
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/internal/exec/health", s.handleHealth)
	mux.HandleFunc("GET /v1/internal/exec/stats", s.handleStats)
	mux.HandleFunc("POST /v1/internal/exec/run", s.handleRun)
	return mux
}

func (s *Service) requireToken(w http.ResponseWriter, r *http.Request) bool {
	ok, status, message := s.TokenOK(r.Header.Get("X-Internal-Token"))
	if ok {
		return true
	}
	if status == http.StatusServiceUnavailable {
		writeJSON(w, status, map[string]any{"detail": message})
		return false
	}
	writeJSON(w, status, map[string]any{"detail": message})
	return false
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !s.requireToken(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "service": "chiron-sandbox"})
}

func (s *Service) handleStats(w http.ResponseWriter, r *http.Request) {
	if !s.requireToken(w, r) {
		return
	}
	stats := s.Stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"max_inflight":          stats.MaxInflight,
		"queue_timeout_seconds": stats.QueueTimeout.Seconds(),
		"inflight":              stats.Inflight,
		"queued":                stats.Queued,
		"executed_total":        stats.ExecutedTotal,
		"rejected_total":        stats.RejectedTotal,
	})
}

// runRequestBody 对应 Python 的 RunRequest。
type runRequestBody struct {
	Command        string `json:"command"`
	TenantID       string `json:"tenant_id"`
	UserID         string `json:"user_id"`
	SessionID      string `json:"session_id"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func (s *Service) handleRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireToken(w, r) {
		return
	}
	var body runRequestBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": "invalid request body"})
		return
	}
	if body.Command == "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": "command is required"})
		return
	}

	result := s.Execute(r.Context(), ExecRequest{
		Command:        body.Command,
		TenantID:       body.TenantID,
		UserID:         body.UserID,
		SessionID:      body.SessionID,
		TimeoutSeconds: body.TimeoutSeconds,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"stdout":    result.Stdout,
		"stderr":    result.Stderr,
		"exit_code": result.ExitCode,
		"truncated": result.Truncated,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("sandbox: 写响应失败", "error", err)
	}
}
