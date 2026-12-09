package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	usageBucketLimit  = 100
	usageDefaultRange = "30d"
)

var usageRangeDays = map[string]int{"7d": 7, "30d": 30, "90d": 90}

var usageGroupColumn = map[string]string{
	"model":   "COALESCE(NULLIF(model, ''), 'unknown')",
	"session": "COALESCE(NULLIF(session_id, ''), 'unknown')",
}

const usageWindowBody = `date_trunc('day', now() AT TIME ZONE 'UTC') - make_interval(days => $2::int - 1)`

const usageWindow = `created_at >= (` + usageWindowBody + `) AT TIME ZONE 'UTC'`

func usageWindowOn(alias string) string {
	return usageWindowAt(alias, 2)
}

func usageWindowAt(alias string, dayArg int) string {
	column := "created_at"
	if alias != "" {
		column = alias + ".created_at"
	}
	body := strings.Replace(usageWindowBody, "$2", "$"+strconv.Itoa(dayArg), 1)
	return column + ` >= (` + body + `) AT TIME ZONE 'UTC'`
}

const usageDayKey = `to_char(date_trunc('day', created_at AT TIME ZONE 'UTC'), 'YYYY-MM-DD')`

func GetUsage(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	groupBy := strings.TrimSpace(r.URL.Query().Get("groupBy"))
	if groupBy == "" {
		groupBy = "day"
	}
	if groupBy != "day" && usageGroupColumn[groupBy] == "" {
		BadRequest(w, "invalid groupBy (expected day|model|session)")
		return
	}
	rangeKey := strings.TrimSpace(r.URL.Query().Get("range"))
	if rangeKey == "" {
		rangeKey = usageDefaultRange
	}
	days, ok := usageRangeDays[rangeKey]
	if !ok {
		BadRequest(w, "invalid range (expected 7d|30d|90d)")
		return
	}

	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "usage store unavailable")
		return
	}

	ctx := r.Context()
	if groupBy == "day" {
		view, err := usageDaily(ctx, claims.UserID, days)
		if err != nil {
			slog.Warn("billing usage: daily aggregate failed", "user", claims.UserID, "error", err)
			InternalError(w, "usage query failed")
			return
		}
		attachZeroTokenBreakdown(ctx, view, claims.UserID, days)
		OK(w, view)
		return
	}

	view, err := usageBreakdown(ctx, claims.UserID, groupBy, days)
	if err != nil {
		slog.Warn("billing usage: breakdown failed", "user", claims.UserID, "group", groupBy, "error", err)
		InternalError(w, "usage query failed")
		return
	}
	attachZeroTokenBreakdown(ctx, view, claims.UserID, days)
	OK(w, view)
}

func attachZeroTokenBreakdown(ctx context.Context, view map[string]any, userID string, days int) {
	breakdown, err := usageZeroTokenBreakdown(ctx, userID, days)
	if err != nil {
		slog.Warn("billing usage: zero-token classification failed",
			"user", userID, "error", err)
		return
	}
	view["zero_token_breakdown"] = breakdown
}

