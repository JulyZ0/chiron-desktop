package api

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const knowledgeModelHintNoModel = "这台机器还没有可用模型，请先在 /models 配置（模型服务 → 添加服务商与模型）"

type knowledgeModelPayload struct {
	Available bool   `json:"available"`
	Provider  string `json:"provider"`
	ChatModel string `json:"chat_model"`
	BaseURL   string `json:"base_url"`
	APIKey    string `json:"api_key"`
	Reason    string `json:"reason,omitempty"`
}

type knowledgeModelRow struct {
	Provider string
	Model    string
}

type knowledgeModelCandidate struct {
	Provider    string
	Model       string
	BaseURL     string
	RequiresKey bool
	HasKey      bool
}

type knowledgeCatalogLookup struct {
	RequiresKey    map[string]bool
	DefaultBaseURL map[string]string
}

func buildKnowledgeModelCandidates(
	rows []knowledgeModelRow,
	baseURLOverrides map[string]string,
	keyCounts map[string]int,
	catalog knowledgeCatalogLookup,
	defaultModel string,
) []knowledgeModelCandidate {
	out := make([]knowledgeModelCandidate, 0, len(rows))
	for _, row := range rows {
		provider := strings.ToLower(strings.TrimSpace(row.Provider))
		model := strings.TrimSpace(row.Model)
		if provider == "" || model == "" {
			continue
		}
		baseURL := strings.TrimRight(strings.TrimSpace(baseURLOverrides[provider]), "/")
		if baseURL == "" {
			baseURL = strings.TrimRight(strings.TrimSpace(catalog.DefaultBaseURL[provider]), "/")
		}
		out = append(out, knowledgeModelCandidate{
			Provider:    provider,
			Model:       model,
			BaseURL:     baseURL,
			RequiresKey: catalog.RequiresKey[provider],
			HasKey:      keyCounts[provider] > 0,
		})
	}
	rank := func(c knowledgeModelCandidate) int {
		switch {
		case c.HasKey:
			return 0
		case !c.RequiresKey:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if defaultModel != "" {
			mi := out[i].Model == defaultModel
			mj := out[j].Model == defaultModel
			if mi != mj {
				return mi
			}
		}
		if ri, rj := rank(out[i]), rank(out[j]); ri != rj {
			return ri < rj
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}

func pickKnowledgeModel(cands []knowledgeModelCandidate) (knowledgeModelCandidate, bool, string) {
	var missingKey []string
	var missingBase []string
	for _, cand := range cands {
		if cand.BaseURL == "" {
			missingBase = append(missingBase, cand.Provider)
			continue
		}
		if cand.RequiresKey && !cand.HasKey {
			missingKey = append(missingKey, cand.Provider)
			continue
		}
		return cand, true, ""
	}
	if len(missingKey) > 0 {
		return knowledgeModelCandidate{}, false,
			knowledgeModelHintNoModel + "（已有模型但服务商缺 API key：" + strings.Join(uniqueStrings(missingKey), ", ") + "）"
	}
	if len(missingBase) > 0 {
		return knowledgeModelCandidate{}, false,
			knowledgeModelHintNoModel + "（服务商缺 base_url：" + strings.Join(uniqueStrings(missingBase), ", ") + "）"
	}
	return knowledgeModelCandidate{}, false, knowledgeModelHintNoModel
}

func uniqueStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func knowledgeCatalogLookupFromPresets(presets []llmProviderPreset) knowledgeCatalogLookup {
	lookup := knowledgeCatalogLookup{
		RequiresKey:    make(map[string]bool, len(presets)),
		DefaultBaseURL: make(map[string]string, len(presets)),
	}
	for _, p := range presets {
		lookup.RequiresKey[p.ID] = p.RequiresKey
		lookup.DefaultBaseURL[p.ID] = p.BaseURL
	}
	return lookup
}

func knowledgeModelRows(ctx context.Context) ([]knowledgeModelRow, error) {
	rows, err := db.Pool.Query(ctx,
		`SELECT COALESCE(provider, ''), COALESCE(name, '')
		   FROM llm_models
		  WHERE enabled = true
		  ORDER BY provider, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []knowledgeModelRow
	for rows.Next() {
		var r knowledgeModelRow
		if rows.Scan(&r.Provider, &r.Model) != nil {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func knowledgeActiveKeyCounts(ctx context.Context) map[string]int {
	out := map[string]int{}
	if db.Pool == nil {
		return out
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT provider, COUNT(*) FROM llm_provider_keys WHERE status = 'active' GROUP BY provider`)
	if err != nil {
		slog.Debug("knowledge model: key counts unavailable", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var provider string
		var n int
		if rows.Scan(&provider, &n) != nil {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(provider))] = n
	}
	return out
}

func knowledgeDefaultModel(ctx context.Context) string {
	if db.Pool == nil {
		return ""
	}
	var raw string
	err := db.Pool.QueryRow(ctx,
		`SELECT value::text FROM system_settings WHERE category = 'python' AND key = 'default_model'`).Scan(&raw)
	if err != nil {
		return ""
	}
	return llmSettingsString(raw)
}

func knowledgeProviderFirstKey(cfg *config.Config, provider string) string {
	if db.Pool == nil || provider == "" {
		return ""
	}
	var encrypted string
	err := db.Pool.QueryRow(context.Background(),
		`SELECT encrypted_key FROM llm_provider_keys
		  WHERE provider = $1 AND status = 'active'
		  ORDER BY created_at, key_hash
		  LIMIT 1`, provider).Scan(&encrypted)
	if err != nil {
		return ""
	}
	plain, err := llmEnc(cfg).DecryptString(encrypted)
	if err != nil {
		slog.Warn("knowledge model: provider key decrypt failed", "provider", provider, "error", err)
		return ""
	}
	return plain
}

func KnowledgeModel(cfg *config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db.Pool == nil {
			OK(w, knowledgeModelPayload{Reason: "数据库不可用，无法读取模型配置"})
			return
		}
		ctx := r.Context()
		rows, err := knowledgeModelRows(ctx)
		if err != nil {
			slog.Error("knowledge model: query llm_models failed", "error", err)
			OK(w, knowledgeModelPayload{Reason: knowledgeModelHintNoModel})
			return
		}
		cands := buildKnowledgeModelCandidates(
			rows,
			llmProviderBaseURLOverrides(ctx),
			knowledgeActiveKeyCounts(ctx),
			knowledgeCatalogLookupFromPresets(llmProviderCatalogPayload()),
			knowledgeDefaultModel(ctx),
		)
		chosen, ok, reason := pickKnowledgeModel(cands)
		if !ok {
			OK(w, knowledgeModelPayload{Reason: reason})
			return
		}
		apiKey := ""
		if chosen.RequiresKey {
			apiKey = knowledgeProviderFirstKey(cfg, chosen.Provider)
			if apiKey == "" {
				OK(w, knowledgeModelPayload{
					Reason: knowledgeModelHintNoModel + "（服务商 " + chosen.Provider + " 的 key 无法解密）",
				})
				return
			}
		}
		OK(w, knowledgeModelPayload{
			Available: true,
			Provider:  chosen.Provider,
			ChatModel: chosen.Model,
			BaseURL:   chosen.BaseURL,
			APIKey:    apiKey,
		})
	}
}
