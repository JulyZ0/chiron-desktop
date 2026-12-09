package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)


var (
	llmKeysHashPrefix     = db.RedisKey("llm:keys:")
	llmKeysVerKey         = db.RedisKey("llm:keys:ver")
	llmKeysChangedChannel = db.RedisKey("llm:keys:changed")
)

const (
	llmKeysStatuses       = "active rate_limited circuit_open"
	llmKeyPreviewMask     = "•••••"
	llmKeyPreviewHashSize = 8
)

func llmKeyPreview(keyHash string) string {
	if len(keyHash) < llmKeyPreviewHashSize {
		return llmKeyPreviewMask
	}
	return llmKeyPreviewMask + keyHash[:llmKeyPreviewHashSize]
}

func llmKeyListItem(provider, keyHash, status, remark string, weight int) map[string]interface{} {
	return map[string]interface{}{
		"id":          keyHash[:12],
		"provider":    provider,
		"key_preview": llmKeyPreview(keyHash),
		"status":      status,
		"remark":      remark,
		"weight":      weight,
	}
}

func llmKeyHash(provider, key string) string {
	d := sha256.Sum256([]byte(provider + ":" + key))
	return hex.EncodeToString(d[:])
}

func llmEnc(cfg *config.Config) *settings.Store {
	return settings.New(db.Pool, cfg.AppSecret)
}

func syncProviderKeyset(ctx context.Context, provider string) error {
	if db.Redis == nil {
		return nil
	}
	type row struct {
		encrypted string
		keyHash   string
		status    string
		weight    int
	}
	var rows []row
	if db.Pool != nil {
		rs, err := db.Pool.Query(ctx,
			`SELECT encrypted_key, key_hash, status, weight FROM llm_provider_keys WHERE provider = $1`,
			provider)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.encrypted, &r.keyHash, &r.status, &r.weight); err != nil {
				continue
			}
			rows = append(rows, r)
		}
		if err := rs.Err(); err != nil {
			return err
		}
	}

	fields := make([]interface{}, 0, 2*len(rows))
	for _, r := range rows {
		payload, _ := json.Marshal(map[string]interface{}{
			"k": r.encrypted,
			"s": r.status,
			"w": r.weight,
		})
		fields = append(fields, r.keyHash[:12], string(payload))
	}

	if _, err := llmReplaceKeyset(ctx, provider, fields); err != nil {
		slog.Warn("llm keyset replace failed", "provider", provider, "error", err)
	}
	_, _ = db.Redis.Incr(ctx, llmKeysVerKey).Result()
	_ = db.Redis.Publish(ctx, llmKeysChangedChannel, provider).Err()
	return nil
}

