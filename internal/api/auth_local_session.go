package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const localOwnerEmail = "owner@chiron.local"

const localOwnerName = "Local"

func isLoopbackPeer(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

func (h *AuthHandler) LocalBootstrapSession(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackPeer(r.RemoteAddr) {
		slog.Warn("local bootstrap rejected: non-loopback peer", "remote_addr", r.RemoteAddr)
		Forbidden(w, "local session bootstrap is only available from this machine")
		return
	}

	ctx := r.Context()
	user, err := ensureLocalOwner(ctx)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "local session bootstrap failed")
		return
	}

	token, err := h.auth.GenerateToken(user.ID, user.Email, user.Role, DefaultTenantID,
		resolveUserPermsDefault(ctx, user.ID, user.Role))
	if err != nil {
		InternalError(w, "local session bootstrap failed")
		return
	}

	SetTokenCookie(w, token, int(h.cfg.JWTExpiration.Seconds()), h.cfg.CookieSecure)
	db.AuditLog(ctx, user.ID, DefaultTenantID, "login_success", "/v1/auth/session",
		"email="+maskEmail(user.Email)+" local_bootstrap", r.RemoteAddr, nil)
	OK(w, map[string]interface{}{
		"token": token,
		"user":  user,
	})
}

func ensureLocalOwner(ctx context.Context) (UserResponse, error) {
	var zero UserResponse

	tx, err := db.GlobalDBManager.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		"SELECT set_config('app.current_tenant_id', $1, true)", tenantStr(DefaultTenantID)); err != nil {
		return zero, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('chiron_local_bootstrap'))`); err != nil {
		return zero, err
	}

	var user UserResponse
	err = tx.QueryRow(ctx,
		`SELECT id, COALESCE(email, ''), COALESCE(username, ''), COALESCE(name, ''),
		        COALESCE(NULLIF(nickname, ''), NULLIF(name, ''), email, ''),
		        COALESCE(role, 'owner'), COALESCE(password_set, false)
		   FROM users WHERE tenant_id = $1 AND email = $2`,
		DefaultTenantID, localOwnerEmail,
	).Scan(&user.ID, &user.Email, &user.Username, &user.Name, &user.Nickname,
		&user.Role, &user.PasswordSet)
	if err == nil {
		return user, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return zero, err
	}

	randomPassword := make([]byte, 32)
	if _, err := rand.Read(randomPassword); err != nil {
		return zero, err
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(randomPassword)), auth.BcryptCost)
	if err != nil {
		return zero, err
	}

	err = tx.QueryRow(ctx,
		`INSERT INTO users (id, tenant_id, email, name, password_hash, role, password_set,
		                    created_at, updated_at)
		 VALUES (gen_random_uuid(), $1, $2, $3, $4, 'owner', FALSE, NOW(), NOW())
		 RETURNING id`,
		DefaultTenantID, localOwnerEmail, localOwnerName, string(passwordHash),
	).Scan(&user.ID)
	if err != nil {
		return zero, err
	}
	user.Email, user.Name, user.Nickname, user.Role = localOwnerEmail, localOwnerName, localOwnerName, "owner"
	user.PasswordSet = false

	if err := tx.Commit(ctx); err != nil {
		return zero, err
	}
	slog.Info("local bootstrap: owner account provisioned", "email", localOwnerEmail)
	return user, nil
}
