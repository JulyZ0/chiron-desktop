package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	modelSyncFreshInterval = 5 * time.Minute
	modelFetchTimeout      = 6 * time.Second

	llmHTTPUserAgent = "chiron/1.0"
)

var (
	modelSyncMu   sync.Mutex
	modelSyncLast = map[string]time.Time{}
)

type llmKeysetProvider struct {
	Name string
	Key  string
}

func keysetActiveProviders(ctx context.Context) []llmKeysetProvider {
	if db.Redis == nil {
		return nil
	}
	out := []llmKeysetProvider{}
	prefix := db.RedisKey("llm:keys:")
	keys, err := db.Redis.ScanAll(ctx, prefix+"*", 100)
	if err != nil {
		slog.Debug("llm keyset scan failed", "error", err)
		return out
	}
	for _, k := range keys {
		provider := strings.TrimPrefix(k, prefix)
		if provider == "" || provider == "ver" {
			continue
		}
		pairs, err := db.HashAll(ctx, db.Redis, k)
		if err != nil {
			slog.Debug("llm keyset hash read failed", "provider", provider, "error", err)
			continue
		}
		for _, payload := range pairs {
			var item struct {
				K string `json:"k"`
				S string `json:"s"`
			}
			if json.Unmarshal([]byte(payload), &item) != nil || item.K == "" {
				continue
			}
			if item.S != "" && item.S != "active" {
				continue
			}
			out = append(out, llmKeysetProvider{Name: provider, Key: item.K})
			break
		}
	}
	return out
}

func providerModelsBaseURL(ctx context.Context, provider string) string {
	if db.Pool != nil {
		keys := []string{llmProviderBaseURLKey(provider)}
		if provider == "openai" {
			keys = append(keys, "llm_base_url")
		}
		for _, key := range keys {
			var valText string
			err := db.Pool.QueryRow(ctx,
				`SELECT value::text FROM system_settings WHERE category = 'python' AND key = $1`, key).
				Scan(&valText)
			if err == nil && valText != "" && valText != "null" {
				if v := strings.TrimRight(llmSettingsString(valText), "/"); v != "" {
					return v
				}
			}
		}
	}
	if !llmProviderSupportsModelDiscovery(provider) {
		return ""
	}
	return llmProviderDefaultBaseURL(provider)
}

type discoveredModel struct {
	ID     string
	Window int
}

var contextWindowFields = []string{
	"limit.context",
	"limit.input",
	"context_length",
	"top_provider.context_length",
	"max_input_tokens",
	"context_window",
	"max_context_length",
	"max_model_len",
	"input_token_limit",
}

func lookupField(raw map[string]json.RawMessage, path string) (json.RawMessage, bool) {
	head, tail, nested := strings.Cut(path, ".")
	payload, ok := raw[head]
	if !ok || !nested {
		return payload, ok
	}
	var child map[string]json.RawMessage
	if json.Unmarshal(payload, &child) != nil {
		return nil, false
	}
	return lookupField(child, tail)
}

func parseModelWindow(raw map[string]json.RawMessage) int {
	for _, field := range contextWindowFields {
		payload, ok := lookupField(raw, field)
		if !ok {
			continue
		}
		var n int
		if json.Unmarshal(payload, &n) == nil && n > 0 {
			return n
		}
		var s string
		if json.Unmarshal(payload, &s) == nil {
			if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && v > 0 {
				return v
			}
		}
	}
	return 0
}

func fetchProviderModels(ctx context.Context, base, apiKey string) ([]discoveredModel, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	lowerBase := strings.ToLower(base)
	if !strings.HasPrefix(lowerBase, "http://") && !strings.HasPrefix(lowerBase, "https://") {
		return nil, fmt.Errorf("provider base URL must use http/https")
	}
	url := base + "/models"
	reqCtx, cancel := context.WithTimeout(ctx, modelFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	req.Header.Set("User-Agent", llmHTTPUserAgent)

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("models api %s: HTTP %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("models api decode: %w", err)
	}
	out := make([]discoveredModel, 0, len(payload.Data))
	seen := make(map[string]bool, len(payload.Data))
	for _, m := range payload.Data {
		rawID, ok := m["id"]
		if !ok {
			continue
		}
		var id string
		if json.Unmarshal(rawID, &id) != nil {
			continue
		}
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, discoveredModel{ID: id, Window: parseModelWindow(m)})
	}
	return out, nil
}

type existingModel struct {
	ID     string
	Name   string
	Window int
}

type windowBackfill struct {
	ID     string
	Window int
}

type insertModel struct {
	ID     string
	Window int
}

type modelSyncPlan struct {
	Keep        []existingModel
	BackfillWin []windowBackfill
	Insert      []insertModel
	Delete      []string
}

func planModelSync(existing []existingModel, discovered []discoveredModel) modelSyncPlan {
	byName := make(map[string]existingModel, len(existing))
	for _, m := range existing {
		byName[m.Name] = m
	}
	seen := make(map[string]bool, len(discovered))
	var plan modelSyncPlan
	for _, d := range discovered {
		if d.ID == "" || seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		prev, ok := byName[d.ID]
		if !ok {
			window := d.Window
			if window <= 0 {
				window = inferContextWindow(d.ID)
			}
			plan.Insert = append(plan.Insert, insertModel{ID: d.ID, Window: window})
			continue
		}
		plan.Keep = append(plan.Keep, prev)
		switch {
		case d.Window > 0 && d.Window != prev.Window:
			plan.BackfillWin = append(plan.BackfillWin, windowBackfill{ID: prev.ID, Window: d.Window})
		case d.Window <= 0 && prev.Window <= 0:
			if w := inferContextWindow(d.ID); w > 0 {
				plan.BackfillWin = append(plan.BackfillWin, windowBackfill{ID: prev.ID, Window: w})
			}
		}
	}
	for _, m := range existing {
		if !seen[m.Name] {
			plan.Delete = append(plan.Delete, m.ID)
		}
	}
	return plan
}