func llmProviderKeysTableMissing(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

func distinctLLMKeyProviders(ctx context.Context, pool *pgxpool.Pool) ([]string, error) {
	rs, err := pool.Query(ctx, `SELECT DISTINCT provider FROM llm_provider_keys ORDER BY provider`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var p string
		if err := rs.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rs.Err()
}

func HydrateProviderKeysets(ctx context.Context, cfg *config.Config) (int, error) {
	if db.Redis == nil || cfg == nil {
		return 0, nil
	}
	if db.Pool == nil {
		return 0, errors.New("llm keyset hydration: no PostgreSQL pool")
	}
	providers, err := distinctLLMKeyProviders(ctx, db.Pool)
	if err != nil {
		if llmProviderKeysTableMissing(err) {
			slog.Info("llm keyset hydration skipped: llm_provider_keys absent (not migrated yet)")
			return 0, nil
		}
		return 0, err
	}
	hydrated := hydrateKeysetsForProviders(ctx, cfg, providers)
	slog.Info("llm provider keysets hydrated from DB",
		"providers", hydrated, "providers_in_db", len(providers))
	return hydrated, nil
}

func hydrateKeysetsForProviders(ctx context.Context, _ *config.Config, providers []string) int {
	hydrated := 0
	for _, p := range providers {
		if err := syncProviderKeyset(ctx, p); err != nil {
			slog.Warn("llm keyset hydration failed for provider", "provider", p, "error", err)
			continue
		}
		hydrated++
	}
	return hydrated
}

func llmReplaceKeyset(ctx context.Context, provider string, fields []interface{}) (int64, error) {
	if db.Redis == nil {
		return 0, nil
	}
	const script = `
redis.call('DEL', KEYS[1])
for i = 1, #ARGV, 2 do
  redis.call('HSET', KEYS[1], ARGV[i], ARGV[i + 1])
end
return redis.call('HLEN', KEYS[1])`
	n, err := db.Redis.Eval(ctx, script, []string{llmKeysHashPrefix + provider}, fields...).Int64()
	if err != nil {
		return 0, err
	}
	return n, nil
}


func (h *AdminHandler) ListLLMKeys(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		InternalError(w, "database unavailable")
		return
	}
	rows, err := db.Pool.Query(r.Context(),
		`SELECT id, provider, key_hash, status, COALESCE(remark, ''), weight FROM llm_provider_keys
		 ORDER BY provider, created_at`)
	if err != nil {
		slog.Error("list llm keys", "error", err)
		InternalError(w, "failed to list api keys")
		return
	}
	defer rows.Close()

	keys := make([]map[string]interface{}, 0)
	stats := map[string]interface{}{
		"total": 0, "active": 0, "rate_limited": 0, "circuit_open": 0, "providers": map[string]interface{}{},
	}
	for rows.Next() {
		var id, provider, keyHash, status, remark string
		var weight int
		if err := rows.Scan(&id, &provider, &keyHash, &status, &remark, &weight); err != nil {
			continue
		}
		keys = append(keys, llmKeyListItem(provider, keyHash, status, remark, weight))
		stats["total"] = stats["total"].(int) + 1
		stats[status] = stats[status].(int) + 1
	}
	OK(w, map[string]interface{}{"keys": keys, "stats": stats})
}

func (h *AdminHandler) AddLLMKey(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		InternalError(w, "database unavailable")
		return
	}
	var body struct {
		Provider string `json:"provider"`
		Key      string `json:"key"`
		Remark   string `json:"remark"`
		BaseURL string `json:"base_url"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.Provider = strings.ToLower(strings.TrimSpace(body.Provider))
	body.Key = strings.TrimSpace(body.Key)
	body.BaseURL = strings.TrimSpace(body.BaseURL)
	if body.Provider == "" || body.Key == "" {
		BadRequest(w, "provider and key are required")
		return
	}
	if !validLLMProviderName(body.Provider) {
		BadRequest(w, "invalid provider: only a-z 0-9 . _ - are allowed (max 64 chars)")
		return
	}
	if body.BaseURL != "" && !validProviderBaseURL(body.BaseURL) {
		BadRequest(w, "invalid base_url: must be an http(s) URL with a host")
		return
	}

	enc := llmEnc(h.cfg)
	cipher, err := enc.EncryptString(body.Key)
	if err != nil {
		slog.Error("llm key encrypt failed", "error", err)
		InternalError(w, "encryption unavailable (check APP_SECRET)")
		return
	}
	keyHash := llmKeyHash(body.Provider, body.Key)

	var exists int
	if err := db.Pool.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM llm_provider_keys WHERE key_hash = $1`, keyHash).Scan(&exists); err == nil && exists > 0 {
		BadRequest(w, "api key already exists for this provider")
		return
	}

	if _, err := db.Pool.Exec(r.Context(),
		`INSERT INTO llm_provider_keys (id, provider, encrypted_key, key_hash, status, remark, created_at, updated_at)
		 VALUES (gen_random_uuid()::text, $1, $2, $3, 'active', $4, NOW(), NOW())`,
		body.Provider, cipher, keyHash, nullIfEmpty(body.Remark)); err != nil {
		slog.Error("insert llm key", "error", err)
		InternalError(w, "failed to add api key")
		return
	}
	if err := syncProviderKeyset(r.Context(), body.Provider); err != nil {
		slog.Warn("sync keyset after add", "provider", body.Provider, "error", err)
	}
	if body.BaseURL != "" {
		if store := h.ensureSettingsStore(); store != nil {
			userID := ""
			if claims := auth.GetClaims(r.Context()); claims != nil {
				userID = claims.ID
			}
			if err := store.SaveConfig(r.Context(), "python",
				map[string]interface{}{llmProviderBaseURLKey(body.Provider): strings.TrimRight(body.BaseURL, "/")},
				userID); err != nil {
				slog.Warn("save provider base url failed", "provider", body.Provider, "error", err)
			}
		} else {
			slog.Warn("settings store unavailable, provider base url not saved", "provider", body.Provider)
		}
	}
	OK(w, map[string]string{"status": "added", "provider": body.Provider})
}

