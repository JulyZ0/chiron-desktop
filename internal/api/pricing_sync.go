package api

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/pricing"
	"github.com/jackc/pgx/v5"
)

// modelPriceSyncUpsertSQL 与 sync.py:_upsert 的语句逐列对应。
const modelPriceSyncUpsertSQL = `
INSERT INTO model_prices
    (model, provider, input_per_1k, output_per_1k, sources, source_count, verified_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, now(), now())
ON CONFLICT (model, provider) DO UPDATE SET
    input_per_1k = EXCLUDED.input_per_1k,
    output_per_1k = EXCLUDED.output_per_1k,
    sources = EXCLUDED.sources,
    source_count = EXCLUDED.source_count,
    verified_at = now(),
    updated_at = now()`

// priceSourceStatusUpsertSQL 与 sync.py:_write_source_status 的语句逐列对应。
const priceSourceStatusUpsertSQL = `
INSERT INTO price_source_status
    (source_key, parser, provider, url_host, status, rows, duration_ms, error, checked_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
ON CONFLICT (source_key) DO UPDATE SET
    parser = EXCLUDED.parser,
    provider = EXCLUDED.provider,
    url_host = EXCLUDED.url_host,
    status = EXCLUDED.status,
    rows = EXCLUDED.rows,
    duration_ms = EXCLUDED.duration_ms,
    error = EXCLUDED.error,
    checked_at = now()`

// priceSyncResponse 与 Python `/v1/system/price-sync` 的响应形状一致。
type priceSyncResponse struct {
	OK            bool     `json:"ok"`
	Reason        string   `json:"reason,omitempty"`
	Written       int      `json:"written"`
	Disagreements int      `json:"disagreements,omitempty"`
	Detail        []string `json:"detail,omitempty"`
}

// runModelPriceSync 是 `POST /v1/billing/prices/sync` 的本地实现。
//
// 抓取复用 `/v1/internal/market/fetch` 的 SSRF 防护（强制 https、逐跳校验、
// 双重体积上限），解析与交叉验证由 internal/pricing 完成。
func runModelPriceSync(ctx context.Context) priceSyncResponse {
	if !pricing.SyncEnabled() {
		return priceSyncResponse{Reason: "price sync disabled (MODEL_PRICE_SYNC=off)"}
	}

	fetch := func(ctx context.Context, rawURL string, maxBytes int) ([]byte, error) {
		body, _, code, detail := fetchMarketBody(ctx, rawURL, maxBytes)
		if code != "" {
			return nil, fmt.Errorf("%s: %s", code, detail)
		}
		return body, nil
	}

	written, disagreements, err := pricing.SyncOnce(ctx, fetch, writeModelPrices, writePriceSourceStatus)
	if err != nil {
		slog.Warn("model price sync failed", "error", err)
	}
	detail := disagreements
	if len(detail) > 5 {
		detail = detail[:5]
	}
	return priceSyncResponse{
		OK:            true,
		Written:       written,
		Disagreements: len(disagreements),
		Detail:        detail,
	}
}

func writeModelPrices(ctx context.Context, prices []pricing.ModelPrice, sources []string) (int, error) {
	if len(prices) == 0 || db.GlobalDBManager == nil {
		return 0, nil
	}
	if _, err := db.GlobalDBManager.GetPool(); err != nil {
		return 0, nil
	}
	sourceList := strings.Join(sources, ",")
	written := 0
	err := db.GlobalDBManager.WithTransaction(ctx, func(tx pgx.Tx) error {
		for _, price := range prices {
			if _, err := tx.Exec(ctx, modelPriceSyncUpsertSQL,
				price.Model, price.Provider, price.InputPer1K, price.OutputPer1K,
				sourceList, len(sources),
			); err != nil {
				return err
			}
			written++
		}
		return nil
	})
	return written, err
}

func writePriceSourceStatus(ctx context.Context, statuses []pricing.SourceStatus) error {
	if len(statuses) == 0 || db.GlobalDBManager == nil {
		return nil
	}
	if _, err := db.GlobalDBManager.GetPool(); err != nil {
		return nil
	}
	keys := make([]string, 0, len(statuses))
	for _, status := range statuses {
		keys = append(keys, status.SourceKey)
	}
	return db.GlobalDBManager.WithTransaction(ctx, func(tx pgx.Tx) error {
		for _, status := range statuses {
			if _, err := tx.Exec(ctx, priceSourceStatusUpsertSQL,
				status.SourceKey, status.Parser, status.Provider, status.URLHost,
				status.Status, status.Rows, status.DurationMS, status.Error,
			); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM price_source_status WHERE source_key <> ALL($1::text[])`, keys); err != nil {
			return err
		}
		return nil
	})
}
