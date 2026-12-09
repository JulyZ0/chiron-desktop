package api


import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"golang.org/x/crypto/bcrypt"
)

func currentPasswordError(storedHash, oldPassword, newPassword string, passwordSet bool) string {
	if !passwordSet {
		return ""
	}
	if oldPassword == "" {
		return "current password is required"
	}
	if err := bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(oldPassword)); err != nil {
		return "current password is incorrect"
	}
	if oldPassword == newPassword {
		return "new password must be different from the current password"
	}
	return ""
}

func (h *AuthHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.NewPassword == "" {
		BadRequest(w, "new_password is required")
		return
	}
	if len(body.NewPassword) > 128 {
		BadRequest(w, "password too long")
		return
	}
	if ok, msg := auth.ValidatePasswordComplexity(body.NewPassword); !ok {
		BadRequest(w, msg)
		return
	}

	tenantID := claims.TenantID
	if tenantID == 0 {
		tenantID = DefaultTenantID
	}

	var storedHash, status, email, name, username, nickname string
	var role string
	var passwordSet bool
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(password_hash, ''), COALESCE(status, 'active'),
		        COALESCE(email, ''), COALESCE(name, ''), COALESCE(username, ''),
		        COALESCE(nickname, ''), COALESCE(role, 'user'),
		        COALESCE(password_set, true)
		   FROM users WHERE id = $1 AND tenant_id = $2`,
		claims.UserID, tenantID,
	).Scan(&storedHash, &status, &email, &name, &username, &nickname, &role, &passwordSet); err != nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if userStatus(status) != userStatusActive {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if msg := currentPasswordError(storedHash, body.OldPassword, body.NewPassword, passwordSet); msg != "" {
		BadRequest(w, msg)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), auth.BcryptCost)
	if err != nil {
		InternalError(w, "password change failed")
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE users
		    SET password_hash = $1,
		        password_set = true,
		        must_change_password = false,
		        password_changed_at = NOW(),
		        updated_at = NOW()
		  WHERE id = $2 AND tenant_id = $3`,
		string(hash), claims.UserID, tenantID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "password change failed")
		return
	}

	if err := revokeUserSessions(r.Context(), claims.UserID); err != nil {
		slog.Warn("password changed but session revoke failed", "user_id", claims.UserID, "error", err)
	}

	newToken, err := h.auth.GenerateTokenWithState(claims.UserID, email, role, tenantID,
		resolveUserPermsDefault(r.Context(), claims.UserID, role), false)
	if err != nil {
		InternalError(w, "authentication failed")
		return
	}
	SetTokenCookie(w, newToken, int(h.cfg.JWTExpiration.Seconds()), h.cfg.CookieSecure)

	action := "password_changed"
	if !passwordSet {
		action = "password_set"
	}
	db.AuditLog(r.Context(), claims.UserID, tenantID, action, "/v1/auth/password",
		"email="+maskEmail(email), r.RemoteAddr, nil)
	OK(w, map[string]interface{}{
		"token": newToken,
		"user": UserResponse{
			ID: claims.UserID, Email: email, Username: username,
			Name: name, Nickname: nickname, Role: role,
			PasswordSet: true, MustChangePassword: false,
		},
	})
}


var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,64}$`)

type managedUser struct {
	ID       string
	Email    string
	Name     string
	Role     string
	Status   string
	TenantID int16
}

func loadManagedUser(ctx context.Context, tenantID int16, id string) (*managedUser, error) {
	var u managedUser
	err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT id, COALESCE(email, ''), COALESCE(name, ''),
		        COALESCE(role, 'user'), COALESCE(status, 'active'), COALESCE(tenant_id, 0)
		   FROM users WHERE id = $1 AND tenant_id = $2`,
		id, tenantID,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Status, &u.TenantID)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func ensureCanManage(ctx context.Context, actor *auth.Claims, target *managedUser, action string) error {
	if actor == nil {
		return errors.New("not authenticated")
	}
	if target == nil {
		return errors.New("user not found")
	}
	if userStatus(target.Status) == userStatusDeleted {
		return errors.New("user not found")
	}
	if target.Role == "owner" && actor.Role != "owner" {
		return errors.New("only the platform owner can manage an owner")
	}
	if target.Role == "admin" && actor.Role != "owner" && target.ID != actor.UserID {
		return errors.New("only the platform owner can manage an admin")
	}
	switch action {
	case "disable", "delete", "reset_password":
		if target.ID == actor.UserID {
			return errors.New("cannot perform this action on your own account")
		}
	}
	if target.Role == "owner" && action != "force_logout" {
		var owners int
		if err := db.GlobalDBManager.QueryRow(ctx,
			`SELECT COUNT(*) FROM users WHERE role = 'owner' AND COALESCE(status, 'active') <> 'deleted'`,
		).Scan(&owners); err != nil {
			return fmt.Errorf("count owners: %w", err)
		}
		if owners <= 1 {
			return errors.New("cannot remove or demote the last owner")
		}
	}
	return nil
}

func (h *AdminHandler) adminTenant(r *http.Request) int16 {
	if claims := auth.GetClaims(r.Context()); claims != nil && claims.TenantID != 0 {
		return claims.TenantID
	}
	return DefaultTenantID
}