func (h *AdminHandler) UpdateLLMKeyStatus(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		InternalError(w, "database unavailable")
		return
	}
	digest := strings.ToLower(r.PathValue("id"))
	if len(digest) != 12 {
		NotFound(w, "api key not found")
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if !strings.Contains(llmKeysStatuses, body.Status) {
		BadRequest(w, "invalid status: "+body.Status)
		return
	}
	tag, err := db.Pool.Exec(r.Context(),
		`UPDATE llm_provider_keys SET status = $1, updated_at = NOW() WHERE left(key_hash, 12) = $2`,
		body.Status, digest)
	if err != nil {
		slog.Error("update llm key status", "error", err)
		InternalError(w, "failed to update api key")
		return
	}
	if tag.RowsAffected() == 0 {
		NotFound(w, "api key not found")
		return
	}
	var provider string
	_ = db.Pool.QueryRow(r.Context(),
		`SELECT provider FROM llm_provider_keys WHERE left(key_hash, 12) = $1`, digest).Scan(&provider)
	if provider != "" {
		_ = syncProviderKeyset(r.Context(), provider)
	}
	OK(w, map[string]interface{}{"status": "updated", "id": digest, "key_status": body.Status})
}

func (h *AdminHandler) UpdateLLMKeyWeight(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		InternalError(w, "database unavailable")
		return
	}
	digest := strings.ToLower(r.PathValue("id"))
	if len(digest) != 12 {
		NotFound(w, "api key not found")
		return
	}
	var body struct {
		Weight *int `json:"weight"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Weight == nil || *body.Weight < 0 || *body.Weight > 100 {
		BadRequest(w, "invalid weight: 0..100（0 = 不参与选择）")
		return
	}
	tag, err := db.Pool.Exec(r.Context(),
		`UPDATE llm_provider_keys SET weight = $1, updated_at = NOW() WHERE left(key_hash, 12) = $2`,
		*body.Weight, digest)
	if err != nil {
		slog.Error("update llm key weight", "error", err)
		InternalError(w, "failed to update api key weight")
		return
	}
	if tag.RowsAffected() == 0 {
		NotFound(w, "api key not found")
		return
	}
	var provider string
	_ = db.Pool.QueryRow(r.Context(),
		`SELECT provider FROM llm_provider_keys WHERE left(key_hash, 12) = $1`, digest).Scan(&provider)
	if provider != "" {
		_ = syncProviderKeyset(r.Context(), provider)
	}
	OK(w, map[string]interface{}{"status": "updated", "id": digest, "weight": *body.Weight})
}

func (h *AdminHandler) DeleteLLMKey(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		InternalError(w, "database unavailable")
		return
	}
	digest := strings.ToLower(r.PathValue("id"))
	if len(digest) != 12 {
		NotFound(w, "api key not found")
		return
	}
	var provider string
	_ = db.Pool.QueryRow(r.Context(),
		`SELECT provider FROM llm_provider_keys WHERE left(key_hash, 12) = $1`, digest).Scan(&provider)
	tag, err := db.Pool.Exec(r.Context(),
		`DELETE FROM llm_provider_keys WHERE left(key_hash, 12) = $1`, digest)
	if err != nil {
		slog.Error("delete llm key", "error", err)
		InternalError(w, "failed to delete api key")
		return
	}
	if tag.RowsAffected() == 0 {
		NotFound(w, "api key not found")
		return
	}
	if provider != "" {
		_ = syncProviderKeyset(r.Context(), provider)
	}
	OK(w, map[string]interface{}{"status": "deleted", "id": digest})
}

func nullIfEmpty(s string) interface{} {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
