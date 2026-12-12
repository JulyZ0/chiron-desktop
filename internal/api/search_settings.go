package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// web_search 的管理员配置：SearXNG 实例地址、语言、超时与私网放行。
//
// 约束：
//   - 只有管理员能读写（PermAdminRead/PermAdminWrite）；
//   - base_url 为空时回退 DuckDuckGo HTML；
//   - allow_private 默认 false，仅管理员显式开启时才允许内网实例。
const searchSettingsCategory = "web_search"

type searchSettings struct {
	BaseURL        string `json:"base_url"`
	Language       string `json:"language"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	AllowPrivate   bool   `json:"allow_private"`
}

func defaultSearchSettings() searchSettings {
	return searchSettings{Language: "auto", TimeoutSeconds: 10}
}

func (s searchSettings) provider() string {
	if strings.TrimSpace(s.BaseURL) != "" {
		return "searxng"
	}
	return "duckduckgo"
}

func (s searchSettings) toToolsConfig() tools.SearchConfig {
	timeout := time.Duration(s.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = tools.SearchTimeout
	}
	return tools.SearchConfig{
		BaseURL:      strings.TrimSpace(s.BaseURL),
		Language:     s.Language,
		Timeout:      timeout,
		AllowPrivate: s.AllowPrivate,
	}
}

// parseSearchSettingsRows 把 system_settings 的 key/value 行折成结构体。
// 抽成纯函数便于单测（不依赖 PG）。
func parseSearchSettingsRows(rows []map[string]any) searchSettings {
	cfg := defaultSearchSettings()
	for _, row := range rows {
		key := strings.TrimSpace(stringOf(row["key"]))
		raw := strings.TrimSpace(stringOf(row["raw"]))
		switch key {
		case "searxng_base_url":
			cfg.BaseURL = raw
		case "searxng_language":
			if raw != "" {
				cfg.Language = raw
			}
		case "searxng_timeout_seconds":
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				cfg.TimeoutSeconds = n
			}
		case "searxng_allow_private":
			cfg.AllowPrivate = raw == "true" || raw == "1"
		}
	}
	return cfg
}

func loadSearchSettings(ctx context.Context) searchSettings {
	if db.GlobalDBManager == nil {
		return defaultSearchSettings()
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT key, COALESCE(value #>> '{}', '') AS raw
		   FROM system_settings WHERE category = $1`, searchSettingsCategory)
	if err != nil {
		return defaultSearchSettings()
	}
	return parseSearchSettingsRows(rows)
}

// loadSearchRuntimeConfig 在每轮代理开始时把配置注入执行器。
func loadSearchRuntimeConfig(ctx context.Context) tools.SearchConfig {
	return loadSearchSettings(ctx).toToolsConfig()
}

func validateSearchSettings(cfg searchSettings) error {
	base := strings.TrimSpace(cfg.BaseURL)
	if base != "" {
		if reason := tools.ValidateAdminURL(base); reason != "" {
			return errors.New(reason)
		}
	}
	if !validSearchLanguage(cfg.Language) {
		return errors.New("invalid language（示例：auto / zh-CN / en）")
	}
	if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 60 {
		return errors.New("timeout_seconds must be between 1 and 60")
	}
	return nil
}

