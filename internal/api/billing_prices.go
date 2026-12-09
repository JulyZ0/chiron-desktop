package api

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	priceListDefaultLimit = 200
	priceListMaxLimit     = 1000
)

type billablePrice struct {
	Model       string   `json:"model"`
	Provider    string   `json:"provider"`
	InputPer1K  float64  `json:"input_per_1k"`
	OutputPer1K float64  `json:"output_per_1k"`
	Currency    string   `json:"currency"`
	Sources     []string `json:"sources"`
	SourceCount int      `json:"source_count"`
	VerifiedAt  string   `json:"verified_at"`
	UpdatedAt   string   `json:"updated_at"`
}

func ListModelPrices(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	limit := priceListDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			BadRequest(w, "invalid limit")
			return
		}
		limit = min(parsed, priceListMaxLimit)
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))

	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "price store unavailable")
		return
	}

	rows, total, err := fetchModelPrices(r.Context(), query, limit)
	if err != nil {
		slog.Warn("billing prices: list failed", "user", claims.UserID, "error", err)
		ServiceUnavailable(w, "price query failed")
		return
	}

	OK(w, map[string]any{
		"prices": rows,
		"total":  total,
		"limit":  limit,
		"query":  query,
		"unit":   "USD/1k tokens",
	})
}

func fetchModelPrices(ctx context.Context, query string, limit int) ([]billablePrice, int, error) {
	pattern := "%" + strings.ReplaceAll(strings.ReplaceAll(query, `\`, `\\`), "%", `\%`) + "%"
	where := `WHERE (currency IS NULL OR upper(currency) = 'USD')`
	args := []any{}
	if query != "" {
		where += ` AND model ILIKE $1 ESCAPE '\'`
		args = append(args, pattern)
	}

	var total int
	countSQL := `SELECT count(*) AS n FROM model_prices ` + where
	countRow, err := db.GlobalDBManager.FetchOne(ctx, countSQL, args...)
	if err != nil {
		return nil, 0, err
	}
	if countRow != nil {
		total = intOf(countRow["n"])
	}

	listSQL := `
		SELECT model,
		       COALESCE(provider, '')                                AS provider,
		       COALESCE(input_per_1k, 0)::float8                     AS input_per_1k,
		       COALESCE(output_per_1k, 0)::float8                    AS output_per_1k,
		       COALESCE(currency, 'USD')                             AS currency,
		       COALESCE(sources, '')                                 AS sources,
		       COALESCE(source_count, 0)                             AS source_count,
		       to_char(verified_at, 'YYYY-MM-DD')                    AS verified_at,
		       to_char(updated_at, 'YYYY-MM-DD')                     AS updated_at
		  FROM model_prices ` + where + `
		 ORDER BY provider ASC, model ASC
		 LIMIT $` + strconv.Itoa(len(args)+1)
	args = append(args, limit)

	rows, err := db.GlobalDBManager.FetchAll(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, err
	}

	out := make([]billablePrice, 0, len(rows))
	for _, row := range rows {
		out = append(out, billablePrice{
			Model:       stringOf(row["model"]),
			Provider:    stringOf(row["provider"]),
			InputPer1K:  floatOf(row["input_per_1k"]),
			OutputPer1K: floatOf(row["output_per_1k"]),
			Currency:    stringOf(row["currency"]),
			Sources:     splitSources(stringOf(row["sources"])),
			SourceCount: intOf(row["source_count"]),
			VerifiedAt:  stringOf(row["verified_at"]),
			UpdatedAt:   stringOf(row["updated_at"]),
		})
	}
	return out, total, nil
}

func splitSources(raw string) []string {
	out := make([]string, 0, 3)
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
