package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const settingsCategoryQuota = "quota"

type dailyCostLimits struct {
	TenantCents            int64
	UserCents              int64
	DeviceWriteMaxProjects int
}

func quotaLimitsFromConfig(cfg map[string]interface{}) dailyCostLimits {
	get := func(key string) int64 {
		v := intOf(cfg[key])
		if v < 0 {
			return 0
		}
		return int64(v)
	}
	maxProjects := int(get("device_write_max_projects"))
	return dailyCostLimits{
		TenantCents:            get("tenant_daily_cost_cents"),
		UserCents:              get("user_daily_cost_cents"),
		DeviceWriteMaxProjects: maxProjects,
	}
}

func loadDailyCostLimits(ctx context.Context) dailyCostLimits {
	if db.Pool == nil {
		return dailyCostLimits{}
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT key, (value #>> '{}') AS raw FROM system_settings WHERE category = $1`,
		settingsCategoryQuota)
	if err != nil {
		slog.Debug("quota config load failed, treating as unlimited", "error", err)
		return dailyCostLimits{}
	}
	defer rows.Close()
	cfg := map[string]interface{}{}
	for rows.Next() {
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			continue
		}
		cfg[key] = raw
	}
	return quotaLimitsFromConfig(cfg)
}

func dailyCostUsedCents(ctx context.Context, tenantID int16, userID string) (int64, error) {
	if db.GlobalDBManager == nil {
		return 0, nil
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(SUM(cost_cents), 0)::bigint AS used
		   FROM usage_events
		  WHERE tenant_id = $1
		    AND ($2 = '' OR user_id = $2)
		    AND created_at >= (date_trunc('day', NOW() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')`,
		tenantID, userID)
	if err != nil || row == nil {
		return 0, err
	}
	return int64(intOf(row["used"])), nil
}

func costBreakerExceeded(ctx context.Context, tenantID int16, userID string) (scope string, used, limit int64) {
	lim := loadDailyCostLimits(ctx)
	if lim.TenantCents <= 0 && lim.UserCents <= 0 {
		return "", 0, 0
	}
	if lim.TenantCents > 0 {
		spent, err := dailyCostUsedCents(ctx, tenantID, "")
		if err != nil {
			slog.Warn("cost breaker: tenant usage query failed; allowing request", "error", err)
		} else if spent >= lim.TenantCents {
			return "tenant", spent, lim.TenantCents
		}
	}
	if lim.UserCents > 0 {
		spent, err := dailyCostUsedCents(ctx, tenantID, userID)
		if err != nil {
			slog.Warn("cost breaker: user usage query failed; allowing request", "error", err)
		} else if spent >= lim.UserCents {
			return "user", spent, lim.UserCents
		}
	}
	return "", 0, 0
}

func rejectIfOverDailyBudget(w http.ResponseWriter, r *http.Request, tenantID int16, userID string) bool {
	scope, used, limit := costBreakerExceeded(r.Context(), tenantID, userID)
	if scope == "" {
		return false
	}
	JSONWithCode(w, http.StatusTooManyRequests, "daily_cost_limit_exceeded",
		map[string]interface{}{
			"scope":       scope,
			"used_cents":  used,
			"limit_cents": limit,
		},
		fmt.Sprintf("daily cost budget exceeded for this %s (today: %d / %d cents)", scope, used, limit))
	return true
}
