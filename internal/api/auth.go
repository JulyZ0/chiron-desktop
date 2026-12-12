package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"golang.org/x/crypto/bcrypt"
)

const tokenCookieName = "chiron_token"

func maskEmail(email string) string {
	at := strings.Index(email, "@")
	if at < 1 {
		return "***"
	}
	local := email[:at]
	domain := email[at+1:]
	dot := strings.Index(domain, ".")
	if dot < 1 {
		return "***@" + domain
	}
	if len(local) <= 3 {
		return local[:1] + "***@" + domain[:1] + "***" + domain[dot:]
	}
	return local[:3] + "***@" + domain[:1] + "***" + domain[dot:]
}

// maskPhone 把手机号脱敏成 `138****78`（保留前 3 位与后 2 位）。
//
// **当前状态：实现完整、未接线。** 调用方（登录/注册响应、
// 审计日志脱敏）属于组装层，尚未迁移。
//
// 保留而不删除：脱敏是必需功能（手机号落到日志里是数据泄露），
// 丢掉这个实现只会让将来重写时忘了「保留前 3 后 2」这个约定。
//
//nolint:unused // 保留：手机号脱敏，见上方说明（待日志/响应装配接线）
func maskPhone(phone string) string {
	if len(phone) < 7 {
		return "***"
	}
	return phone[:3] + "****" + phone[len(phone)-2:]
}

const DefaultTenantID = db.DefaultTenantID

type AuthHandler struct {
	auth       *auth.Authenticator
	cfg        *config.Config
	emailBloom *userEmailBloom
}

func NewAuthHandler(cfg *config.Config) *AuthHandler {
	return &AuthHandler{
		auth: auth.NewAuthenticator(cfg.JWTSecret, cfg.JWTExpiration),
		cfg:  cfg,
	}
}

func (h *AuthHandler) SetEmailBloomHandler(b *userEmailBloom) {
	h.emailBloom = b
}

type LoginRequest struct {
	Email      string `json:"email"`
	Identifier string `json:"identifier"`
	Username   string `json:"username"`
	Password   string `json:"password"`
}

