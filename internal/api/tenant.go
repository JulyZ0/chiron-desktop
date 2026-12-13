package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type contextKey string

const (
	CtxKeyTenantID contextKey = "tenant_id"
	CtxKeyUserID   contextKey = "user_id"
)

func TenantMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		if claims.TenantID == 0 {
			Unauthorized(w, "missing tenant context")
			return
		}

		next.ServeHTTP(w, r.WithContext(withTenantCtx(r.Context(), claims)))
	})
}

func withTenantCtx(ctx context.Context, claims *auth.Claims) context.Context {
	if claims == nil {
		return ctx
	}
	if claims.TenantID != 0 {
		ctx = db.WithTenant(ctx, tenantStr(claims.TenantID))
		ctx = context.WithValue(ctx, CtxKeyTenantID, claims.TenantID)
	}
	if claims.UserID != "" {
		ctx = context.WithValue(ctx, CtxKeyUserID, claims.UserID)
	}
	return ctx
}

func RequireRole(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := auth.GetClaims(r.Context())
			if claims == nil {
				Unauthorized(w, ErrAuthRequired)
				return
			}

			hasRole := false
			for _, role := range roles {
				if claims.Role == role {
					hasRole = true
					break
				}
			}

			if !hasRole {
				Forbidden(w, "insufficient role")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func GetUserID(r *http.Request) string {
	userID, _ := r.Context().Value(CtxKeyUserID).(string)
	return userID
}

func GetTenantID(r *http.Request) int16 {
	tenantID, _ := r.Context().Value(CtxKeyTenantID).(int16)
	return tenantID
}

func ResolveTenantID(r *http.Request) int16 {
	claims := auth.GetClaims(r.Context())
	if claims != nil && claims.TenantID != 0 {
		return claims.TenantID
	}
	return DefaultTenantID
}

func tenantStr(id int16) string { return strconv.Itoa(int(id)) }

func parseTenantID(s string) int16 {
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v > 32767 {
		return 0
	}
	return int16(v)
}