func (h *AdminHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	var body struct {
		Email           string `json:"email"`
		Username        string `json:"username"`
		Nickname        string `json:"nickname"`
		Name            string `json:"name"`
		Role            string `json:"role"`
		InitialPassword string `json:"initial_password"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	username := strings.ToLower(strings.TrimSpace(body.Username))
	nickname := strings.TrimSpace(body.Nickname)
	if nickname == "" {
		nickname = strings.TrimSpace(body.Name)
	}
	role := strings.ToLower(strings.TrimSpace(body.Role))
	if role == "" {
		role = "user"
	}
	if email == "" {
		BadRequest(w, "email is required")
		return
	}
	if username != "" && !usernameRe.MatchString(username) {
		BadRequest(w, "username must be 3-64 chars of letters, digits, dot, underscore or hyphen")
		return
	}
	if nickname == "" {
		nickname = username
	}
	if nickname == "" {
		nickname = strings.SplitN(email, "@", 2)[0]
	}
	if len(email) > 255 || len(nickname) > 128 {
		BadRequest(w, "email or nickname too long")
		return
	}
	if role != "user" && role != "admin" && role != "owner" {
		BadRequest(w, "invalid role: must be user, admin, or owner")
		return
	}
	if role != "user" && claims.Role != "owner" {
		Forbidden(w, "only the platform owner can create admin or owner accounts")
		return
	}

	password := body.InitialPassword
	if password == "" {
		generated, err := generateTemporaryPassword()
		if err != nil {
			InternalError(w, "generate initial password failed")
			return
		}
		password = generated
	} else if ok, msg := auth.ValidatePasswordComplexity(password); !ok {
		BadRequest(w, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), auth.BcryptCost)
	if err != nil {
		InternalError(w, "create user failed")
		return
	}

	tenantID := h.adminTenant(r)
	var userID string
	err = db.GlobalDBManager.QueryRow(r.Context(),
		`INSERT INTO users (id, tenant_id, email, username, nickname, name,
		                    password_hash, password_set, role, status,
		                    must_change_password, created_at, updated_at)
		 VALUES (gen_random_uuid(), $1, $2, NULLIF($3, ''), $4, $4,
		         $5, true, $6, 'active', true, NOW(), NOW())
		 RETURNING id`,
		tenantID, email, username, nickname, string(hash), role,
	).Scan(&userID)
	if err != nil {
		if isUniqueViolation(err) {
			JSON(w, http.StatusConflict, APIResponse{Success: false, Error: "email or username already exists"})
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "create user failed")
		return
	}

	StartOnboarding(r.Context(), userID)
	db.AuditLog(r.Context(), claims.UserID, tenantID, "user_created", "/v1/admin/users",
		"target="+userID+" email="+maskEmail(email)+" role="+role, r.RemoteAddr, nil)
	Created(w, map[string]interface{}{
		"user": UserResponse{
			ID: userID, Email: email, Username: username, Name: nickname, Nickname: nickname,
			Role: role, PasswordSet: true, MustChangePassword: true,
		},
		"initial_password": password,
	})
}

func (h *AdminHandler) ResetUserPassword(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenantID := h.adminTenant(r)
	target, err := loadManagedUser(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		NotFound(w, "user not found")
		return
	}
	if err := ensureCanManage(r.Context(), claims, target, "reset_password"); err != nil {
		Forbidden(w, err.Error())
		return
	}

	password, err := generateTemporaryPassword()
	if err != nil {
		InternalError(w, "generate temporary password failed")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), auth.BcryptCost)
	if err != nil {
		InternalError(w, "reset password failed")
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE users
		    SET password_hash = $1, password_set = true, must_change_password = true,
		        password_changed_at = NOW(), updated_at = NOW()
		  WHERE id = $2 AND tenant_id = $3`,
		string(hash), target.ID, tenantID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "reset password failed")
		return
	}
	if err := revokeUserSessions(r.Context(), target.ID); err != nil {
		slog.Warn("password reset but session revoke failed", "user_id", target.ID, "error", err)
	}
	db.AuditLog(r.Context(), claims.UserID, tenantID, "password_reset",
		"/v1/admin/users/"+target.ID+"/password/reset", "email="+maskEmail(target.Email), r.RemoteAddr, nil)
	OK(w, map[string]interface{}{"temporary_password": password})
}

func (h *AdminHandler) SetUserStatus(w http.ResponseWriter, r *http.Request, disable bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenantID := h.adminTenant(r)
	target, err := loadManagedUser(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		NotFound(w, "user not found")
		return
	}
	action := "enable"
	next := userStatusActive
	if disable {
		action = "disable"
		next = userStatusDisabled
	}
	if err := ensureCanManage(r.Context(), claims, target, action); err != nil {
		Forbidden(w, err.Error())
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE users SET status = $1, updated_at = NOW() WHERE id = $2 AND tenant_id = $3`,
		next, target.ID, tenantID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, action+" user failed")
		return
	}
	if disable {
		if err := revokeUserSessions(r.Context(), target.ID); err != nil {
			slog.Warn("user disabled but session revoke failed", "user_id", target.ID, "error", err)
		}
	}
	db.AuditLog(r.Context(), claims.UserID, tenantID, "user_"+action,
		"/v1/admin/users/"+target.ID+"/"+action, "email="+maskEmail(target.Email), r.RemoteAddr, nil)
	OK(w, map[string]string{"status": next})
}

func (h *AdminHandler) ForceLogout(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenantID := h.adminTenant(r)
	target, err := loadManagedUser(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		NotFound(w, "user not found")
		return
	}
	if err := ensureCanManage(r.Context(), claims, target, "force_logout"); err != nil {
		Forbidden(w, err.Error())
		return
	}
	if err := revokeUserSessions(r.Context(), target.ID); err != nil {
		InternalError(w, "force logout failed")
		return
	}
	db.AuditLog(r.Context(), claims.UserID, tenantID, "forced_logout",
		"/v1/admin/users/"+target.ID+"/force-logout", "email="+maskEmail(target.Email), r.RemoteAddr, nil)
	OK(w, map[string]string{"status": "revoked"})
}
