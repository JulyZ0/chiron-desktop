package api


import (
	"context"
	"errors"
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/jackc/pgx/v5/pgconn"
)

func resolveUserPermsDefault(_ context.Context, _ , fallbackRole string) []string {
	return fallbackPerms(fallbackRole)
}

func fallbackPerms(role string) []string {
	perms, ok := auth.RolePermissions[role]
	if !ok || perms == nil {
		return []string{}
	}
	out := make([]string, len(perms))
	copy(out, perms)
	return out
}

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

func isPlatformOwner(claims *auth.Claims) bool {
	return claims != nil && claims.Role == "owner"
}

func EffectiveModelSet(_ context.Context, _ int16, _ string) (map[string]struct{}, bool) {
	return nil, false
}

func handleModelRoutesSync(w http.ResponseWriter, r *http.Request) {
	OK(w, map[string]any{"routes": []any{}, "total": 0})
}
