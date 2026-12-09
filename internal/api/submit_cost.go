package api


import (
	"context"
	"log/slog"
	"strings"
	"time"
)

const costPriceLookupTimeout = 2 * time.Second

func applyCostDefaults(ctx context.Context, llmConfig map[string]interface{}, model string) {
	if llmConfig == nil {
		return
	}
	_, hasIn := llmConfig["cost_per_1k_input"]
	_, hasOut := llmConfig["cost_per_1k_output"]
	if hasIn && hasOut {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}

	lctx, cancel := context.WithTimeout(ctx, costPriceLookupTimeout)
	defer cancel()

	entry := lookupPrice(lctx, model)
	if !entry.found {
		slog.Debug("cost defaults: no price for model, cost axis stays inert", "model", model)
		return
	}
	if !hasIn {
		llmConfig["cost_per_1k_input"] = entry.inputPer1k
	}
	if !hasOut {
		llmConfig["cost_per_1k_output"] = entry.outputPer1k
	}
}
