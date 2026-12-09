package api


import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const providerBackfillSampleLimit = 10

type providerBackfillStore interface {
	LoadRows(ctx context.Context) (priceRows []modelProviderRow, catalog []modelProviderRow, err error)
	ApplyAssignments(ctx context.Context, plan []providerBackfillSample) (int64, error)
}

type dbProviderBackfillStore struct{}

func (dbProviderBackfillStore) LoadRows(ctx context.Context) ([]modelProviderRow, []modelProviderRow, error) {
	if db.GlobalDBManager == nil {
		return nil, nil, errors.New("price store unavailable")
	}
	priceRowsRaw, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT model, COALESCE(provider, '') AS provider
		  FROM model_prices`)
	if err != nil {
		return nil, nil, err
	}
	catalogRaw, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT btrim(name)     AS model, btrim(provider) AS provider
		  FROM llm_models
		 WHERE name IS NOT NULL AND btrim(name) <> ''
		   AND provider IS NOT NULL AND btrim(provider) <> ''
		UNION ALL
		SELECT btrim(id)       AS model, btrim(provider) AS provider
		  FROM llm_models
		 WHERE id IS NOT NULL AND btrim(id) <> ''
		   AND provider IS NOT NULL AND btrim(provider) <> ''`)
	if err != nil {
		return nil, nil, err
	}
	return toModelProviderRows(priceRowsRaw), toModelProviderRows(catalogRaw), nil
}

func (dbProviderBackfillStore) ApplyAssignments(ctx context.Context, plan []providerBackfillSample) (int64, error) {
	if len(plan) == 0 {
		return 0, nil
	}
	if db.GlobalDBManager == nil {
		return 0, errors.New("price store unavailable")
	}
	var applied int64
	err := db.GlobalDBManager.WithTransaction(ctx, func(tx pgx.Tx) error {
		for _, item := range plan {
			tag, execErr := tx.Exec(ctx, `
				UPDATE model_prices
				   SET provider = $2, updated_at = now()
				 WHERE model = $1
				   AND (provider IS NULL OR btrim(provider) = '')
				   AND NOT EXISTS (
				           SELECT 1 FROM model_prices q
				            WHERE q.model = $1 AND q.provider = $2
				       )`, item.Model, item.Provider)
			if execErr != nil {
				return execErr
			}
			applied += tag.RowsAffected()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return applied, nil
}

func toModelProviderRows(rows []map[string]any) []modelProviderRow {
	out := make([]modelProviderRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, modelProviderRow{
			Model:    stringOf(row["model"]),
			Provider: stringOf(row["provider"]),
		})
	}
	return out
}

func BackfillModelPriceProviders(store providerBackfillStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		if store == nil {
			ServiceUnavailable(w, "price store unavailable")
			return
		}

		dryRun, err := parseBackfillDryRun(r)
		if err != nil {
			BadRequest(w, "invalid request body (expected {\"dry_run\": true|false})")
			return
		}

		priceRows, catalog, err := store.LoadRows(r.Context())
		if err != nil {
			slog.Warn("model price backfill: load rows failed", "user", claims.UserID, "error", err)
			ServiceUnavailable(w, "backfill preview failed")
			return
		}
		plan := planProviderBackfill(priceRows, catalog)
		samples := plan
		if len(samples) > providerBackfillSampleLimit {
			samples = samples[:providerBackfillSampleLimit]
		}

		if dryRun {
			OK(w, map[string]any{
				"dry_run":     true,
				"will_update": len(plan),
				"samples":     samples,
				"applied":     0,
				"rule":        providerBackfillRule,
			})
			return
		}

		applied, err := store.ApplyAssignments(r.Context(), plan)
		if err != nil {
			slog.Warn("model price backfill: apply failed", "user", claims.UserID,
				"planned", len(plan), "error", err)
			ServiceUnavailable(w, "backfill failed (rolled back); nothing was written")
			return
		}
		slog.Info("model price backfill: applied", "applied", applied,
			"planned", len(plan), "user", claims.UserID)
		OK(w, map[string]any{
			"dry_run":     false,
			"will_update": len(plan),
			"applied":     applied,
			"samples":     samples,
			"rule":        providerBackfillRule,
		})
	}
}

const providerBackfillRule = "仅按 llm_models(name/id) 映射 provider；无目录行或有歧义时保持为空，不按名字猜厂商。"

func parseBackfillDryRun(r *http.Request) (bool, error) {
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<10))
	decoder.DisallowUnknownFields()
	var body struct {
		DryRun *bool `json:"dry_run"`
	}
	if err := decoder.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return true, nil
		}
		return false, err
	}
	if body.DryRun == nil {
		return true, nil
	}
	return *body.DryRun, nil
}
