package api

import (
	"context"
	"log/slog"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/jackc/pgx/v5"
)

type UsageEvent struct {
	TenantID     int16
	UserID       string
	SessionID    string
	TurnID       string
	Model        string
	Provider     string
	InputTokens  int
	OutputTokens int
	CachedTokens int
	CostCents    *int
	UsageMissing bool
}

func RecordUsageEvent(ctx context.Context, ev UsageEvent) {
	if ev.Model == "" && ev.InputTokens == 0 && ev.OutputTokens == 0 && ev.CachedTokens == 0 {
		return
	}
	if ev.Provider == "" {
		ev.Provider = resolveProviderForModel(ctx, ev.Model)
	}
	usageEventWrite(ctx, ev)
}

var usageEventWrite = insertUsageEvent

func insertUsageEvent(ctx context.Context, ev UsageEvent) {
	if db.GlobalDBManager == nil {
		return
	}
	_, err := db.GlobalDBManager.Exec(ctx,
		`INSERT INTO usage_events
		   (tenant_id, user_id, session_id, turn_id, model, provider,
		    input_tokens, output_tokens, cached_tokens, cost_cents)
		 VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8, $9, $10)`,
		ev.TenantID, ev.UserID, ev.SessionID, ev.TurnID, ev.Model, ev.Provider,
		ev.InputTokens, ev.OutputTokens, ev.CachedTokens, ev.CostCents)
	if err != nil {
		slog.Warn("usage_events: record failed",
			"user", ev.UserID, "session", ev.SessionID, "model", ev.Model, "error", err)
	}
}

func recordUsageEventTx(ctx context.Context, tx pgx.Tx, ev UsageEvent) {
	if tx == nil {
		RecordUsageEvent(ctx, ev)
		return
	}
	if ev.Model == "" && ev.InputTokens == 0 && ev.OutputTokens == 0 && ev.CachedTokens == 0 {
		return
	}
	if ev.Provider == "" {
		ev.Provider = resolveProviderForModel(ctx, ev.Model)
	}
	_, err := tx.Exec(ctx,
		`INSERT INTO usage_events
		   (tenant_id, user_id, session_id, turn_id, model, provider,
		    input_tokens, output_tokens, cached_tokens, cost_cents)
		 VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8, $9, $10)`,
		ev.TenantID, ev.UserID, ev.SessionID, ev.TurnID, ev.Model, ev.Provider,
		ev.InputTokens, ev.OutputTokens, ev.CachedTokens, ev.CostCents)
	if err != nil {
		slog.Warn("usage_events: record via tx failed",
			"user", ev.UserID, "session", ev.SessionID, "model", ev.Model, "error", err)
	}
}
