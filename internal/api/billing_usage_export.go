package api


import (
	"encoding/csv"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const usageExportDefaultDays = 90

const usageExportMaxDays = 365

var usageExportHeader = []string{
	"session_id", "day", "model", "provider",
	"calls", "input", "output", "cached",
	"cost", "currency", "price_missing",
}

type usageExportRow struct {
	sessionID    string
	day          string
	model        string
	provider     string
	calls        int
	inputTokens  int
	outputTokens int
	cachedTokens int
	costCents    int
	currency     string
	priceMissing bool
}

func ExportUsageCSV(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	days := usageExportDefaultDays
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > usageExportMaxDays {
			BadRequest(w, "invalid days (expected 1-365)")
			return
		}
		days = parsed
	}

	group := strings.TrimSpace(r.URL.Query().Get("group"))
	if group == "" {
		group = "session"
	}
	if group != "session" && group != "model" && group != "day" {
		BadRequest(w, "invalid group (expected session|model|day)")
		return
	}

	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "usage store unavailable")
		return
	}

	rows, err := usageExportRows(r, claims.UserID, group, days)
	if err != nil {
		slog.Warn("usage export: aggregate failed",
			"user", claims.UserID, "group", group, "days", days, "error", err)
		InternalError(w, "usage query failed")
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="`+usageExportFilename(group, days, time.Now().UTC())+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	if err := writeUsageCSV(w, rows); err != nil {
		slog.Warn("usage export: csv write failed", "user", claims.UserID, "error", err)
	}
}

func usageExportFilename(group string, days int, now time.Time) string {
	return "chiron-usage-" + group + "-" + strconv.Itoa(days) + "d-" + now.Format("20060102") + ".csv"
}

func writeUsageCSV(w io.Writer, rows []usageExportRow) error {
	writer := csv.NewWriter(w)
	if err := writer.Write(usageExportHeader); err != nil {
		return err
	}
	for _, row := range rows {
		currency := row.currency
		if currency == "" {
			currency = "USD"
		}
		record := []string{
			row.sessionID,
			row.day,
			row.model,
			row.provider,
			strconv.Itoa(row.calls),
			strconv.Itoa(row.inputTokens),
			strconv.Itoa(row.outputTokens),
			strconv.Itoa(row.cachedTokens),
			strconv.Itoa(row.costCents),
			currency,
			strconv.FormatBool(row.priceMissing),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func usageExportRows(r *http.Request, userID, group string, days int) ([]usageExportRow, error) {
	var dimension, groupBy string
	switch group {
	case "model":
		dimension = `''::text AS session_id,
		             ''::text AS day,
		             COALESCE(NULLIF(model, ''), 'unknown') AS model,
		             COALESCE(NULLIF(max(provider), ''), '')::text AS provider`
		groupBy = "3"
	case "day":
		dimension = `''::text AS session_id,
		             ` + usageDayKey + ` AS day,
		             ''::text AS model,
		             ''::text AS provider`
		groupBy = "2"
	default:
		dimension = `COALESCE(NULLIF(session_id, ''), 'unknown') AS session_id,
		             ''::text AS day,
		             ''::text AS model,
		             ''::text AS provider`
		groupBy = "1"
	}

	sql := `
		SELECT ` + dimension + `,
		       count(*)                                AS event_count,
		       COALESCE(SUM(input_tokens), 0)::bigint  AS input_tokens,
		       COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
		       COALESCE(SUM(cached_tokens), 0)::bigint AS cached_tokens,
		       COALESCE(SUM(cost_cents), 0)::bigint    AS cost_cents,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens > 0
		             AND cost_cents IS NULL
		       )                                       AS unpriced_calls
		  FROM usage_events
		 WHERE user_id = $1 AND ` + usageWindow + `
		 GROUP BY ` + groupBy + `
		 ORDER BY cost_cents DESC, ` + groupBy + ` ASC`

	rows, err := db.GlobalDBManager.FetchAll(r.Context(), sql, userID, days)
	if err != nil {
		return nil, err
	}

	out := make([]usageExportRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, usageExportRow{
			sessionID:    stringOf(row["session_id"]),
			day:          stringOf(row["day"]),
			model:        stringOf(row["model"]),
			provider:     stringOf(row["provider"]),
			calls:        intOf(row["event_count"]),
			inputTokens:  intOf(row["input_tokens"]),
			outputTokens: intOf(row["output_tokens"]),
			cachedTokens: intOf(row["cached_tokens"]),
			costCents:    intOf(row["cost_cents"]),
			currency:     "USD",
			priceMissing: intOf(row["unpriced_calls"]) > 0,
		})
	}
	return out, nil
}
