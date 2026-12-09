package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type SessionTurnMetrics struct {
	TurnID       string `json:"turn_id"`
	Model        string `json:"model"`
	Status       string `json:"status"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	CachedTokens int    `json:"cached_tokens"`
	CacheHit     bool   `json:"cache_hit"`
	CostCents    int    `json:"cost_cents"`
	DurationMs   int64  `json:"duration_ms"`
	CreatedAt    string `json:"created_at"`
}

func RecordSessionMetrics(ctx context.Context, tenant int16, sessionID string, m SessionTurnMetrics) {
	if db.Redis == nil || sessionID == "" || m.TurnID == "" {
		return
	}
	if m.CreatedAt == "" {
		m.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if m.Status == "" {
		m.Status = "completed"
	}
	payload, err := json.Marshal(m)
	if err != nil {
		slog.Warn("session metrics: marshal failed", "session", sessionID, "turn", m.TurnID, "error", err)
		return
	}
	key := sessionMetricsKey(tenantStr(tenant), sessionID)
	if err := db.Redis.Do(ctx, "HSET", key, m.TurnID, string(payload)).Err(); err != nil {
		slog.Warn("session metrics: redis write failed (db 回落仍可用)",
			"session", sessionID, "turn", m.TurnID, "error", err)
		return
	}
	if err := db.Redis.Expire(ctx, key, sessionMetricsTTL).Err(); err != nil {
		slog.Debug("session metrics: expire failed", "session", sessionID, "error", err)
	}
}
