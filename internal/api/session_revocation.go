package api


import (
	"context"
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
)

type sessionRevocation struct {
	status  int
	code    string
	message string
	cause   error
}

func (r *sessionRevocation) Error() string {
	return r.message
}

func evaluateSessionRevocation(ctx context.Context, claims *auth.Claims, path string) *sessionRevocation {
	if claims == nil {
		return &sessionRevocation{status: http.StatusUnauthorized, message: "missing authorization"}
	}
	var issuedAt int64
	hasIssuedAt := claims.IssuedAt != nil
	if hasIssuedAt {
		issuedAt = claims.IssuedAt.Unix()
	}
	revoked, err := tokenRevokedByEpoch(ctx, claims.UserID, issuedAt, hasIssuedAt)
	if err != nil {
		return authStoreUnavailable(err)
	}
	if revoked {
		return &sessionRevocation{status: http.StatusUnauthorized, message: "token has been revoked"}
	}
	if claims.ID != "" {
		blacklisted, err := checkJWTBlacklisted(ctx, claims.ID)
		if err != nil {
			return authStoreUnavailable(err)
		}
		if blacklisted {
			return &sessionRevocation{status: http.StatusUnauthorized, message: "token has been revoked"}
		}
	}
	if claims.MustChangePassword && !allowBeforePasswordChange(path) {
		return &sessionRevocation{
			status:  http.StatusForbidden,
			code:    "password_change_required",
			message: "password change required before using this service",
		}
	}
	return nil
}

func authStoreUnavailable(cause error) *sessionRevocation {
	return &sessionRevocation{
		status:  http.StatusServiceUnavailable,
		code:    CodeServiceUnavailable,
		message: "authentication service unavailable",
		cause:   cause,
	}
}
