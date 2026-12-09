package api

import (
	"context"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)


const priceCacheTTL = 5 * time.Minute

type priceEntry struct {
	inputPer1k  float64
	outputPer1k float64
	fetchedAt   time.Time
	found       bool
}

var (
	priceCacheMu sync.RWMutex
	priceCache   = map[string]priceEntry{}
)

func usageCostUSD(ctx context.Context, model string, input, output int) (float64, bool) {
	model = strings.TrimSpace(model)
	if model == "" || db.GlobalDBManager == nil {
		return 0, false
	}
	entry := lookupPrice(ctx, model)
	if !entry.found {
		return 0, false
	}
	usd := float64(input)/1000*entry.inputPer1k + float64(output)/1000*entry.outputPer1k
	if usd <= 0 {
		return 0, false
	}
	return usd, true
}

func usageCostCents(ctx context.Context, model string, input, output, cached int) *int {
	usd, ok := usageCostUSD(ctx, model, input, output)
	if !ok {
		return nil
	}
	return roundCents(usd, input > 0 || output > 0)
}

func roundCents(usd float64, hasUsage bool) *int {
	if usd <= 0 {
		return nil
	}
	cents := int(math.Round(usd * 100))
	if cents == 0 && hasUsage {
		cents = 1
	}
	return &cents
}

func aggregateCostCents(usdTotal float64, unknown, hasUsage bool) *int {
	if unknown || !hasUsage {
		return nil
	}
	return roundCents(usdTotal, hasUsage)
}

func clearPriceCache() {
	priceCacheMu.Lock()
	priceCache = map[string]priceEntry{}
	priceCacheMu.Unlock()
}

func lookupPrice(ctx context.Context, model string) priceEntry {
	now := time.Now()

	priceCacheMu.RLock()
	if cached, ok := priceCache[model]; ok && now.Sub(cached.fetchedAt) < priceCacheTTL {
		priceCacheMu.RUnlock()
		return cached
	}
	priceCacheMu.RUnlock()

	entry := fetchPrice(ctx, model)
	if entry.found || entry.fetchedAt.IsZero() {
		entry.fetchedAt = now
		priceCacheMu.Lock()
		priceCache[model] = entry
		priceCacheMu.Unlock()
	}
	return entry
}

func fetchPrice(ctx context.Context, model string) priceEntry {
	row, err := db.GlobalDBManager.FetchOne(ctx, `
		SELECT input_per_1k::float8  AS input_per_1k,
		       output_per_1k::float8 AS output_per_1k,
		       COALESCE(currency, 'USD') AS currency
		  FROM model_prices
		 WHERE lower(model) = lower($1)
		   AND (currency IS NULL OR upper(currency) = 'USD')
		 ORDER BY verified_at DESC NULLS LAST
		 LIMIT 1`, model)
	if err != nil {
		slog.Debug("usage pricing: price lookup failed", "model", model, "error", err)
		return priceEntry{}
	}
	if row != nil {
		return priceEntry{
			inputPer1k:  floatOf(row["input_per_1k"]),
			outputPer1k: floatOf(row["output_per_1k"]),
			found:       true,
		}
	}

	row, err = db.GlobalDBManager.FetchOne(ctx, `
		SELECT input_per_1k::float8  AS input_per_1k,
		       output_per_1k::float8 AS output_per_1k
		  FROM model_prices
		 WHERE lower($1) LIKE lower(model) || '%'
		   AND (currency IS NULL OR upper(currency) = 'USD')
		 ORDER BY length(model) DESC, verified_at DESC NULLS LAST
		 LIMIT 1`, model)
	if err != nil || row == nil {
		return priceEntry{}
	}
	return priceEntry{
		inputPer1k:  floatOf(row["input_per_1k"]),
		outputPer1k: floatOf(row["output_per_1k"]),
		found:       true,
	}
}

func floatOf(v interface{}) float64 {
	switch value := v.(type) {
	case float64:
		return value
	case float32:
		return float64(value)
	case int64:
		return float64(value)
	case int32:
		return float64(value)
	case int:
		return float64(value)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err == nil {
			return f
		}
	}
	return 0
}
