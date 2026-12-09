package api

import (
	"context"
	"net/http"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type AdminRetentionInfo struct {
	Config            retentionConfig    `json:"config"`
	Defaults          retentionConfig    `json:"defaults"`
	SettingsCategory  string             `json:"settings_category"`
	IntervalMinutes   int                `json:"interval_minutes"`
	BatchLimit        int                `json:"batch_limit"`
	DatabaseAvailable bool               `json:"database_available"`
	LastRun           *retentionRunStats `json:"last_run"`
	Note              string             `json:"note"`
}

func (h *AdminHandler) GetRetentionInfo(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	cfg := loadRetentionConfig(ctx)
	info := AdminRetentionInfo{
		Config:            cfg,
		Defaults:          defaultRetentionConfig(),
		SettingsCategory:  settingsCategoryRetention,
		IntervalMinutes:   int(retentionInterval().Minutes()),
		BatchLimit:        retentionBatchLimit,
		DatabaseAvailable: db.Pool != nil,
		LastRun:           lastRetentionRun.Load(),
		Note: "只按时间删除：usage_events 按 created_at、分享按 expires_at/revoked_at、" +
			"检查点 CAS 由引擎 GC 按 retention_days 处理（引用集合读不到就不删）。" +
			"删除按批进行，恰好等于边界的行不算过期。",
	}
	OK(w, info)
}

func (h *AdminHandler) RunRetentionNow(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false, Error: "database unavailable",
		})
		return
	}
	var body struct {
		DryRun *bool `json:"dry_run"`
	}
	if r.ContentLength != 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	dryRun := true
	if body.DryRun != nil {
		dryRun = *body.DryRun
	}

	ctx, cancel := context.WithTimeout(r.Context(), retentionTimeout)
	defer cancel()
	cfg := loadRetentionConfig(ctx)
	stats := runRetentionCycle(ctx, cfg, dryRun)
	OK(w, stats)
}
