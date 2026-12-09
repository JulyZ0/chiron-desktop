package api


import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const providerBackfillPath = "/v1/billing/backfill-provider"

const providerBackfillDays = 90

const providerBackfillMaxDays = 365

const providerBackfillModelsMax = 200

type providerBackfillBody struct {
	DryRun *bool `json:"dry_run"`
	Days   int   `json:"days"`
}

type providerBackfillCandidate struct {
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Rows     int    `json:"rows"`
}

type providerBackfillUnresolved struct {
	Model string `json:"model"`
	Rows  int    `json:"rows"`
}

func BackfillUsageProvider(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	var body providerBackfillBody
	if r.ContentLength != 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}

	days := body.Days
	if days == 0 {
		days = providerBackfillDays
	}
	if days < 1 || days > providerBackfillMaxDays {
		BadRequest(w, "invalid days (expected 1-365)")
		return
	}
	dryRun := true
	if body.DryRun != nil {
		dryRun = *body.DryRun
	}

	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "usage store unavailable")
		return
	}

	ctx := r.Context()
	rows, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT model               AS model,
		       count(*)            AS rows
		  FROM usage_events
		 WHERE user_id = $1
		   AND (provider IS NULL OR provider = '')
		   AND COALESCE(NULLIF(model, ''), '') <> ''
		   AND `+usageWindowAt("", 2)+`
		 GROUP BY 1
		 ORDER BY rows DESC, model ASC
		 LIMIT $3`, claims.UserID, days, providerBackfillModelsMax+1)
	if err != nil {
		slog.Warn("provider backfill: candidate query failed", "user", claims.UserID, "error", err)
		InternalError(w, "usage query failed")
		return
	}

	truncated := len(rows) > providerBackfillModelsMax
	if truncated {
		rows = rows[:providerBackfillModelsMax]
	}

	candidates := make([]providerBackfillCandidate, 0, len(rows))
	unresolved := make([]providerBackfillUnresolved, 0, len(rows))
	for _, row := range rows {
		model := strings.TrimSpace(stringOf(row["model"]))
		rowCount := intOf(row["rows"])
		if model == "" || rowCount <= 0 {
			continue
		}
		provider := resolveProviderForModel(ctx, model)
		if provider == "" {
			unresolved = append(unresolved, providerBackfillUnresolved{Model: model, Rows: rowCount})
			continue
		}
		candidates = append(candidates, providerBackfillCandidate{
			Model:    model,
			Provider: provider,
			Rows:     rowCount,
		})
	}

	view := map[string]any{
		"dry_run":       dryRun,
		"period_days":   days,
		"candidates":    candidates,
		"unresolved":    unresolved,
		"model_limit":   providerBackfillModelsMax,
		"truncated":     truncated,
		"write_scope":   "provider_only",
		"resolve_basis": "llm_models_then_model_prices",
	}

	if dryRun {
		total := 0
		for _, c := range candidates {
			total += c.Rows
		}
		view["would_update_rows"] = total
		view["updated_rows"] = 0
		OK(w, view)
		return
	}

	updated, models := applyProviderBackfill(ctx, claims.UserID, days, candidates)
	view["updated_rows"] = updated
	view["updated_models"] = models
	OK(w, view)
}

func applyProviderBackfill(
	ctx context.Context,
	userID string,
	days int,
	candidates []providerBackfillCandidate,
) (int, int) {
	total := 0
	models := 0
	for _, c := range candidates {
		tag, err := db.GlobalDBManager.Exec(ctx, `
			UPDATE usage_events
			   SET provider = $1
			 WHERE user_id = $3
			   AND lower(COALESCE(model, '')) = lower($4)
			   AND (provider IS NULL OR provider = '')
			   AND `+usageWindowAt("", 2), c.Provider, days, userID, c.Model)
		if err != nil {
			slog.Warn("provider backfill: update failed",
				"user", userID, "model", c.Model, "provider", c.Provider, "error", err)
			continue
		}
		affected := int(tag.RowsAffected())
		if affected > 0 {
			models++
		}
		total += affected
	}
	return total, models
}