func (r LoginRequest) loginIdentifier() string {
	for _, v := range []string{r.Identifier, r.Email, r.Username} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

type UserResponse struct {
	ID                 string `json:"id"`
	Email              string `json:"email"`
	Username           string `json:"username,omitempty"`
	Name               string `json:"name"`
	Nickname           string `json:"nickname,omitempty"`
	Role               string `json:"role"`
	PasswordSet        bool   `json:"password_set"`
	MustChangePassword bool   `json:"must_change_password"`
}

func SetTokenCookie(w http.ResponseWriter, token string, maxAge int, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     tokenCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func ClearTokenCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     tokenCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (h *AuthHandler) logLoginFailure(ctx context.Context, r *http.Request, email string, tenantID int16, remoteAddr string) {
	db.AuditLog(ctx, "", tenantID, "login_failed", "/v1/auth/login", "email="+maskEmail(email), remoteAddr, nil)
}

func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	ident := req.loginIdentifier()
	if ident == "" || req.Password == "" {
		BadRequest(w, "email/username and password are required")
		return
	}
	if len(ident) > 255 {
		BadRequest(w, "email or username too long")
		return
	}
	if len(req.Password) > 128 {
		BadRequest(w, "password too long")
		return
	}

	ctx := r.Context()

	if remain := loginLockRemaining(ctx, ident); remain > 0 {
		TooManyRequestsAfterSeconds(w, int(remain.Seconds()))
		return
	}

	tx, err := db.GlobalDBManager.Begin(ctx)
	if err != nil {
		slog.Error("begin tx for tenant context", "error", err)
		InternalError(w, "login failed")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantStr(DefaultTenantID)); err != nil {
		slog.Error("set tenant context", "error", err)
		InternalError(w, "login failed")
		return
	}

	var user UserResponse
	var passwordHash, status string
	var tenantID int16
	err = tx.QueryRow(ctx,
		`SELECT id, COALESCE(email, ''), COALESCE(username, ''), COALESCE(name, ''),
		        COALESCE(NULLIF(nickname, ''), NULLIF(name, ''), NULLIF(username, ''), email, ''),
		        COALESCE(role, 'user'), tenant_id, COALESCE(password_hash, ''),
		        COALESCE(status, 'active'), COALESCE(must_change_password, false),
		        COALESCE(password_set, true)
		   FROM users
		  WHERE lower(COALESCE(email, '')) = lower($1)
		     OR (COALESCE(username, '') <> '' AND lower(username) = lower($1))
		  ORDER BY (tenant_id = $2) DESC, created_at ASC
		  LIMIT 1`,
		ident, DefaultTenantID,
	).Scan(&user.ID, &user.Email, &user.Username, &user.Name, &user.Nickname,
		&user.Role, &tenantID, &passwordHash,
		&status, &user.MustChangePassword, &user.PasswordSet)
	if err != nil {
		slog.Warn("login failed", "identifier", maskEmail(ident), "error", err)
		recordLoginFailure(ctx, ident)
		h.logLoginFailure(r.Context(), r, ident, DefaultTenantID, r.RemoteAddr)
		Unauthorized(w, "invalid email or password")
		return
	}

	if user.Email != ident {
		if remain := loginLockRemaining(ctx, user.Email); remain > 0 {
			TooManyRequestsAfterSeconds(w, int(remain.Seconds()))
			return
		}
	}

	if userStatus(status) != userStatusActive {
		slog.Info("login rejected: account not active", "user_id", user.ID, "status", status)
		recordLoginFailure(ctx, ident)
		h.logLoginFailure(r.Context(), r, ident, tenantID, r.RemoteAddr)
		Unauthorized(w, "invalid email or password")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)); err != nil {
		locked := recordLoginFailure(ctx, ident)
		if user.Email != "" && user.Email != ident {
			recordLoginFailure(ctx, user.Email)
		}
		h.logLoginFailure(r.Context(), r, ident, tenantID, r.RemoteAddr)
		if locked {
			TooManyRequestsAfterSeconds(w, int(loginLockTTL.Seconds()))
			return
		}
		Unauthorized(w, "invalid email or password")
		return
	}

	if tenantID == 0 {
		slog.Warn("login rejected: user has null tenant_id", "user_id", user.ID)
		Unauthorized(w, "user has no tenant binding; contact admin")
		return
	}

	clearLoginFailures(ctx, ident)
	if user.Email != "" && user.Email != ident {
		clearLoginFailures(ctx, user.Email)
	}
	if _, err := db.GlobalDBManager.Exec(ctx,
		`UPDATE users SET last_login_at = NOW() WHERE id = $1`, user.ID); err != nil {
		slog.Warn("update last_login_at failed", "user_id", user.ID, "error", err)
	}

	token, err := h.auth.GenerateTokenWithState(user.ID, user.Email, user.Role, tenantID,
		resolveUserPermsDefault(r.Context(), user.ID, user.Role), user.MustChangePassword)
	if err != nil {
		InternalError(w, "authentication failed")
		return
	}

	SetTokenCookie(w, token, int(h.cfg.JWTExpiration.Seconds()), h.cfg.CookieSecure)
	db.AuditLog(r.Context(), user.ID, tenantID, "login_success", "/v1/auth/login", "identifier="+maskEmail(ident), r.RemoteAddr, nil)
	OK(w, map[string]interface{}{
		"token": token,
		"user":  user,
	})
}

type RegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	if h.cfg.DeployMode == config.DeployModeTeam ||
		h.cfg.DisableRegistrationEnv || serviceModeEnabled.Load() {
		Forbidden(w, "registration is disabled on this instance")
		return
	}

	var req RegisterRequest
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	if req.Email == "" || req.Password == "" || req.Name == "" {
		BadRequest(w, "email, password, and name are required")
		return
	}
	req.Email = auth.NormalizeEmail(req.Email)
	if req.Email == "" {
		BadRequest(w, "email is required")
		return
	}
	if ok, msg := auth.ValidatePasswordComplexity(req.Password); !ok {
		BadRequest(w, msg)
		return
	}
	if len(req.Email) > 255 || len(req.Name) > 128 {
		BadRequest(w, "email or name too long")
		return
	}

	ctx := r.Context()

	tx, err := db.GlobalDBManager.Begin(ctx)
	if err != nil {
		slog.Error("begin tx for tenant context", "error", err)
		InternalError(w, "registration failed")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tenantID := DefaultTenantID

	if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantStr(tenantID)); err != nil {
		slog.Error("set tenant context", "error", err)
		InternalError(w, "registration failed")
		return
	}

	if h.emailBloom.MightExist(tenantStr(tenantID), req.Email) {
		var exists int
		if err := tx.QueryRow(ctx,
			`SELECT COUNT(*) FROM users WHERE lower(COALESCE(email, '')) = $1 AND tenant_id = $2`,
			req.Email, tenantID,
		).Scan(&exists); err != nil {
			slog.Error("check existing user", "error", err)
			InternalError(w, "registration failed")
			return
		}
		if exists > 0 {
			slog.Info("registration rejected: email already exists", "tenant", tenantID)
			BadRequest(w, "registration could not be completed")
			return
		}
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('chiron_first_user'))`); err != nil {
		slog.Error("acquire first-user lock", "error", err)
		InternalError(w, "registration failed")
		return
	}
	var userTotal int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&userTotal); err != nil {
		slog.Error("count users for first-user check", "error", err)
		InternalError(w, "registration failed")
		return
	}
	role := "user"
	if userTotal == 0 {
		role = "owner"
		slog.Info("first registered user becomes owner", "email", req.Email)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), auth.BcryptCost)
	if err != nil {
		InternalError(w, "registration failed")
		return
	}

	var userID string
	err = tx.QueryRow(ctx,
		`INSERT INTO users (id, tenant_id, email, name, password_hash, password_set,
		                    role, created_at, updated_at)
		 VALUES (gen_random_uuid(), $1, $2, $3, $4, true, $5, NOW(), NOW())
		 RETURNING id`,
		tenantID, req.Email, req.Name, string(hash), role,
	).Scan(&userID)
	if err != nil {
		if isUniqueViolation(err) {
			slog.Info("registration rejected: email already exists (unique index)", "tenant", tenantID)
			BadRequest(w, "registration could not be completed")
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "registration failed")
		return
	}

	if err := tx.Commit(ctx); err != nil {
		slog.Error("commit tx", "error", err)
		InternalError(w, "registration failed")
		return
	}

	if h.emailBloom != nil {
		h.emailBloom.Add(tenantStr(tenantID), req.Email)
		broadcastUserEmailBloomAdd(tenantStr(tenantID), req.Email)
	}

	token, err := h.auth.GenerateToken(userID, req.Email, role, tenantID,
		resolveUserPermsDefault(r.Context(), userID, role))
	if err != nil {
		InternalError(w, "authentication failed")
		return
	}

	StartOnboarding(ctx, userID)

	SetTokenCookie(w, token, int(h.cfg.JWTExpiration.Seconds()), h.cfg.CookieSecure)
	Created(w, map[string]interface{}{
		"token": token,
		"user":  UserResponse{ID: userID, Email: req.Email, Name: req.Name, Role: role, PasswordSet: true},
	})
}

func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if claims := auth.GetClaims(r.Context()); claims != nil && claims.ID != "" && db.Redis != nil {
		remaining := time.Until(claims.ExpiresAt.Time)
		if remaining > 0 {
			db.Redis.Set(r.Context(), db.RedisKey("jwt:blacklist:")+claims.ID, "1", remaining)
			broadcastBlacklistSync(claims.ID)
		}
	}
	if claims := auth.GetClaims(r.Context()); claims != nil {
		markJWTBlacklisted(claims.ID)
	}
	ClearTokenCookie(w, h.cfg.CookieSecure)
	OK(w, map[string]string{"message": "logged out"})
}

func (h *AuthHandler) Profile(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, "not authenticated")
		return
	}

	var settings map[string]interface{}
	var name, nickname, username, status string
	var mustChange, passwordSet bool
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(settings::jsonb, '{}'::jsonb), COALESCE(name, ''),
		        COALESCE(nickname, ''), COALESCE(username, ''),
		        COALESCE(status, 'active'), COALESCE(must_change_password, false),
		        COALESCE(password_set, true)
		   FROM users WHERE id = $1`, claims.UserID,
	).Scan(&settings, &name, &nickname, &username, &status, &mustChange, &passwordSet); err != nil {
		settings = map[string]interface{}{}
	}
	display := nickname
	if display == "" {
		display = name
	}
	authMethod := "session"
	if claims.APIKey {
		authMethod = "api_key"
	}
	OK(w, map[string]interface{}{
		"user_id":              claims.UserID,
		"email":                claims.Email,
		"username":             username,
		"name":                 name,
		"nickname":             display,
		"role":                 claims.Role,
		"perms":                claims.Perms,
		"auth_method":          authMethod,
		"status":               userStatus(status),
		"must_change_password": mustChange,
		"password_set":         passwordSet,
		"settings":             settings,
	})
}

