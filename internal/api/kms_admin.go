package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/kms"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

type kmsStatusResponse struct {
	Provider          string `json:"provider"`
	ActiveKeyID       string `json:"active_key_id"`
	EncryptionEnabled bool   `json:"encryption_enabled"`
	SettingsEncrypted int    `json:"settings_encrypted"`
	ProviderKeys      int    `json:"provider_keys"`
	Hint              string `json:"hint,omitempty"`
}

func (h *AdminHandler) KMSStatus(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		InternalError(w, "database unavailable")
		return
	}
	store := h.ensureSettingsStore()
	if store == nil {
		InternalError(w, "settings store unavailable")
		return
	}
	resp := kmsStatusResponse{
		EncryptionEnabled: store.EncryptEnabled(),
		Provider:          store.KMSProviderName(),
		ActiveKeyID:       store.KMSKeyID(),
	}
	if err := db.Pool.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM system_settings WHERE encrypted = true`).Scan(&resp.SettingsEncrypted); err != nil {
		slog.Warn("kms status: count settings failed", "error", err)
	}
	if err := db.Pool.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM llm_provider_keys`).Scan(&resp.ProviderKeys); err != nil {
		slog.Warn("kms status: count provider keys failed", "error", err)
	}
	if resp.ActiveKeyID == "" {
		resp.Hint = "KMS 未配置：请设置 APP_SECRET，或 KMS_KEK_KEYS + KMS_ACTIVE_KEY_ID"
	}
	OK(w, resp)
}

func (h *AdminHandler) RotateKMS(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		InternalError(w, "database unavailable")
		return
	}
	store := h.ensureSettingsStore()
	if store == nil {
		InternalError(w, "settings store unavailable")
		return
	}
	if store.KMSKeyID() == "" {
		BadRequest(w, "kms is not configured (set APP_SECRET or KMS_KEK_KEYS/KMS_ACTIVE_KEY_ID)")
		return
	}
	var body struct {
		DryRun bool `json:"dry_run"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	settingsRep, err := store.Rotate(ctx, body.DryRun)
	if err != nil {
		slog.Error("kms rotate: system_settings failed", "error", err)
		InternalError(w, "rotate system_settings failed")
		return
	}
	keyRep, providers, err := rotateProviderKeys(ctx, store, body.DryRun)
	if err != nil {
		slog.Error("kms rotate: llm_provider_keys failed", "error", err)
		InternalError(w, "rotate llm_provider_keys failed")
		return
	}

	resynced := 0
	if !body.DryRun && keyRep.Migrated+keyRep.Rewrapped > 0 {
		for provider := range providers {
			if err := syncProviderKeyset(ctx, provider); err != nil {
				slog.Warn("kms rotate: keyset resync failed", "provider", provider, "error", err)
				continue
			}
			resynced++
		}
	}

	OK(w, map[string]interface{}{
		"dry_run":          body.DryRun,
		"active_key_id":    store.KMSKeyID(),
		"system_settings":  settingsRep,
		"provider_keys":    keyRep,
		"keysets_resynced": resynced,
	})
}

func rotateProviderKeys(
	ctx context.Context,
	store *settings.Store,
	dryRun bool,
) (settings.RotateReport, map[string]struct{}, error) {
	var rep settings.RotateReport
	providers := map[string]struct{}{}
	rows, err := db.Pool.Query(ctx, `SELECT id, provider, encrypted_key FROM llm_provider_keys`)
	if err != nil {
		return rep, providers, err
	}
	defer rows.Close()

	type pending struct {
		id   string
		next string
	}
	var updates []pending
	for rows.Next() {
		var id, provider, cipher string
		if err := rows.Scan(&id, &provider, &cipher); err != nil {
			rep.Failed++
			continue
		}
		rep.Scanned++
		legacy := !strings.HasPrefix(cipher, "v1:") && !kms.IsSealed(cipher)
		next, changed, err := store.RewrapCipher(cipher)
		if err != nil {
			rep.Failed++
			slog.Warn("kms rotate: provider key rewrap failed", "provider", provider, "error", err)
			continue
		}
		if !changed {
			rep.Unchanged++
			continue
		}
		if legacy {
			rep.Migrated++
		} else {
			rep.Rewrapped++
		}
		providers[provider] = struct{}{}
		updates = append(updates, pending{id: id, next: next})
	}
	if err := rows.Err(); err != nil {
		return rep, providers, err
	}
	if dryRun || len(updates) == 0 {
		return rep, providers, nil
	}
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return rep, providers, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, u := range updates {
		if _, err := tx.Exec(ctx,
			`UPDATE llm_provider_keys SET encrypted_key = $2, updated_at = NOW() WHERE id = $1`,
			u.id, u.next); err != nil {
			return rep, providers, err
		}
	}
	return rep, providers, tx.Commit(ctx)
}
