package session

import (
	"context"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
)

func tenantIDFromContext(ctx context.Context) int16 {
	if claims := auth.GetClaims(ctx); claims != nil && claims.TenantID != 0 {
		return claims.TenantID
	}
	return DefaultTenantID
}
