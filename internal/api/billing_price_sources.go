package api

import (
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	priceSourceStaleAfter    = 2 * time.Hour
	priceSourceErrorMaxChars = 200
)

type priceSourceRow struct {
	sourceKey  string
	parser     string
	provider   string
	urlHost    string
	status     string
	rows       int
	durationMS int
	error      string
	checkedAt  time.Time
}

type priceSourceView struct {
	Source     string `json:"source"`
	Parser     string `json:"parser"`
	Provider   string `json:"provider"`
	URLHost    string `json:"url_host"`
	Status     string `json:"status"`
	Rows       int    `json:"rows"`
	DurationMS int    `json:"duration_ms"`
	Error      string `json:"error"`
	CheckedAt  string `json:"checked_at"`
	AgeSeconds int64  `json:"age_seconds"`
	Stale      bool   `json:"stale"`
}

func GetPriceSources(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "price source status unavailable")
		return
	}

	rows, err := db.GlobalDBManager.FetchAll(r.Context(), `
		SELECT source_key,
		       COALESCE(parser, '')      AS parser,
		       COALESCE(provider, '')    AS provider,
		       COALESCE(url_host, '')    AS url_host,
		       COALESCE(status, '')      AS status,
		       COALESCE(rows, 0)         AS rows,
		       COALESCE(duration_ms, 0)  AS duration_ms,
		       COALESCE(error, '')       AS error,
		       checked_at
		  FROM price_source_status
		 ORDER BY source_key`)
	if err != nil {
		slog.Warn("billing price sources: query failed", "user", claims.UserID, "error", err)
		ServiceUnavailable(w, "price source status unavailable")
		return
	}

	parsed := make([]priceSourceRow, 0, len(rows))
	for _, row := range rows {
		parsed = append(parsed, priceSourceRow{
			sourceKey:  stringOf(row["source_key"]),
			parser:     stringOf(row["parser"]),
			provider:   stringOf(row["provider"]),
			urlHost:    stringOf(row["url_host"]),
			status:     stringOf(row["status"]),
			rows:       intOf(row["rows"]),
			durationMS: intOf(row["duration_ms"]),
			error:      stringOf(row["error"]),
			checkedAt:  timeOf(row["checked_at"]),
		})
	}

	OK(w, buildPriceSourceReport(parsed, time.Now()))
}

func timeOf(v interface{}) time.Time {
	switch value := v.(type) {
	case time.Time:
		return value
	case *time.Time:
		if value == nil {
			return time.Time{}
		}
		return *value
	case string:
		if parsed, err := time.Parse(time.RFC3339, value); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func buildPriceSourceReport(rows []priceSourceRow, now time.Time) map[string]any {
	sorted := make([]priceSourceRow, len(rows))
	copy(sorted, rows)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].sourceKey < sorted[j].sourceKey })

	views := make([]priceSourceView, 0, len(sorted))
	okCount, emptyCount, failedCount, rowsTotal := 0, 0, 0, 0
	var lastRun time.Time
	staleCount := 0
	for _, row := range sorted {
		stale := false
		var ageSeconds int64
		if !row.checkedAt.IsZero() {
			age := now.Sub(row.checkedAt)
			if age < 0 {
				age = 0
			}
			ageSeconds = int64(age / time.Second)
			stale = age > priceSourceStaleAfter
			if row.checkedAt.After(lastRun) {
				lastRun = row.checkedAt
			}
		} else {
			stale = true
		}
		if stale {
			staleCount++
		}

		switch row.status {
		case "ok":
			okCount++
		case "empty":
			emptyCount++
		case "failed":
			failedCount++
		default:
			failedCount++
		}
		rowsTotal += row.rows

		errText := row.error
		if len(errText) > priceSourceErrorMaxChars {
			errText = errText[:priceSourceErrorMaxChars]
		}
		views = append(views, priceSourceView{
			Source:     row.sourceKey,
			Parser:     row.parser,
			Provider:   row.provider,
			URLHost:    row.urlHost,
			Status:     row.status,
			Rows:       row.rows,
			DurationMS: row.durationMS,
			Error:      errText,
			CheckedAt:  row.checkedAt.UTC().Format(time.RFC3339),
			AgeSeconds: ageSeconds,
			Stale:      stale,
		})
	}

	lastRunText := ""
	if !lastRun.IsZero() {
		lastRunText = lastRun.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"sources": views,
		"summary": map[string]any{
			"total":       len(views),
			"ok":          okCount,
			"empty":       emptyCount,
			"failed":      failedCount,
			"stale":       len(views) > 0 && staleCount == len(views),
			"stale_count": staleCount,
			"rows_total":  rowsTotal,
			"last_run_at": lastRunText,
		},
		"unit": "rows per source",
	}
}