func (h *AuthHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, "not authenticated")
		return
	}

	var body struct {
		Email    string                 `json:"email"`
		Name     string                 `json:"name"`
		Nickname string                 `json:"nickname"`
		Settings map[string]interface{} `json:"settings"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Email == "" && body.Name == "" && body.Nickname == "" && body.Settings == nil {
		BadRequest(w, "no fields to update")
		return
	}
	if len(body.Nickname) > 128 {
		BadRequest(w, "nickname too long")
		return
	}

	setClauses := ""
	args := []interface{}{}
	argIdx := 1
	if body.Email != "" {
		setClauses += fmt.Sprintf("email = lower($%d), ", argIdx)
		args = append(args, strings.TrimSpace(body.Email))
		argIdx++
	}
	if body.Name != "" {
		setClauses += fmt.Sprintf("name = $%d, ", argIdx)
		args = append(args, body.Name)
		argIdx++
	}
	if body.Nickname != "" {
		setClauses += fmt.Sprintf("nickname = $%d, ", argIdx)
		args = append(args, body.Nickname)
		argIdx++
	}
	if body.Settings != nil {
		settingsJSON, err := json.Marshal(body.Settings)
		if err != nil {
			InternalError(w, "invalid settings")
			return
		}
		setClauses += fmt.Sprintf("settings = COALESCE(settings::jsonb, '{}'::jsonb) || $%d::jsonb, ", argIdx)
		args = append(args, string(settingsJSON))
		argIdx++
	}
	setClauses = strings.TrimSuffix(setClauses, ", ")
	args = append(args, claims.UserID)

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		fmt.Sprintf("UPDATE users SET %s, updated_at = NOW() WHERE id = $%d", setClauses, argIdx),
		args...); err != nil {
		if isUniqueViolation(err) {
			JSON(w, http.StatusConflict, APIResponse{Success: false, Error: "email already exists"})
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "update profile failed")
		return
	}

	OK(w, map[string]string{"status": "updated"})
}

type RefreshRequest struct {
	Token string `json:"token"`
}

func (h *AuthHandler) Session(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(tokenCookieName)
	if err != nil || cookie.Value == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	claims, err := h.auth.ValidateToken(cookie.Value)
	if err != nil || claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if claims.IssuedAt != nil {
		if revoked, err := tokenRevokedByEpoch(r.Context(), claims.UserID, claims.IssuedAt.Unix(), true); err != nil || revoked {
			Unauthorized(w, ErrAuthRequired)
			return
		}
	}
	if claims.ID != "" {
		if blacklisted, err := checkJWTBlacklisted(r.Context(), claims.ID); err != nil || blacklisted {
			Unauthorized(w, ErrAuthRequired)
			return
		}
	}

	ctx := r.Context()
	tenantID := claims.TenantID
	if tenantID == 0 {
		tenantID = DefaultTenantID
	}
	tx, err := db.GlobalDBManager.Begin(ctx)
	if err != nil {
		slog.Error("begin tx for tenant context", "error", err)
		InternalError(w, "session lookup failed")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantStr(tenantID)); err != nil {
		slog.Error("set tenant context", "error", err)
		InternalError(w, "session lookup failed")
		return
	}

	var user UserResponse
	var status string
	if err := tx.QueryRow(ctx,
		`SELECT id, COALESCE(email, ''), COALESCE(username, ''), COALESCE(name, ''),
		        COALESCE(NULLIF(nickname, ''), NULLIF(name, ''), NULLIF(username, ''), email, ''),
		        COALESCE(role, 'user'), COALESCE(status, 'active'),
		        COALESCE(must_change_password, false), COALESCE(password_set, true)
		   FROM users WHERE id = $1 AND tenant_id = $2`,
		claims.UserID, tenantID,
	).Scan(&user.ID, &user.Email, &user.Username, &user.Name, &user.Nickname,
		&user.Role, &status, &user.MustChangePassword, &user.PasswordSet); err != nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if userStatus(status) != userStatusActive {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	OK(w, map[string]interface{}{
		"token": cookie.Value,
		"user":  user,
	})
}

func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(tokenCookieName)
	if err != nil {
		Unauthorized(w, "not authenticated")
		return
	}

	oldClaims, err := h.auth.ValidateToken(cookie.Value)
	if err != nil {
		Unauthorized(w, "session expired")
		return
	}
	if oldClaims.ID != "" && db.Redis != nil {
		if n, err := db.Redis.Exists(r.Context(), db.RedisKey("jwt:blacklist:")+oldClaims.ID).Result(); err == nil && n > 0 {
			Unauthorized(w, "token revoked")
			return
		}
	}
	if oldClaims.IssuedAt != nil {
		if revoked, err := tokenRevokedByEpoch(r.Context(), oldClaims.UserID, oldClaims.IssuedAt.Unix(), true); err != nil || revoked {
			Unauthorized(w, "token revoked")
			return
		}
	}

	var dbEmail, dbRole, dbStatus string
	var dbTenant int16
	var dbMustChange bool
	err = db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(email, ''), COALESCE(role, ''), COALESCE(tenant_id, 0),
		        COALESCE(status, 'active'), COALESCE(must_change_password, false)
		   FROM users WHERE id = $1`,
		oldClaims.UserID).Scan(&dbEmail, &dbRole, &dbTenant, &dbStatus, &dbMustChange)
	if err != nil {
		Unauthorized(w, "user not found")
		return
	}
	if userStatus(dbStatus) != userStatusActive {
		Unauthorized(w, "user not found")
		return
	}
	if dbTenant == 0 {
		dbTenant = DefaultTenantID
	}

	newToken, err := h.auth.GenerateTokenWithState(
		oldClaims.UserID, dbEmail, dbRole, dbTenant,
		resolveUserPermsDefault(r.Context(), oldClaims.UserID, dbRole), dbMustChange)
	if err != nil {
		Unauthorized(w, "session expired")
		return
	}

	SetTokenCookie(w, newToken, int(h.cfg.JWTExpiration.Seconds()), h.cfg.CookieSecure)
	OK(w, map[string]string{"message": "token refreshed"})
}
