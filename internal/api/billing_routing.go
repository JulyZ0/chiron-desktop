package api

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	routingDefaultDays    = 30
	routingMaxDays        = 90
	routingMaxItems       = 5
	routingMinSavingRatio = 0.95
)

type routingUsageRow struct {
	Model     string  `json:"model"`
	Provider  string  `json:"provider"`
	Calls     int64   `json:"calls"`
	Input     int64   `json:"input_tokens"`
	Output    int64   `json:"output_tokens"`
	CostCents float64 `json:"cost_cents"`
}

type routingSuggestion struct {
	Model                 string  `json:"model"`
	Provider              string  `json:"provider"`
	Calls                 int64   `json:"calls"`
	CostCents             float64 `json:"cost_cents"`
	SuggestedModel        string  `json:"suggested_model"`
	SuggestedProvider     string  `json:"suggested_provider"`
	CurrentInputPer1K     float64 `json:"current_input_per_1k"`
	CurrentOutputPer1K    float64 `json:"current_output_per_1k"`
	SuggestedInputPer1K   float64 `json:"suggested_input_per_1k"`
	SuggestedOutputPer1K  float64 `json:"suggested_output_per_1k"`
	EstimatedSavingsCents float64 `json:"estimated_savings_cents"`
	EstimatedSavingPct    float64 `json:"estimated_saving_pct"`
	Confidence            string  `json:"confidence"`
	Reason                string  `json:"reason"`
}

type routingSuggestionView struct {
	PeriodDays     int                 `json:"period_days"`
	TotalCostCents float64             `json:"total_cost_cents"`
	Suggestions    []routingSuggestion `json:"suggestions"`
	AutoSwitch     bool                `json:"auto_switch"`
}

func GetRoutingSuggestions(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	days := routingDefaultDays
	if raw := strings.TrimSpace(r.URL.Query().Get("range")); raw != "" {
		switch raw {
		case "7d":
			days = 7
		case "30d":
			days = 30
		case "90d":
			days = 90
		default:
			BadRequest(w, "invalid range (expected 7d|30d|90d)")
			return
		}
	}
	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "usage store unavailable")
		return
	}
	usages, err := fetchRoutingUsage(r.Context(), claims.UserID, int(smTenantID(claims)), days)
	if err != nil {
		InternalError(w, "routing suggestion query failed")
		return
	}
	prices, _, err := fetchModelPrices(r.Context(), "", 1000)
	if err != nil {
		ServiceUnavailable(w, "price query failed")
		return
	}
	OK(w, buildRoutingSuggestions(usages, prices, days))
}

func fetchRoutingUsage(ctx context.Context, userID string, tenantID int, days int) ([]routingUsageRow, error) {
	rows, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT model,
		       COALESCE(provider, '')                       AS provider,
		       count(*)                                     AS calls,
		       COALESCE(SUM(input_tokens), 0)::bigint       AS input_tokens,
		       COALESCE(SUM(output_tokens), 0)::bigint      AS output_tokens,
		       COALESCE(SUM(cost_cents), 0)::bigint         AS cost_cents
		  FROM usage_events
		 WHERE user_id=$1 AND tenant_id=$2
		   AND model IS NOT NULL AND model <> ''
		   AND created_at >= now() - ($3 * INTERVAL '1 day')
		 GROUP BY model, provider
		 ORDER BY cost_cents DESC, calls DESC
		 LIMIT 200`,
		userID, tenantID, days)
	if err != nil {
		return nil, err
	}
	out := make([]routingUsageRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, routingUsageRow{
			Model:     stringOf(row["model"]),
			Provider:  stringOf(row["provider"]),
			Calls:     asInt64(row["calls"]),
			Input:     asInt64(row["input_tokens"]),
			Output:    asInt64(row["output_tokens"]),
			CostCents: float64(asInt64(row["cost_cents"])),
		})
	}
	return out, nil
}

func buildRoutingSuggestions(usages []routingUsageRow, prices []billablePrice, days int) routingSuggestionView {
	view := routingSuggestionView{
		PeriodDays:  days,
		AutoSwitch:  false,
		Suggestions: []routingSuggestion{},
	}
	byModel := make(map[string]billablePrice, len(prices))
	for _, p := range prices {
		if p.Currency != "" && !strings.EqualFold(p.Currency, "USD") {
			continue
		}
		if p.InputPer1K <= 0 || p.OutputPer1K <= 0 {
			continue
		}
		byModel[strings.ToLower(p.Model)] = p
	}
	for _, u := range usages {
		view.TotalCostCents += u.CostCents
	}
	for _, u := range usages {
		current, ok := byModel[strings.ToLower(u.Model)]
		if !ok {
			continue
		}
		currentEstimated := estimatedCostCents(u.Input, u.Output, current)
		if currentEstimated <= 0 {
			continue
		}
		baseCost := u.CostCents
		if baseCost <= 0 {
			baseCost = currentEstimated
		}
		var best *billablePrice
		bestRatio := routingMinSavingRatio
		for i := range prices {
			cand := prices[i]
			if strings.EqualFold(cand.Model, u.Model) {
				continue
			}
			if cand.Currency != "" && !strings.EqualFold(cand.Currency, "USD") {
				continue
			}
			if cand.InputPer1K <= 0 || cand.OutputPer1K <= 0 {
				continue
			}
			candCost := estimatedCostCents(u.Input, u.Output, cand)
			if candCost <= 0 {
				continue
			}
			ratio := candCost / currentEstimated
			if ratio < bestRatio {
				bestRatio = ratio
				best = &prices[i]
			}
		}
		if best == nil {
			continue
		}
		savings := baseCost * (1 - bestRatio)
		if savings < 1 {
			continue
		}
		confidence := "medium"
		if strings.EqualFold(best.Provider, u.Provider) {
			confidence = "high"
		} else if best.Provider != "" && u.Provider != "" {
			confidence = "low"
		}
		view.Suggestions = append(view.Suggestions, routingSuggestion{
			Model: u.Model, Provider: u.Provider, Calls: u.Calls, CostCents: routingRound2(u.CostCents),
			SuggestedModel: best.Model, SuggestedProvider: best.Provider,
			CurrentInputPer1K: current.InputPer1K, CurrentOutputPer1K: current.OutputPer1K,
			SuggestedInputPer1K: best.InputPer1K, SuggestedOutputPer1K: best.OutputPer1K,
			EstimatedSavingsCents: routingRound2(savings),
			EstimatedSavingPct:    routingRound2((1 - bestRatio) * 100),
			Confidence:            confidence,
			Reason:                "cheaper_model",
		})
	}
	sort.SliceStable(view.Suggestions, func(i, j int) bool {
		return view.Suggestions[i].EstimatedSavingsCents > view.Suggestions[j].EstimatedSavingsCents
	})
	if len(view.Suggestions) > routingMaxItems {
		view.Suggestions = view.Suggestions[:routingMaxItems]
	}
	view.TotalCostCents = routingRound2(view.TotalCostCents)
	return view
}

func estimatedCostCents(input, output int64, p billablePrice) float64 {
	return (float64(input)/1000*p.InputPer1K + float64(output)/1000*p.OutputPer1K) * 100
}

func routingRound2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
