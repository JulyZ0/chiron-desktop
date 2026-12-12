package settings

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/kms"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	cipherVersion = "v1:"
	nonceSize     = 12
)

var (
	ErrEncryptedKeyNotFound = errors.New("settings encryption key unavailable (APP_SECRET not set)")
)

type Store struct {
	pool *pgxpool.Pool
	aead cipher.AEAD
	env  *kms.Envelope
}

func New(pool *pgxpool.Pool, appSecret string) *Store {
	s := &Store{pool: pool, aead: newAEAD(appSecret)}
	if provider, err := kms.FromEnv(appSecret); err == nil {
		s.env = kms.NewEnvelope(provider)
	} else if !errors.Is(err, kms.ErrKeyUnavailable) {
		slog.Warn("settings: KMS provider unavailable, falling back to v1 encryption", "error", err)
	}
	return s
}

func (s *Store) EncryptEnabled() bool { return s.env != nil || s.aead != nil }

func (s *Store) KMSKeyID() string { return s.env.ActiveKeyID() }

func (s *Store) KMSProviderName() string { return s.env.ProviderName() }

func nullableUser(userID string) interface{} {
	if userID == "" {
		return nil
	}
	return userID
}

func newAEAD(appSecret string) cipher.AEAD {
	if appSecret == "" {
		return nil
	}
	key := sha256.Sum256([]byte("chiron-settings:" + appSecret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil
	}
	return aead
}

func (s *Store) EncryptString(plain string) (string, error) {
	if s.env != nil {
		return s.env.Seal([]byte(plain))
	}
	return s.encryptV1(plain)
}

func (s *Store) encryptV1(plain string) (string, error) {
	if s.aead == nil {
		return "", ErrEncryptedKeyNotFound
	}
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := s.aead.Seal(nil, nonce, []byte(plain), nil)
	raw := append(nonce, sealed...)
	return cipherVersion + base64.StdEncoding.EncodeToString(raw), nil
}

func (s *Store) DecryptString(enc string) (string, error) {
	if strings.HasPrefix(enc, kms.VersionV2) {
		if s.env == nil {
			return "", ErrEncryptedKeyNotFound
		}
		plain, err := s.env.Open(enc)
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
	if s.aead == nil {
		return "", ErrEncryptedKeyNotFound
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(enc, cipherVersion))
	if err != nil {
		return "", err
	}
	if len(raw) < nonceSize {
		return "", errors.New("invalid ciphertext")
	}
	nonce, sealed := raw[:nonceSize], raw[nonceSize:]
	plain, err := s.aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

type RotateReport struct {
	Scanned   int `json:"scanned"`
	Rewrapped int `json:"rewrapped"`
	Migrated  int `json:"migrated"`
	Unchanged int `json:"unchanged"`
	Failed    int `json:"failed"`
}

func (s *Store) RewrapCipher(cipher string) (string, bool, error) {
	if s.env == nil {
		return "", false, ErrEncryptedKeyNotFound
	}
	if kms.KeyID(cipher) == s.env.ActiveKeyID() {
		return cipher, false, nil
	}
	if kms.KeyID(cipher) != "" {
		return s.env.Rewrap(cipher)
	}
	plain, err := s.DecryptString(cipher)
	if err != nil {
		return "", false, err
	}
	next, err := s.env.Seal([]byte(plain))
	if err != nil {
		return "", false, err
	}
	return next, true, nil
}

func (s *Store) Rotate(ctx context.Context, dryRun bool) (RotateReport, error) {
	var rep RotateReport
	if s.pool == nil {
		return rep, errors.New("database unavailable")
	}
	if s.env == nil {
		return rep, ErrEncryptedKeyNotFound
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, category, key, value::text FROM system_settings WHERE encrypted = true`)
	if err != nil {
		return rep, err
	}
	defer rows.Close()

	type pending struct {
		id   int
		next string
	}
	var updates []pending
	for rows.Next() {
		var id int
		var category, key, raw string
		if err := rows.Scan(&id, &category, &key, &raw); err != nil {
			rep.Failed++
			continue
		}
		rep.Scanned++
		cipher := strings.Trim(raw, `"`)
		if cipher == "" {
			rep.Failed++
			slog.Warn("settings rotate: empty ciphertext", "category", category, "key", key)
			continue
		}
		legacy := kms.KeyID(cipher) == ""
		next, changed, err := s.RewrapCipher(cipher)
		if err != nil {
			rep.Failed++
			slog.Warn("settings rotate failed", "category", category, "key", key, "error", err)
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
		updates = append(updates, pending{id: id, next: next})
	}
	if err := rows.Err(); err != nil {
		return rep, err
	}
	if dryRun || len(updates) == 0 {
		return rep, nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return rep, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, u := range updates {
		valueJSON, err := json.Marshal(u.next)
		if err != nil {
			return rep, err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE system_settings SET value = $2::jsonb, updated_at = NOW() WHERE id = $1`,
			u.id, string(valueJSON)); err != nil {
			return rep, fmt.Errorf("settings rotate update id=%d: %w", u.id, err)
		}
	}
	return rep, tx.Commit(ctx)
}

func IsSensitive(key string) bool {
	k := strings.ToLower(key)
	for _, needle := range []string{
		"password", "secret", "private_key", "api_key", "apikey",
		"access_key", "dsn", "token",
	} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

func (s *Store) SaveConfig(ctx context.Context, category string, config map[string]interface{}, userID string) error {
	if s.pool == nil {
		return errors.New("database unavailable")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for key, val := range config {
		if val == nil {
			if _, err := tx.Exec(ctx,
				`DELETE FROM system_settings WHERE category=$1 AND key=$2`,
				category, key); err != nil {
				return err
			}
			continue
		}
		valueJSON, err := json.Marshal(val)
		if err != nil {
			return err
		}
		encrypted := false
		value := string(valueJSON)
		if sensitive := IsSensitive(key); sensitive {
			if s.aead == nil {
				return ErrEncryptedKeyNotFound
			}
			enc, err := s.EncryptString(value)
			if err != nil {
				return err
			}
			encJSON, err := json.Marshal(enc)
			if err != nil {
				return err
			}
			value = string(encJSON)
			encrypted = true
		}
		if _, err := tx.Exec(ctx,
			`WITH updated AS (
			     UPDATE system_settings
			        SET value=$3::jsonb, encrypted=$4, updated_by=$5, updated_at=NOW()
			      WHERE category=$1 AND key=$2
			     RETURNING 1
			 )
			 INSERT INTO system_settings (category, key, value, encrypted, updated_by, updated_at)
			 SELECT $1, $2, $3::jsonb, $4, $5, NOW()
			  WHERE NOT EXISTS (SELECT 1 FROM updated)`,
			category, key, value, encrypted, nullableUser(userID)); err != nil {
			return fmt.Errorf("upsert setting %s/%s: %w", category, key, err)
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) LoadConfig(ctx context.Context, category string) (map[string]interface{}, error) {
	out := map[string]interface{}{}
	if s.pool == nil {
		return out, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT key, value, encrypted FROM system_settings WHERE category=$1`, category)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw json.RawMessage
		var encrypted bool
		if err := rows.Scan(&key, &raw, &encrypted); err != nil {
			continue
		}
		encoded := raw
		if encrypted {
			plain, err := s.DecryptString(strings.Trim(string(raw), `"`))
			if err != nil {
				slog.Warn("settings decrypt failed", "category", category, "key", key, "error", err)
				continue
			}
			encoded = json.RawMessage(plain)
		}
		var val interface{}
		if err := json.Unmarshal(encoded, &val); err != nil {
			val = strings.Trim(string(encoded), `"`)
		}
		out[key] = val
	}
	return out, nil
}
