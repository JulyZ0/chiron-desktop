package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)


const (
	apiKeyPrefix = "sk-"

	apiKeyEntropyBytes = 32

	apiKeyNameMaxLen = 128

	apiKeyMaxActivePerUser = 50
)


const apiKeysListQuery = `SELECT id, name, created_at, last_used_at, expires_at, COALESCE(revoked, false)
		   FROM api_keys
		  WHERE user_id = $1
		  ORDER BY created_at DESC NULLS LAST, id DESC`

const apiKeyCountActiveQuery = `SELECT COUNT(*) FROM api_keys
		  WHERE user_id = $1 AND COALESCE(revoked, false) = false`

const apiKeyInsertQuery = `INSERT INTO api_keys (id, user_id, name, key_hash, created_at, revoked)
		 VALUES ($1, $2, $3, $4, now(), false)
		 RETURNING created_at`

const apiKeyRevokeQuery = `UPDATE api_keys SET revoked = true
		  WHERE id = $1 AND user_id = $2 AND COALESCE(revoked, false) = false`

const apiKeyAuthQuery = `SELECT ak.id, u.id, u.role, COALESCE(u.tenant_id::text, '') AS tenant_id,
					   COALESCE(EXTRACT(EPOCH FROM (ak.created_at AT TIME ZONE current_setting('TimeZone')))::bigint, 0) AS issued_at
					 FROM users u
					 JOIN api_keys ak ON ak.user_id = u.id
					 WHERE ak.key_hash = $1
					   AND COALESCE(ak.revoked, false) = false
					   AND (ak.expires_at IS NULL OR ak.expires_at > NOW())
					   AND COALESCE(NULLIF(u.status, ''), 'active') = 'active'`

const apiKeyMarkUsedQuery = `UPDATE api_keys SET last_used_at = now() WHERE id = $1`

type apiKeyStore interface {
	Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row
	Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error)
}

type APIKeyRow struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Revoked    bool       `json:"revoked"`
}

type createdAPIKey struct {
	APIKeyRow
	Key string `json:"key"`
}

type APIKeyHandler struct {
	store apiKeyStore
}

func NewAPIKeyHandler() *APIKeyHandler {
	return &APIKeyHandler{store: db.GlobalDBManager}
}

func (h *APIKeyHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/api-keys", authMW(rlMW(http.HandlerFunc(h.List))))
	mux.Handle("POST /v1/api-keys", authMW(rlMW(http.HandlerFunc(h.Create))))
	mux.Handle("DELETE /v1/api-keys/{id}", authMW(rlMW(http.HandlerFunc(h.Revoke))))
}

func rejectAPIKeyManagement(w http.ResponseWriter, claims *auth.Claims) bool {
	if claims != nil && claims.APIKey {
		Forbidden(w, "api key management requires interactive login")
		return true
	}
	return false
}


func generateAPIKey() (plain, hash string, err error) {
	var b [apiKeyEntropyBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", fmt.Errorf("api key: crypto/rand unavailable: %w", err)
	}
	plain = apiKeyPrefix + hex.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(plain))
	return plain, hex.EncodeToString(sum[:]), nil
}

func normalizeAPIKeyName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("name is required")
	}
	if n := len([]rune(name)); n > apiKeyNameMaxLen {
		return "", fmt.Errorf("name must be at most %d characters", apiKeyNameMaxLen)
	}
	return name, nil
}


func (h *APIKeyHandler) List(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	rows, err := h.store.Query(r.Context(),
		apiKeysListQuery,
		claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list api keys failed")
		return
	}
	defer rows.Close()

	out := make([]APIKeyRow, 0, 8)
	for rows.Next() {
		var row APIKeyRow
		if err := rows.Scan(&row.ID, &row.Name, &row.CreatedAt,
			&row.LastUsedAt, &row.ExpiresAt, &row.Revoked); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "scan api key failed")
			return
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list api keys failed")
		return
	}

	OK(w, out)
}

func (h *APIKeyHandler) Create(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if rejectAPIKeyManagement(w, claims) {
		return
	}

	var body struct {
		Name string `json:"name"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	name, err := normalizeAPIKeyName(body.Name)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}

	var tenantID *int16
	if err := h.store.QueryRow(r.Context(),
		`SELECT tenant_id FROM users WHERE id = $1`, claims.UserID).Scan(&tenantID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			NotFound(w, ErrNotFound)
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "load user failed")
		return
	}
	if tenantID == nil {
		BadRequest(w, "api keys require a tenant; ask an administrator to assign one")
		return
	}

	var active int
	if err := h.store.QueryRow(r.Context(),
		apiKeyCountActiveQuery,
		claims.UserID).Scan(&active); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "count api keys failed")
		return
	}
	if active >= apiKeyMaxActivePerUser {
		BadRequest(w, fmt.Sprintf(
			"too many active api keys (limit %d); revoke one before creating another",
			apiKeyMaxActivePerUser))
		return
	}

	plain, hash, err := generateAPIKey()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate api key failed")
		return
	}
	keyID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate api key id failed")
		return
	}

	var createdAt *time.Time
	if err := h.store.QueryRow(r.Context(),
		apiKeyInsertQuery,
		keyID, claims.UserID, name, hash).Scan(&createdAt); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create api key failed")
		return
	}

	slog.Info("api key created", "user_id", claims.UserID, "key_id", keyID, "name", name)
	Created(w, createdAPIKey{
		APIKeyRow: APIKeyRow{ID: keyID, Name: name, CreatedAt: createdAt},
		Key:       plain,
	})
}

func (h *APIKeyHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if rejectAPIKeyManagement(w, claims) {
		return
	}

	keyID := strings.TrimSpace(r.PathValue("id"))
	if keyID == "" {
		NotFound(w, ErrNotFound)
		return
	}

	tag, err := h.store.Exec(r.Context(),
		apiKeyRevokeQuery,
		keyID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "revoke api key failed")
		return
	}
	if tag.RowsAffected() == 0 {
		NotFound(w, ErrNotFound)
		return
	}

	slog.Info("api key revoked", "user_id", claims.UserID, "key_id", keyID)
	OK(w, map[string]interface{}{"id": keyID, "revoked": true})
}
