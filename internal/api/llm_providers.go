package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/config/providers"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// category / kind 的合法取值现在由数据文件与 internal/config/providers 的校验共同约束
// （见该包的 allowedCategories / allowedKinds）。这里不再重复定义常量：
// 两份定义会漂移，而数据文件才是唯一事实。

type llmProviderPreset struct {
	ID             string   `json:"id"`
	Label          string   `json:"label"`
	Vendor         string   `json:"vendor"`
	Category       string   `json:"category"`
	Kind           string   `json:"kind"`
	BaseURL        string   `json:"base_url"`
	APIKeyEnv      string   `json:"api_key_env"`
	APIKeyPrefix   string   `json:"api_key_prefix"`
	ModelPrefixes  []string `json:"model_prefixes"`
	DocsURL        string   `json:"docs_url"`
	Cost           float64  `json:"cost"`
	Quality        float64  `json:"quality"`
	RequiresKey    bool     `json:"requires_key"`
	ModelDiscovery bool     `json:"model_discovery"`
}

// llmProviderCatalog 从数据文件加载（internal/config/providers/providers.toml）。
//
// 以前这里是约 380 行的 Go 字面量：新增或修改一个 provider 都要改代码并重新编译。
// provider 目录属于**产品数据**，搬进 TOML 后增删改只需编辑数据文件，
// 顺序也由文件里的出现顺序决定（UI 直接按此展示）。
var llmProviderCatalog = mustLoadProviderCatalog()

// mustLoadProviderCatalog 把数据文件的 provider 映射成本包的类型。
//
// 内嵌数据损坏属于构建事故：启动即 panic，比带着半个目录继续跑要好——
// 后者会让"模型列表忽然少一半"，且没有任何报错线索。
func mustLoadProviderCatalog() []llmProviderPreset {
	presets, err := providers.Load()
	if err != nil {
		panic("api: 加载 provider 目录失败（internal/config/providers/providers.toml）：" + err.Error())
	}
	catalog := make([]llmProviderPreset, 0, len(presets))
	for _, preset := range presets {
		catalog = append(catalog, llmProviderPreset{
			ID:             preset.ID,
			Label:          preset.Label,
			Vendor:         preset.Vendor,
			Category:       preset.Category,
			Kind:           preset.Kind,
			BaseURL:        preset.BaseURL,
			APIKeyEnv:      preset.APIKeyEnv,
			APIKeyPrefix:   preset.APIKeyPrefix,
			ModelPrefixes:  preset.ModelPrefixes,
			DocsURL:        preset.DocsURL,
			Cost:           preset.Cost,
			Quality:        preset.Quality,
			RequiresKey:    preset.RequiresKey,
			ModelDiscovery: preset.ModelDiscovery,
		})
	}
	return catalog
}

func llmProviderPresetByID(id string) (llmProviderPreset, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, p := range llmProviderCatalog {
		if p.ID == id {
			return p, true
		}
	}
	return llmProviderPreset{}, false
}

func llmProviderBaseURLKey(id string) string { return id + "_base_url" }

func llmProviderDefaultBaseURL(id string) string {
	if p, ok := llmProviderPresetByID(id); ok {
		return p.BaseURL
	}
	return ""
}

func llmProviderSupportsModelDiscovery(id string) bool {
	if p, ok := llmProviderPresetByID(id); ok {
		return p.ModelDiscovery
	}
	return true
}

func llmProviderCatalogPayload() []llmProviderPreset { return llmProviderCatalog }

func llmSettingsString(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return ""
	}
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		raw = s
	}
	return strings.TrimSpace(raw)
}

func llmProviderBaseURLOverrides(ctx context.Context) map[string]string {
	out := map[string]string{}
	if db.Pool == nil {
		return out
	}
	keys := make([]string, 0, len(llmProviderCatalog))
	for _, p := range llmProviderCatalog {
		keys = append(keys, llmProviderBaseURLKey(p.ID))
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT key, value::text FROM system_settings WHERE category = 'python' AND key = ANY($1)`, keys)
	if err != nil {
		slog.Debug("provider base url overrides load failed", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key, raw string
		if rows.Scan(&key, &raw) != nil {
			continue
		}
		if v := strings.TrimRight(llmSettingsString(raw), "/"); v != "" {
			out[strings.TrimSuffix(key, "_base_url")] = v
		}
	}
	return out
}

func llmProviderKeyCounts(ctx context.Context) map[string]int {
	out := map[string]int{}
	if db.Pool == nil {
		return out
	}
	rows, err := db.Pool.Query(ctx, `SELECT provider, COUNT(*) FROM llm_provider_keys GROUP BY provider`)
	if err != nil {
		slog.Debug("provider key counts load failed", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var provider string
		var n int
		if rows.Scan(&provider, &n) != nil {
			continue
		}
		out[provider] = n
	}
	return out
}

func llmProviderEffectiveBaseURL(id, override string) string {
	if v := strings.TrimRight(strings.TrimSpace(override), "/"); v != "" {
		return v
	}
	return strings.TrimRight(llmProviderDefaultBaseURL(id), "/")
}

func validProviderBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}

func validLLMProviderName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

type llmProviderView struct {
	llmProviderPreset
	Configured       bool   `json:"configured"`
	KeyCount         int    `json:"key_count"`
	BaseURLOverride  string `json:"base_url_override"`
	EffectiveBaseURL string `json:"effective_base_url"`
}

func (h *AdminHandler) ListLLMProviders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	overrides := llmProviderBaseURLOverrides(ctx)
	keyCounts := llmProviderKeyCounts(ctx)

	items := make([]llmProviderView, 0, len(llmProviderCatalog))
	for _, p := range llmProviderCatalog {
		override := overrides[p.ID]
		items = append(items, llmProviderView{
			llmProviderPreset: p,
			Configured:        keyCounts[p.ID] > 0,
			KeyCount:          keyCounts[p.ID],
			BaseURLOverride:   override,
			EffectiveBaseURL:  llmProviderEffectiveBaseURL(p.ID, override),
		})
	}
	OK(w, map[string]interface{}{"providers": items})
}

func (h *AdminHandler) SetLLMProviderConfig(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	preset, found := llmProviderPresetByID(id)
	if !found {
		NotFound(w, "unknown provider: "+id)
		return
	}
	var body struct {
		BaseURL string `json:"base_url"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	base := strings.TrimSpace(body.BaseURL)
	if base != "" && !validProviderBaseURL(base) {
		BadRequest(w, "invalid base_url: must be an http(s) URL with a host")
		return
	}
	store := h.ensureSettingsStore()
	if store == nil {
		InternalError(w, "settings store unavailable")
		return
	}
	var userID string
	if claims := auth.GetClaims(r.Context()); claims != nil {
		userID = claims.ID
	}
	var value interface{}
	if base != "" {
		value = strings.TrimRight(base, "/")
	}
	config := map[string]interface{}{llmProviderBaseURLKey(id): value}
	if err := store.SaveConfig(r.Context(), "python", config, userID); err != nil {
		slog.Error("save provider base url failed", "provider", id, "error", err)
		InternalError(w, "failed to save provider config")
		return
	}
	OK(w, map[string]interface{}{
		"status":             "saved",
		"provider":           id,
		"kind":               preset.Kind,
		"base_url_override":  strings.TrimRight(base, "/"),
		"effective_base_url": llmProviderEffectiveBaseURL(id, base),
	})
}
