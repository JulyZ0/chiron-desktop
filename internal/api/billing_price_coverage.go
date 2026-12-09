package api

import (
	"log/slog"
	"net/http"
	"sort"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const priceCoverageDays = 90

type coverageModelRow struct {
	model        string
	calls        int
	tokenCalls   int
	inputTokens  int
	outputTokens int
	lastSeen     string
}

type coverageView struct {
	Model        string `json:"model"`
	Calls        int    `json:"calls"`
	TokenCalls   int    `json:"token_calls"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	LastSeen     string `json:"last_seen"`
}

func GetPriceCoverage(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "usage store unavailable")
		return
	}

	sql := `
		SELECT COALESCE(NULLIF(model, ''), 'unknown')            AS model,
		       count(*)                                          AS calls,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens > 0
		       )                                                 AS token_calls,
		       COALESCE(SUM(input_tokens), 0)::bigint             AS input_tokens,
		       COALESCE(SUM(output_tokens), 0)::bigint            AS output_tokens,
		       to_char(max(created_at), 'YYYY-MM-DD')            AS last_seen
		  FROM usage_events
		 WHERE created_at >= now() - make_interval(days => $1::int)`
	args := []any{priceCoverageDays}
	if claims.TenantID > 0 {
		sql += ` AND tenant_id = $2`
		args = append(args, claims.TenantID)
	}
	sql += ` GROUP BY 1 ORDER BY calls DESC`

	rows, err := db.GlobalDBManager.FetchAll(r.Context(), sql, args...)
	if err != nil {
		slog.Warn("billing price coverage: usage aggregate failed", "error", err)
		ServiceUnavailable(w, "usage query failed")
		return
	}

	models := make([]coverageModelRow, 0, len(rows))
	for _, row := range rows {
		models = append(models, coverageModelRow{
			model:        stringOf(row["model"]),
			calls:        intOf(row["calls"]),
			tokenCalls:   intOf(row["token_calls"]),
			inputTokens:  intOf(row["input_tokens"]),
			outputTokens: intOf(row["output_tokens"]),
			lastSeen:     stringOf(row["last_seen"]),
		})
	}

	pricedCache := make(map[string]bool, len(models))
	for _, m := range models {
		entry := lookupPrice(r.Context(), m.model)
		if entry.fetchedAt.IsZero() {
			slog.Warn("billing price coverage: price lookup failed", "model", m.model)
			ServiceUnavailable(w, "price lookup failed")
			return
		}
		pricedCache[m.model] = entry.found
	}

	OK(w, buildPriceCoverage(models, func(model string) bool {
		return pricedCache[model]
	}, priceCoverageDays))
}

func buildPriceCoverage(
	rows []coverageModelRow,
	priced func(model string) bool,
	days int,
) map[string]any {
	total := 0
	pricedModels := 0
	unpriced := make([]coverageView, 0, 4)
	sorted := make([]coverageModelRow, len(rows))
	copy(sorted, rows)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].calls > sorted[j].calls
	})
	for _, row := range sorted {
		if row.tokenCalls <= 0 {
			continue
		}
		total++
		if priced(row.model) {
			pricedModels++
			continue
		}
		unpriced = append(unpriced, coverageView{
			Model:        row.model,
			Calls:        row.calls,
			TokenCalls:   row.tokenCalls,
			InputTokens:  row.inputTokens,
			OutputTokens: row.outputTokens,
			LastSeen:     row.lastSeen,
		})
	}

	coverage := 0.0
	if total > 0 {
		coverage = float64(pricedModels) / float64(total)
	}
	return map[string]any{
		"period_days":      days,
		"total_models":     total,
		"priced_models":    pricedModels,
		"unpriced_models":  len(unpriced),
		"coverage":         coverage,
		"unpriced":         unpriced,
		"prices_entry_url": "/billing/prices",
	}
}
