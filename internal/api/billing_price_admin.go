package api

import (
	"log/slog"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	modelPriceNameMax     = 128
	modelPriceProviderMax = 50
)

type modelPriceUpsertBody struct {
	Model       string  `json:"model"`
	Provider    string  `json:"provider"`
	InputPer1K  float64 `json:"input_per_1k"`
	OutputPer1K float64 `json:"output_per_1k"`
	Currency    string  `json:"currency"`
}

func UpsertModelPrice(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	var body modelPriceUpsertBody
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request body")
		return
	}

	model := strings.TrimSpace(r.PathValue("model"))
	if model == "" {
		model = strings.TrimSpace(body.Model)
	}
	if model == "" {
		BadRequest(w, "model is required")
		return
	}
	if utf8.RuneCountInString(model) > modelPriceNameMax {
		BadRequest(w, "model name too long")
		return
	}

	input, output := body.InputPer1K, body.OutputPer1K
	if !isFiniteNonNegative(input) || !isFiniteNonNegative(output) {
		BadRequest(w, "input_per_1k / output_per_1k must be finite and >= 0")
		return
	}
	if input == 0 && output == 0 {
		BadRequest(w, "input_per_1k and output_per_1k cannot both be 0")
		return
	}

	currency := strings.ToUpper(strings.TrimSpace(body.Currency))
	if currency == "" {
		currency = "USD"
	}
	if currency != "USD" {
		BadRequest(w, "only USD is supported")
		return
	}

	provider := strings.TrimSpace(body.Provider)
	if provider == "" {
		provider = resolveProviderForModel(r.Context(), model)
	}
	if utf8.RuneCountInString(provider) > modelPriceProviderMax {
		provider = ""
	}

	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "price store unavailable")
		return
	}

	if _, err := db.GlobalDBManager.Exec(r.Context(), `
		INSERT INTO model_prices
		       (model, provider, input_per_1k, output_per_1k, currency,
		        sources, source_count, verified_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, 'manual', 1, now(), now())
		ON CONFLICT (model, provider) DO UPDATE
		   SET input_per_1k  = EXCLUDED.input_per_1k,
		       output_per_1k = EXCLUDED.output_per_1k,
		       currency      = EXCLUDED.currency,
		       sources       = EXCLUDED.sources,
		       source_count  = EXCLUDED.source_count,
		       verified_at   = now(),
		       updated_at    = now()`,
		model, provider, input, output, currency); err != nil {
		slog.Warn("model price: upsert failed", "model", model, "provider", provider, "error", err)
		ServiceUnavailable(w, "price write failed")
		return
	}

	clearPriceCache()

	slog.Info("model price: upserted", "model", model, "provider", provider,
		"input_per_1k", input, "output_per_1k", output, "by", claims.UserID)

	OK(w, map[string]any{
		"model":         model,
		"provider":      provider,
		"input_per_1k":  input,
		"output_per_1k": output,
		"currency":      currency,
		"effective":     "next_call",
		"note": "新调用的成本立即按此单价折算；历史行 cost_cents 不回填，" +
			"价格覆盖率立即生效。",
	})
}

func isFiniteNonNegative(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	return v >= 0
}
