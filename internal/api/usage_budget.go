package api


import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
)

type usageBudgetView struct {
	UserUsedCents    int64 `json:"user_used_cents"`
	UserLimitCents   int64 `json:"user_limit_cents"`
	TenantUsedCents  int64 `json:"tenant_used_cents"`
	TenantLimitCents int64 `json:"tenant_limit_cents"`
}

func GetUsageBudget(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	limits := loadDailyCostLimits(r.Context())
	view := usageBudgetView{
		UserLimitCents:   limits.UserCents,
		TenantLimitCents: limits.TenantCents,
	}
	if used, err := dailyCostUsedCents(r.Context(), claims.TenantID, claims.UserID); err == nil {
		view.UserUsedCents = used
	}
	if used, err := dailyCostUsedCents(r.Context(), claims.TenantID, ""); err == nil {
		view.TenantUsedCents = used
	}
	OK(w, view)
}
