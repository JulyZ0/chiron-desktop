package auth

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/golang-jwt/jwt/v5"
)

type Claims struct {
	UserID             string   `json:"uid"`
	Email              string   `json:"email"`
	Role               string   `json:"role"`
	TenantID           int16    `json:"tenant_id,omitempty"`
	Perms              []string `json:"perms,omitempty"`
	APIKey             bool     `json:"ak,omitempty"`
	MustChangePassword bool     `json:"mcp,omitempty"`
	jwt.RegisteredClaims
}

type Authenticator struct {
	secret     []byte
	expiration time.Duration
}

func NewAuthenticator(secret string, expiration time.Duration) *Authenticator {
	return &Authenticator{
		secret:     []byte(secret),
		expiration: expiration,
	}
}

func (a *Authenticator) GenerateToken(userID, email, role string, tenantID int16, perms []string) (string, error) {
	return a.GenerateTokenWithState(userID, email, role, tenantID, perms, false)
}

func (a *Authenticator) GenerateTokenWithState(
	userID, email, role string, tenantID int16, perms []string, mustChangePassword bool,
) (string, error) {
	now := time.Now()
	claims := &Claims{
		UserID:             userID,
		Email:              email,
		Role:               role,
		TenantID:           tenantID,
		Perms:              perms,
		MustChangePassword: mustChangePassword,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(a.expiration)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    "chiron",
			ID:        generateID(),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(a.secret)
}

func (a *Authenticator) ValidateToken(tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return a.secret, nil
	})
	if err != nil {
		return nil, fmt.Errorf("token validation failed")
	}

	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, fmt.Errorf("invalid token claims")
	}

	return claims, nil
}

type contextKey string

const ClaimsKey contextKey = "claims"

func WithClaims(ctx context.Context, claims *Claims) context.Context {
	return context.WithValue(ctx, ClaimsKey, claims)
}

func GetClaims(ctx context.Context) *Claims {
	if ctx == nil {
		return nil
	}
	claims, _ := ctx.Value(ClaimsKey).(*Claims)
	return claims
}

func generateID() string {
	return id.NextID()
}

var jwtAuth *Authenticator

func InitJWTAuth() error {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		return fmt.Errorf("JWT_SECRET environment variable is required and must be at least 32 characters")
	}
	if len(secret) < 32 {
		return fmt.Errorf("JWT_SECRET must be at least 32 characters long, got %d", len(secret))
	}
	expiration := 24 * time.Hour
	if v := os.Getenv("JWT_EXPIRATION"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			expiration = d
		}
	}
	jwtAuth = NewAuthenticator(secret, expiration)
	return nil
}

func ParseJWT(token string) (*Claims, error) {
	if jwtAuth == nil {
		return nil, fmt.Errorf("JWT authenticator not initialized, call InitJWTAuth() first")
	}
	return jwtAuth.ValidateToken(token)
}

var (
	PermChatWrite     = "chat:write"
	PermChatRead      = "chat:read"
	PermAdminRead     = "admin:read"
	PermAdminWrite    = "admin:write"
	PermToolsExec     = "tools:execute"
	PermUsersManage   = "users:manage"
	PermAuditRead     = "audit:read"
	PermEntManage     = "ent:manage"
	PermPolicyManage  = "policy:manage"
	PermMarketManage  = "market:manage"
	PermSSOManage     = "sso:manage"
	PermBillingManage = "billing:manage"
)

var RolePermissions = map[string][]string{
	"owner": {PermChatWrite, PermChatRead, PermAdminRead, PermAdminWrite, PermToolsExec, PermUsersManage, PermAuditRead, PermEntManage, PermPolicyManage, PermMarketManage, PermSSOManage, PermBillingManage},
	"admin": {PermChatWrite, PermChatRead, PermAdminRead, PermAdminWrite, PermUsersManage, PermToolsExec, PermAuditRead, PermEntManage, PermPolicyManage, PermMarketManage, PermSSOManage, PermBillingManage},
	"user":  {PermChatWrite, PermChatRead, PermToolsExec},
}

func HasPermission(claims *Claims, perm string) bool {
	if claims == nil {
		return false
	}
	if claims.Perms != nil {
		for _, p := range claims.Perms {
			if p == perm {
				return true
			}
		}
		return false
	}
	perms, ok := RolePermissions[claims.Role]
	if !ok {
		return false
	}
	for _, p := range perms {
		if p == perm {
			return true
		}
	}
	return false
}
