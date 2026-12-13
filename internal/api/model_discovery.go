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
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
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

// decryptProviderKey 把库里的密钥材料还原成可发给上游的明文。
//
// 存量数据可能是 v1（APP_SECRET 派生）或 v2（KMS 信封）密文，也可能是历史
// 遗留的明文；没有密文前缀的按明文处理，与引擎 KeyRing.decodeKey 保持一致。
func decryptProviderKey(store *settings.Store, encrypted string) (string, error) {
	encrypted = strings.TrimSpace(encrypted)
	if encrypted == "" {
		return "", fmt.Errorf("empty provider key")
	}
	if !strings.HasPrefix(encrypted, gateway.CipherVersionV1) &&
		!strings.HasPrefix(encrypted, gateway.CipherVersionV2) {
		return encrypted, nil
	}
	if store == nil {
		return "", settings.ErrEncryptedKeyNotFound
	}
	return store.DecryptString(encrypted)
}

// activeProviderKeys 返回每个 provider 的一把可用明文 key。
//
// 权威数据在 PostgreSQL：Redis 的 llm:keys:<provider> 只是引擎的运行时镜像，
// 且镜像里存的是密文（见 syncProviderKeyset）。模型发现属于管理/配置路径，
// 这里直接读库并解密——既不依赖 Redis 是否可用，也不会把密文当成 Bearer token
// 发给上游（那会稳定拿到 401，看起来就像"发现不了任何模型"）。
func activeProviderKeys(ctx context.Context, appSecret string) []llmKeysetProvider {
	if db.Pool == nil {
		return nil
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT provider, encrypted_key FROM llm_provider_keys
		 WHERE status = 'active'
		 ORDER BY provider, created_at, key_hash`)
	if err != nil {
		slog.Warn("model discovery: list provider keys failed", "error", err)
		return nil
	}
	defer rows.Close()

	var store *settings.Store
	out := []llmKeysetProvider{}
	seen := map[string]bool{}
	for rows.Next() {
		var provider, encrypted string
		if rows.Scan(&provider, &encrypted) != nil {
			continue
		}
		provider = strings.ToLower(strings.TrimSpace(provider))
		// 每个 provider 一把 key 足够探测模型列表；前一把解不开时继续试下一把。
		if provider == "" || seen[provider] {
			continue
		}
		if store == nil {
			store = settings.New(db.Pool, appSecret)
		}
		plain, err := decryptProviderKey(store, encrypted)
		if err != nil {
			slog.Warn("model discovery: provider key decrypt failed", "provider", provider, "error", err)
			continue
		}
		seen[provider] = true
		out = append(out, llmKeysetProvider{Name: provider, Key: plain})
	}
	if err := rows.Err(); err != nil {
		slog.Warn("model discovery: read provider keys failed", "error", err)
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

// modelsAuthAttempt 是一次 /models 探测带的鉴权头。
//
// 绝大多数 OpenAI 兼容网关只认 Authorization: Bearer，但 OpenCode Zen/Go 这类
// 网关的 /models 只认 x-api-key：拿 Bearer 去问稳定回 401 "Invalid credential"，
// 两个头都带同样 401。表现就是"key 明明有效，却一个模型都发现不了"。
// 所以探测必须两种头各试一次，且**不能**同时带。
type modelsAuthAttempt struct {
	Header string
	Value  string
}

func modelsAuthAttempts(apiKey string) [2]modelsAuthAttempt {
	return [2]modelsAuthAttempt{
		{Header: "Authorization", Value: "Bearer " + apiKey},
		{Header: "x-api-key", Value: apiKey},
	}
}

func fetchProviderModels(ctx context.Context, base, apiKey string) ([]discoveredModel, error) {
	attempts := modelsAuthAttempts(apiKey)
	models, status, err := requestProviderModels(ctx, base, attempts[0])
	if err == nil {
		return models, nil
	}
	// 只有鉴权失败才值得换头重试：404/500 换头也没用，还多打一次上游。
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return nil, err
	}
	if models, _, altErr := requestProviderModels(ctx, base, attempts[1]); altErr == nil {
		return models, nil
	}
	// 两种头都失败时保留首个错误：它更贴近"这把 key 无效"。
	return nil, err
}

func requestProviderModels(ctx context.Context, base string, auth modelsAuthAttempt) ([]discoveredModel, int, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	lowerBase := strings.ToLower(base)
	if !strings.HasPrefix(lowerBase, "http://") && !strings.HasPrefix(lowerBase, "https://") {
		return nil, 0, fmt.Errorf("provider base URL must use http/https")
	}
	url := base + "/models"
	reqCtx, cancel := context.WithTimeout(ctx, modelFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set(auth.Header, auth.Value)
	req.Header.Set("Accept", "application/json")

	req.Header.Set("User-Agent", llmHTTPUserAgent)

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, resp.StatusCode, fmt.Errorf("models api %s: HTTP %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("models api decode: %w", err)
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
	return out, resp.StatusCode, nil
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

func ListModelsForUser(w http.ResponseWriter, r *http.Request, appSecret string) {
	ctx := r.Context()
	pool := db.ReadPool()
	if pool == nil {
		ServiceUnavailable(w, "database not available")
		return
	}

	for _, p := range activeProviderKeys(ctx, appSecret) {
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