func usageDaily(ctx context.Context, userID string, days int) (map[string]any, error) {
	rows, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT `+usageDayKey+`                    AS day,
		       count(*)                           AS event_count,
		       COALESCE(SUM(cost_cents), 0)::bigint       AS cost_cents,
		       COALESCE(SUM(input_tokens), 0)::bigint     AS input_tokens,
		       COALESCE(SUM(output_tokens), 0)::bigint    AS output_tokens,
		       COALESCE(SUM(cached_tokens), 0)::bigint    AS cached_tokens,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens = 0
		       )                                  AS zero_token_events,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens > 0
		             AND cost_cents IS NULL
		       )                                  AS unpriced_calls
		  FROM usage_events
		 WHERE user_id = $1 AND `+usageWindow+`
		 GROUP BY 1`, userID, days)
	if err != nil {
		return nil, err
	}

	daily := make([]usageDayRow, 0, len(rows))
	for _, row := range rows {
		daily = append(daily, usageDayRow{
			day:             stringOf(row["day"]),
			events:          intOf(row["event_count"]),
			costCents:       intOf(row["cost_cents"]),
			inputTokens:     intOf(row["input_tokens"]),
			outputTokens:    intOf(row["output_tokens"]),
			cachedTokens:    intOf(row["cached_tokens"]),
			zeroTokenEvents: intOf(row["zero_token_events"]),
			unpricedCalls:   intOf(row["unpriced_calls"]),
		})
	}

	view := buildDailyView(daily, days, time.Now().UTC())
	return view, nil
}

type usageDayRow struct {
	day             string
	events          int
	costCents       int
	inputTokens     int
	outputTokens    int
	cachedTokens    int
	zeroTokenEvents int
	unpricedCalls   int
}

func buildDailyView(rows []usageDayRow, days int, today time.Time) map[string]any {
	spent := make(map[string]int, len(rows))
	events := make(map[string]int, len(rows))
	byDay := make(map[string]usageDayRow, len(rows))
	for _, r := range rows {
		spent[r.day] = r.costCents
		events[r.day] = r.events
		byDay[r.day] = r
	}

	daily, totalSpent := buildDailySeries(spent, events, days, today)

	totalInput, totalOutput, totalCached, totalCalls, zeroToken, unpriced := 0, 0, 0, 0, 0, 0
	for _, point := range daily {
		day, _ := point["day"].(string)
		r := byDay[day]
		point["input_tokens"] = r.inputTokens
		point["output_tokens"] = r.outputTokens
		point["cached_tokens"] = r.cachedTokens
		point["zero_token_events"] = r.zeroTokenEvents
		point["unpriced_calls"] = r.unpricedCalls
		point["price_missing"] = r.unpricedCalls > 0
		totalInput += r.inputTokens
		totalOutput += r.outputTokens
		totalCached += r.cachedTokens
		totalCalls += r.events
		zeroToken += r.zeroTokenEvents
		unpriced += r.unpricedCalls
	}

	return map[string]any{
		"daily":                daily,
		"total_spent":          totalSpent,
		"period_days":          days,
		"total_input":          totalInput,
		"total_output":         totalOutput,
		"total_cached":         totalCached,
		"total_calls":          totalCalls,
		"zero_token_events":    zeroToken,
		"total_unpriced_calls": unpriced,
		"price_missing":        unpriced > 0,
		"count_basis":          "usage_rows",
	}
}

func buildDailySeries(spentByDay, eventsByDay map[string]int, days int, today time.Time) ([]map[string]any, int) {
	if days <= 0 {
		return []map[string]any{}, 0
	}
	daily := make([]map[string]any, 0, days)
	total := 0
	for i := days - 1; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Format("2006-01-02")
		spent := spentByDay[day]
		total += spent
		daily = append(daily, map[string]any{
			"day":           day,
			"tx_count":      eventsByDay[day],
			"credits_spent": spent,
			"credits_added": 0,
		})
	}
	return daily, total
}

func usageBreakdown(ctx context.Context, userID, groupBy string, days int) (map[string]any, error) {
	column := usageGroupColumn[groupBy]

	totals, err := db.GlobalDBManager.FetchOne(ctx, fmt.Sprintf(`
		SELECT count(DISTINCT %[1]s)                AS buckets,
		       count(*)                             AS event_count,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens = 0
		       )                                    AS zero_token_events,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens > 0
		             AND cost_cents IS NOT NULL
		       )                                    AS priced_calls,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens > 0
		             AND cost_cents IS NULL
		       )                                    AS unpriced_calls,
		       COALESCE(SUM(input_tokens), 0)::bigint  AS input_tokens,
		       COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
		       COALESCE(SUM(cached_tokens), 0)::bigint AS cached_tokens,
		       COALESCE(SUM(cost_cents), 0)::bigint    AS cost_cents
		  FROM usage_events
		 WHERE user_id = $1 AND `+usageWindow, column), userID, days)
	if err != nil {
		return nil, err
	}

	providerExpr := `''::text AS provider`
	if groupBy == "model" {
		providerExpr = `COALESCE(NULLIF(max(provider), ''), '')::text AS provider`
	}

	rows, err := db.GlobalDBManager.FetchAll(ctx, fmt.Sprintf(`
		SELECT %[1]s                               AS bucket,
		       count(*)                             AS event_count,
		       COALESCE(SUM(input_tokens), 0)::bigint  AS input_tokens,
		       COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
		       COALESCE(SUM(cached_tokens), 0)::bigint AS cached_tokens,
		       COALESCE(SUM(cost_cents), 0)::bigint    AS cost_cents,
		       %[2]s,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens > 0
		             AND cost_cents IS NOT NULL
		       )                                    AS priced_calls,
		       count(*) FILTER (
		           WHERE input_tokens + output_tokens + cached_tokens > 0
		             AND cost_cents IS NULL
		       )                                    AS unpriced_calls
		  FROM usage_events
		 WHERE user_id = $1 AND `+usageWindow+`
		 GROUP BY 1
		 ORDER BY cost_cents DESC, bucket ASC
		 LIMIT $3`, column, providerExpr), userID, days, usageBucketLimit)
	if err != nil {
		return nil, err
	}

	bucketRows := make([]usageBucketRow, 0, len(rows))
	for _, row := range rows {
		bucketRows = append(bucketRows, usageBucketRow{
			bucket:        stringOf(row["bucket"]),
			provider:      stringOf(row["provider"]),
			events:        intOf(row["event_count"]),
			inputTokens:   intOf(row["input_tokens"]),
			outputTokens:  intOf(row["output_tokens"]),
			cachedTokens:  intOf(row["cached_tokens"]),
			costCents:     intOf(row["cost_cents"]),
			pricedCalls:   intOf(row["priced_calls"]),
			unpricedCalls: intOf(row["unpriced_calls"]),
		})
	}
	breakdown := buildBreakdownRows(bucketRows)

	buckets := 0
	zeroToken := 0
	view := map[string]any{
		"group_by":    groupBy,
		"period_days": days,
		"breakdown":   breakdown,
		"limit":       usageBucketLimit,
		"daily":       []any{},
		"count_basis": "usage_rows",
	}
	if totals != nil {
		buckets = intOf(totals["buckets"])
		zeroToken = intOf(totals["zero_token_events"])
		priced := intOf(totals["priced_calls"])
		unpriced := intOf(totals["unpriced_calls"])
		view["total_input"] = intOf(totals["input_tokens"])
		view["total_output"] = intOf(totals["output_tokens"])
		view["total_cached"] = intOf(totals["cached_tokens"])
		view["total_cost"] = intOf(totals["cost_cents"])
		view["total_calls"] = intOf(totals["event_count"])
		view["total_priced_calls"] = priced
		view["total_unpriced_calls"] = unpriced
		view["price_missing"] = unpriced > 0
	}
	view["zero_token_events"] = zeroToken
	view["total_buckets"] = buckets
	view["truncated"] = buckets > len(breakdown)
	if groupBy == "model" {
		missing := enrichBreakdownProviders(ctx, breakdown)
		view["provider_missing_models"] = missing
		view["provider_missing"] = missing > 0
		missingModels := make([]string, 0, missing)
		for _, row := range breakdown {
			if stringOf(row["provider"]) == "" {
				missingModels = append(missingModels, stringOf(row["bucket"]))
			}
		}
		view["provider_missing_model_list"] = missingModels
		view["provider_backfill_url"] = providerBackfillPath
	} else {
		for _, row := range breakdown {
			delete(row, "provider")
			delete(row, "provider_missing")
		}
	}
	return view, nil
}

func enrichBreakdownProviders(ctx context.Context, rows []map[string]any) int {
	missing := 0
	for _, row := range rows {
		if _, ok := row["provider"]; !ok {
			row["provider"] = ""
		}
		provider := stringOf(row["provider"])
		if provider == "" {
			provider = resolveProviderForModel(ctx, stringOf(row["bucket"]))
			if provider != "" {
				row["provider"] = provider
			}
		}
		row["provider_missing"] = provider == ""
		if provider == "" {
			missing++
		}
	}
	return missing
}

type usageBucketRow struct {
	bucket        string
	provider      string
	events        int
	inputTokens   int
	outputTokens  int
	cachedTokens  int
	costCents     int
	pricedCalls   int
	unpricedCalls int
}

func buildBreakdownRows(rows []usageBucketRow) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"bucket":           r.bucket,
			"provider":         r.provider,
			"provider_missing": r.provider == "",
			"event_count":      r.events,
			"input_tokens":     r.inputTokens,
			"output_tokens":    r.outputTokens,
			"cached_tokens":    r.cachedTokens,
			"cost_cents":       r.costCents,
			"priced_calls":     r.pricedCalls,
			"unpriced_calls":   r.unpricedCalls,
			"price_missing":    r.unpricedCalls > 0,
		})
	}
	return out
}
