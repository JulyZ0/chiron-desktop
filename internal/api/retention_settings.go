package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

func retentionTightenConfirmRequired(oldCfg, newCfg retentionConfig) bool {
	return newCfg.UsageDays < oldCfg.UsageDays ||
		newCfg.ShareDays < oldCfg.ShareDays ||
		newCfg.CheckpointDays < oldCfg.CheckpointDays
}

type retentionChange struct {
	Field     string `json:"field"`
	Old       int    `json:"old"`
	New       int    `json:"new"`
	Tightened bool   `json:"tightened"`
}

func retentionChanges(oldCfg, newCfg retentionConfig) []retentionChange {
	changes := []retentionChange{
		{Field: "usage_days", Old: oldCfg.UsageDays, New: newCfg.UsageDays,
			Tightened: newCfg.UsageDays < oldCfg.UsageDays},
		{Field: "share_days", Old: oldCfg.ShareDays, New: newCfg.ShareDays,
			Tightened: newCfg.ShareDays < oldCfg.ShareDays},
		{Field: "checkpoint_days", Old: oldCfg.CheckpointDays, New: newCfg.CheckpointDays,
			Tightened: newCfg.CheckpointDays < oldCfg.CheckpointDays},
	}
	out := make([]retentionChange, 0, len(changes))
	for _, c := range changes {
		if c.Old != c.New {
			out = append(out, c)
		}
	}
	return out
}

func retentionConfigFromBody(body map[string]interface{}) (retentionConfig, error) {
	cur := defaultRetentionConfig()
	out := cur
	for _, field := range []struct {
		key string
		dst *int
	}{
		{"usage_days", &out.UsageDays},
		{"share_days", &out.ShareDays},
		{"checkpoint_days", &out.CheckpointDays},
	} {
		raw, ok := body[field.key]
		if !ok {
			continue
		}
		n, ok := raw.(float64)
		if !ok {
			return out, fmt.Errorf("%s 必须是数字", field.key)
		}
		v := int(n)
		if v < 1 || v > retentionMaxDays {
			return out, fmt.Errorf("%s 必须在 1–%d 之间（收到 %d）", field.key, retentionMaxDays, v)
		}
		*field.dst = v
	}
	return out, nil
}

func retentionImpact(ctx context.Context, cfg retentionConfig, nowTime func() int64) map[string]int64 {
	out := map[string]int64{"usage_events": -1, "conversation_shares": -1, "checkpoints": -1}
	if db.GlobalDBManager == nil {
		return out
	}
	day := int64(86400)
	now := nowTime()
	countBefore := func(table string, days int, extra string) int64 {
		cutoff := now - int64(days)*day
		q := `SELECT COUNT(*) AS n FROM ` + table + ` WHERE created_at < to_timestamp($1)` + extra
		row, err := db.GlobalDBManager.FetchOne(ctx, q, cutoff)
		if err != nil || row == nil {
			return -1
		}
		return int64(intOf(row["n"]))
	}
	out["usage_events"] = countBefore("usage_events", cfg.UsageDays, "")
	out["conversation_shares"] = countBefore(
		"conversation_shares", cfg.ShareDays,
		" AND (expires_at IS NOT NULL AND expires_at < NOW() OR revoked_at IS NOT NULL)",
	)
	out["checkpoints"] = -1
	return out
}

func (h *AdminHandler) RetentionPreviewHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Config map[string]interface{} `json:"config"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Config == nil {
		BadRequest(w, "config is required")
		return
	}
	proposed, err := retentionConfigFromBody(body.Config)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	ctx := r.Context()
	current := loadRetentionConfig(ctx)
	changes := retentionChanges(current, proposed)
	OK(w, map[string]interface{}{
		"current":           current,
		"proposed":          proposed,
		"changes":           changes,
		"requires_confirm":  retentionTightenConfirmRequired(current, proposed),
		"impact":            retentionImpact(ctx, proposed, func() int64 { return time.Now().Unix() }),
		"max_days":          retentionMaxDays,
		"reason_required":   retentionTightenConfirmRequired(current, proposed),
		"changes_effective": "下一轮清理（每小时）",
	})
}

func validateRetentionSave(ctx context.Context, cfg map[string]interface{}) (retentionConfig, error) {
	proposed, err := retentionConfigFromBody(cfg)
	if err != nil {
		return proposed, err
	}
	current := loadRetentionConfig(ctx)
	if !retentionTightenConfirmRequired(current, proposed) {
		return proposed, nil
	}
	confirmed, _ := cfg["confirm"].(bool)
	reason := strings.TrimSpace(strFromValue(cfg["reason"]))
	if !confirmed {
		changes := retentionChanges(current, proposed)
		parts := make([]string, 0, len(changes))
		for _, c := range changes {
			if c.Tightened {
				parts = append(parts, fmt.Sprintf("%s %d→%d", c.Field, c.Old, c.New))
			}
		}
		return proposed, fmt.Errorf(
			"收紧保留期会删除历史数据，需显式确认（confirm=true）并给出原因：%s",
			strings.Join(parts, "、"),
		)
	}
	if reason == "" {
		return proposed, fmt.Errorf("收紧保留期必须填写原因（reason）")
	}
	if len(reason) > 200 {
		return proposed, fmt.Errorf("原因过长（≤200 字符）")
	}
	return proposed, nil
}

func auditRetentionChange(ctx context.Context, claims interface{ GetID() string }, oldCfg, newCfg retentionConfig, reason, ip string) {
	_ = claims
	if db.GlobalDBManager == nil {
		return
	}
	changes := retentionChanges(oldCfg, newCfg)
	if len(changes) == 0 {
		return
	}
	detail := make([]string, 0, len(changes))
	for _, c := range changes {
		detail = append(detail, fmt.Sprintf("%s %d→%d", c.Field, c.Old, c.New))
	}
	db.AuditLog(ctx, "", 0, "admin.retention_update", "system_settings/retention",
		strings.Join(detail, "; ")+"; reason="+reason, ip, map[string]interface{}{
			"old": map[string]int{
				"usage_days":      oldCfg.UsageDays,
				"share_days":      oldCfg.ShareDays,
				"checkpoint_days": oldCfg.CheckpointDays,
			},
			"new": map[string]int{
				"usage_days":      newCfg.UsageDays,
				"share_days":      newCfg.ShareDays,
				"checkpoint_days": newCfg.CheckpointDays,
			},
			"reason": reason,
		})
}