func replaceProviderModels(ctx context.Context, provider string, models []discoveredModel) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existing []existingModel
	if rows, err := tx.Query(ctx,
		`SELECT id::text, name, COALESCE(context_window, 0) FROM llm_models WHERE provider = $1`,
		provider); err == nil {
		for rows.Next() {
			var m existingModel
			if rows.Scan(&m.ID, &m.Name, &m.Window) == nil {
				existing = append(existing, m)
			}
		}
		rows.Close()
	}

	plan := planModelSync(existing, models)

	for _, id := range plan.Delete {
		if _, err := tx.Exec(ctx, `DELETE FROM llm_models WHERE id = $1`, id); err != nil {
			return err
		}
	}
	for _, m := range plan.Insert {
		if _, err := tx.Exec(ctx,
			`INSERT INTO llm_models (id, provider, name, display_name, enabled, context_window, created_at, updated_at)
			 VALUES (gen_random_uuid()::text, $1, $2, $3, true, $4, NOW(), NOW())`,
			provider, m.ID, m.ID, m.Window); err != nil {
			return err
		}
	}
	for _, b := range plan.BackfillWin {
		if _, err := tx.Exec(ctx,
			`UPDATE llm_models SET context_window = $1, updated_at = NOW() WHERE id = $2`,
			b.Window, b.ID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

var reContextWindowSuffix = regexp.MustCompile(`[-_](\d+)(k|m)$`)

func inferContextWindow(modelID string) int {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if m := reContextWindowSuffix.FindStringSubmatch(id); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			if m[2] == "m" {
				return n * 1000000
			}
			return n * 1000
		}
	}
	switch {
	case strings.Contains(id, "claude"):
		return 200000
	case strings.Contains(id, "gemini"):
		return 1000000
	case strings.Contains(id, "gpt-5"), strings.Contains(id, "gpt-4.1"),
		strings.Contains(id, "o3"), strings.Contains(id, "o4"):
		return 1000000
	case strings.Contains(id, "gpt-4"), strings.Contains(id, "o1"):
		return 128000
	case strings.Contains(id, "grok"):
		return 131072
	case strings.Contains(id, "qwen"), strings.Contains(id, "qwq"), strings.Contains(id, "llama"),
		strings.Contains(id, "mistral"), strings.Contains(id, "mixtral"):
		return 131072
	case strings.Contains(id, "deepseek"), strings.Contains(id, "kimi"),
		strings.Contains(id, "glm"), strings.Contains(id, "minimax"),
		strings.Contains(id, "doubao"), strings.Contains(id, "ernie"):
		return 128000
	}
	return 0
}

func ListModelsForUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool := db.ReadPool()
	if pool == nil {
		ServiceUnavailable(w, "database not available")
		return
	}

	for _, p := range keysetActiveProviders(ctx) {
		if modelsRecentlySynced(p.Name) {
			continue
		}
		base := providerModelsBaseURL(ctx, p.Name)
		if base == "" {
			continue
		}
		models, err := fetchProviderModels(ctx, base, p.Key)
		if err != nil {
			slog.Warn("dynamic models fetch failed", "provider", p.Name, "error", err)
			continue
		}
		if len(models) == 0 {
			slog.Warn("dynamic models returned empty list", "provider", p.Name)
			continue
		}
		if err := replaceProviderModels(ctx, p.Name, models); err != nil {
			slog.Warn("dynamic models sync failed", "provider", p.Name, "error", err)
			continue
		}
		markModelsSynced(p.Name)
		reported := 0
		for _, m := range models {
			if m.Window > 0 {
				reported++
			}
		}
		slog.Info("dynamic models synced", "provider", p.Name, "count", len(models), "window_reported", reported)
	}

	rows, err := pool.Query(ctx,
		`SELECT provider, name, display_name, context_window FROM llm_models
		 WHERE enabled = true ORDER BY provider, name`)
	if err != nil {
		slog.Error("list models", "error", err)
		InternalError(w, "failed to list models")
		return
	}
	defer rows.Close()
	type model struct {
		Provider      string `json:"provider"`
		Name          string `json:"name"`
		DisplayName   string `json:"display_name"`
		ContextWindow int    `json:"context_window"`
	}
	out := []model{}
	for rows.Next() {
		var m model
		if rows.Scan(&m.Provider, &m.Name, &m.DisplayName, &m.ContextWindow) == nil {
			out = append(out, m)
		}
	}
	if set, restricted := effectiveModelSetForRequest(ctx, r); restricted {
		kept := make([]model, 0, len(out))
		for _, m := range out {
			if _, ok := set[m.Name]; ok {
				kept = append(kept, m)
			}
		}
		out = kept
	}
	OK(w, map[string]interface{}{"models": out})
}

func effectiveModelSetForRequest(ctx context.Context, r *http.Request) (map[string]struct{}, bool) {
	claims := auth.GetClaims(ctx)
	if claims == nil {
		return nil, false
	}
	tenant := claims.TenantID
	if tenant == 0 {
		tenant = parseTenantID(claims.UserID)
	}
	return EffectiveModelSet(ctx, tenant, claims.UserID)
}

func modelsRecentlySynced(provider string) bool {
	modelSyncMu.Lock()
	defer modelSyncMu.Unlock()
	t, ok := modelSyncLast[provider]
	return ok && time.Since(t) < modelSyncFreshInterval
}

func markModelsSynced(provider string) {
	modelSyncMu.Lock()
	modelSyncLast[provider] = time.Now()
	modelSyncMu.Unlock()
}
