package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const ingestStoreTimeout = 10 * time.Second

const ingestUsageEntriesMax = 32

type ingestUsageEntry struct {
	Model        string `json:"model"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	CachedTokens int    `json:"cached_tokens"`
}

type ingestUsageBody struct {
	SessionID string             `json:"session_id"`
	TurnID    string             `json:"turn_id"`
	Provider  string             `json:"provider"`
	Entries   []ingestUsageEntry `json:"entries"`
}

func IngestUsageEvents(w http.ResponseWriter, r *http.Request) {
	var body ingestUsageBody
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	body.SessionID = strings.TrimSpace(body.SessionID)
	body.TurnID = strings.TrimSpace(body.TurnID)
	body.Provider = strings.TrimSpace(body.Provider)

	if body.SessionID == "" || body.TurnID == "" {
		BadRequest(w, "session_id and turn_id are required")
		return
	}
	if len(body.Entries) == 0 {
		OK(w, map[string]interface{}{"stored": 0})
		return
	}
	if len(body.Entries) > ingestUsageEntriesMax {
		BadRequest(w, "too many entries")
		return
	}
	if db.GlobalDBManager == nil {
		JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
		return
	}

	row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT tenant_id, COALESCE(user_id, '') AS user_id
		   FROM sessions
		  WHERE id = $1
		  LIMIT 1`, body.SessionID)
	if err != nil {
		slog.Error("usage ingest: session lookup failed", "error", err, "session", body.SessionID)
		InternalError(w, "lookup failed")
		return
	}
	if row == nil {
		OK(w, map[string]interface{}{"stored": 0, "reason": "unknown session"})
		return
	}
	tenantID := int16(intOf(row["tenant_id"]))
	userID := stringOf(row["user_id"])

	tx, err := db.GlobalDBManager.Begin(r.Context())
	if err != nil {
		slog.Error("usage ingest: begin tx failed", "error", err)
		InternalError(w, "store failed")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(r.Context())
		}
	}()
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM usage_events WHERE session_id = $1 AND turn_id = $2`,
		body.SessionID, body.TurnID); err != nil {
		slog.Error("usage ingest: stale rows delete failed", "session", body.SessionID,
			"turn", body.TurnID, "error", err)
		InternalError(w, "store failed")
		return
	}

	storeCtx, cancel := context.WithTimeout(context.Background(), ingestStoreTimeout)
	defer cancel()

	stored := 0
	for _, entry := range body.Entries {
		model := strings.TrimSpace(entry.Model)
		if entry.InputTokens <= 0 && entry.OutputTokens <= 0 && entry.CachedTokens <= 0 {
			continue
		}
		recordUsageEventTx(storeCtx, tx, UsageEvent{
			TenantID:     tenantID,
			UserID:       userID,
			SessionID:    body.SessionID,
			TurnID:       body.TurnID,
			Model:        model,
			Provider:     body.Provider,
			InputTokens:  entry.InputTokens,
			OutputTokens: entry.OutputTokens,
			CachedTokens: entry.CachedTokens,
			CostCents:    usageCostCents(storeCtx, model, entry.InputTokens, entry.OutputTokens, entry.CachedTokens),
		})
		stored++
	}

	if err := tx.Commit(r.Context()); err != nil {
		slog.Error("usage ingest: commit failed", "session", body.SessionID,
			"turn", body.TurnID, "error", err)
		InternalError(w, "store failed")
		return
	}
	committed = true

	OK(w, map[string]interface{}{"stored": stored})
}
