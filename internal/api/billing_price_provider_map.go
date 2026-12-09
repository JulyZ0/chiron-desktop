package api


import (
	"sort"
	"strings"
)

type modelProviderRow struct {
	Model    string
	Provider string
}

func collapseProviderMap(candidates []modelProviderRow) map[string]string {
	sets := make(map[string]map[string]bool, len(candidates))
	for _, item := range candidates {
		model := strings.TrimSpace(item.Model)
		provider := strings.TrimSpace(item.Provider)
		if model == "" || provider == "" {
			continue
		}
		if sets[model] == nil {
			sets[model] = make(map[string]bool, 1)
		}
		sets[model][provider] = true
	}
	out := make(map[string]string, len(sets))
	for model, providers := range sets {
		if len(providers) != 1 {
			continue
		}
		for provider := range providers {
			out[model] = provider
		}
	}
	return out
}

type providerBackfillSample struct {
	Model    string `json:"model"`
	Provider string `json:"provider"`
}

func planProviderBackfill(priceRows, catalog []modelProviderRow) []providerBackfillSample {
	mapping := collapseProviderMap(catalog)

	occupied := make(map[string]bool, len(priceRows))
	pending := make([]modelProviderRow, 0, len(priceRows))
	for _, row := range priceRows {
		model := strings.TrimSpace(row.Model)
		if model == "" {
			continue
		}
		provider := strings.TrimSpace(row.Provider)
		occupied[model+"\x00"+provider] = true
		if provider == "" {
			pending = append(pending, modelProviderRow{Model: model})
		}
	}

	plan := make([]providerBackfillSample, 0, len(pending))
	seen := make(map[string]bool, len(pending))
	for _, row := range pending {
		target, ok := mapping[row.Model]
		if !ok {
			continue
		}
		if occupied[row.Model+"\x00"+target] {
			continue
		}
		if seen[row.Model] {
			continue
		}
		seen[row.Model] = true
		plan = append(plan, providerBackfillSample{Model: row.Model, Provider: target})
	}
	sort.SliceStable(plan, func(i, j int) bool { return plan[i].Model < plan[j].Model })
	return plan
}