func validSearchLanguage(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "auto") {
		return true
	}
	if len(value) < 2 || len(value) > 16 {
		return false
	}
	for _, r := range value {
		if r == '-' || r == '_' {
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

type SearchSettingsHandler struct {
	store *settings.Store
}

func NewSearchSettingsHandler(store *settings.Store) *SearchSettingsHandler {
	return &SearchSettingsHandler{store: store}
}

func (h *SearchSettingsHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	adminRead := RequirePermission(auth.PermAdminRead)
	adminWrite := RequirePermission(auth.PermAdminWrite)
	mux.Handle("GET /v1/system/web-search", authMW(rlMW(adminRead(http.HandlerFunc(h.Get)))))
	mux.Handle("PUT /v1/system/web-search", authMW(rlMW(adminWrite(http.HandlerFunc(h.Put)))))
	mux.Handle("POST /v1/system/web-search/test", authMW(rlMW(adminWrite(http.HandlerFunc(h.Test)))))
}

func (h *SearchSettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	OK(w, searchSettingsBody(loadSearchSettings(r.Context())))
}

func (h *SearchSettingsHandler) Put(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, "settings_unavailable", nil, "settings store unavailable")
		return
	}
	var body struct {
		BaseURL        string `json:"base_url"`
		Language       string `json:"language"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		AllowPrivate   bool   `json:"allow_private"`
		Reason         string `json:"reason"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid body")
		return
	}
	cfg := searchSettings{
		BaseURL:        strings.TrimSpace(body.BaseURL),
		Language:       strings.TrimSpace(body.Language),
		TimeoutSeconds: body.TimeoutSeconds,
		AllowPrivate:   body.AllowPrivate,
	}
	if cfg.Language == "" {
		cfg.Language = "auto"
	}
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = 10
	}
	if err := validateSearchSettings(cfg); err != nil {
		BadRequest(w, err.Error())
		return
	}

	claims := auth.GetClaims(r.Context())
	userID := ""
	tenant := int16(DefaultTenantID)
	if claims != nil {
		userID = claims.UserID
		tenant = smTenantID(claims)
	}
	if err := h.store.SaveConfig(r.Context(), searchSettingsCategory, map[string]interface{}{
		"searxng_base_url":        cfg.BaseURL,
		"searxng_language":        cfg.Language,
		"searxng_timeout_seconds": cfg.TimeoutSeconds,
		"searxng_allow_private":   cfg.AllowPrivate,
	}, userID); err != nil {
		InternalError(w, "save web search settings failed")
		return
	}
	db.AuditLog(r.Context(), userID, tenant, "admin.web_search_update", "/v1/system/web-search",
		fmt.Sprintf("provider=%s base_url=%s language=%s timeout=%ds allow_private=%t reason=%s",
			cfg.provider(), cfg.BaseURL, cfg.Language, cfg.TimeoutSeconds, cfg.AllowPrivate,
			strings.TrimSpace(body.Reason)), "", nil)
	OK(w, searchSettingsBody(cfg))
}

func (h *SearchSettingsHandler) Test(w http.ResponseWriter, r *http.Request) {
	// body 可选：允许用表单里尚未保存的地址先测一次。
	var body struct {
		BaseURL        string `json:"base_url"`
		Language       string `json:"language"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		AllowPrivate   *bool  `json:"allow_private"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	}
	cfg := loadSearchSettings(r.Context())
	if value := strings.TrimSpace(body.BaseURL); value != "" {
		cfg.BaseURL = value
	}
	if value := strings.TrimSpace(body.Language); value != "" {
		cfg.Language = value
	}
	if body.TimeoutSeconds > 0 {
		cfg.TimeoutSeconds = body.TimeoutSeconds
	}
	if body.AllowPrivate != nil {
		cfg.AllowPrivate = *body.AllowPrivate
	}
	if cfg.BaseURL == "" {
		OK(w, map[string]interface{}{"ok": false, "error": "base_url 为空，当前使用 DuckDuckGo 回退"})
		return
	}
	if err := validateSearchSettings(cfg); err != nil {
		BadRequest(w, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	OK(w, map[string]interface{}{
		"provider": "searxng",
		"probe":    tools.ProbeSearXNG(ctx, cfg.toToolsConfig()),
	})
}

func searchSettingsBody(cfg searchSettings) map[string]interface{} {
	return map[string]interface{}{
		"base_url":        strings.TrimSpace(cfg.BaseURL),
		"language":        cfg.Language,
		"timeout_seconds": cfg.TimeoutSeconds,
		"allow_private":   cfg.AllowPrivate,
		"provider":        cfg.provider(),
		"configured":      strings.TrimSpace(cfg.BaseURL) != "",
		"ddg_fallback":    true,
	}
}
