package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

const (
	checkpointGcIntervalDefault = 24 * time.Hour
	checkpointGcTimeout         = 10 * time.Minute
	checkpointGcRootsLimit      = 200
	checkpointGcEnvInterval     = "CHIRON_CHECKPOINT_GC_INTERVAL_HOURS"
)

func checkpointGcInterval() (time.Duration, bool) {
	raw := strings.TrimSpace(os.Getenv(checkpointGcEnvInterval))
	if raw == "" {
		return checkpointGcIntervalDefault, true
	}
	switch strings.ToLower(raw) {
	case "0", "off", "false", "no", "disabled", "none":
		return 0, false
	}
	hours, err := strconv.ParseFloat(raw, 64)
	if err != nil || hours <= 0 {
		slog.Warn("invalid checkpoint gc interval; falling back to default",
			"env", checkpointGcEnvInterval, "value", raw,
			"default_hours", int(checkpointGcIntervalDefault.Hours()))
		return checkpointGcIntervalDefault, true
	}
	return time.Duration(hours * float64(time.Hour)), true
}

var postCheckpointGc = func(
	ctx context.Context, python *engine.PythonClient, payload map[string]interface{}, out *map[string]interface{},
) error {
	return python.PostJSON(ctx, "/v1/internal/checkpoints/gc", payload, out)
}

func checkpointGcOnce(
	ctx context.Context, python *engine.PythonClient,
) (map[string]interface{}, error) {
	if python == nil {
		return nil, errors.New("python engine client unavailable")
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkpointGcTimeout)
	defer cancel()

	roots, err := checkpointGcRoots(cctx, "")
	if err != nil {
		slog.Warn("checkpoint gc: workspace roots unavailable, continuing with empty root list",
			"error", err)
		roots = nil
	}

	retentionDays := loadRetentionConfig(cctx).CheckpointDays
	payload := map[string]interface{}{
		"roots":          roots,
		"retention_days": retentionDays,
		"dry_run":        false,
		"prune_refs":     true,
	}
	var result map[string]interface{}
	if err := postCheckpointGc(cctx, python, payload, &result); err != nil {
		return nil, err
	}
	if result == nil {
		result = map[string]interface{}{}
	}
	return result, nil
}

func checkpointGcRound(ctx context.Context, python *engine.PythonClient) {
	result, err := checkpointGcOnce(ctx, python)
	if err != nil {
		slog.Warn("checkpoint gc round failed; next round will retry", "error", err)
		return
	}
	slog.Info("checkpoint gc round done",
		"deleted", intOf(result["deleted"]),
		"freed_bytes", intOf(result["freed_bytes"]),
		"expired", intOf(result["expired"]),
		"orphan", intOf(result["orphan"]),
		"kept_young", intOf(result["kept_young"]),
		"referenced", intOf(result["referenced"]),
		"store_files", intOf(result["store_files"]),
		"store_bytes", intOf(result["store_bytes"]),
		"refs", intOf(result["refs"]),
		"retention_days", intOf(result["retention_days"]))
}

func StartCheckpointGcScheduler(ctx context.Context, python *engine.PythonClient) {
	interval, enabled := checkpointGcInterval()
	if !enabled {
		slog.Info("checkpoint gc scheduler disabled by env", "env", checkpointGcEnvInterval)
		return
	}
	if python == nil {
		slog.Info("checkpoint gc scheduler skipped: python engine client unavailable")
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		slog.Info("checkpoint gc scheduler started",
			"interval_hours", interval.Hours(),
			"retention_days", "configured per round")
		for {
			select {
			case <-ctx.Done():
				slog.Info("checkpoint gc scheduler stopped")
				return
			case <-ticker.C:
				runBackgroundCycle("checkpoint-gc", func() { checkpointGcRound(ctx, python) })
			}
		}
	}()
}

func checkpointGcRoots(ctx context.Context, workspaceID string) ([]string, error) {
	if db.GlobalDBManager == nil {
		return nil, nil
	}
	roots := make([]string, 0, 8)
	if wsID := strings.TrimSpace(workspaceID); wsID != "" {
		row, err := db.GlobalDBManager.FetchOne(ctx,
			`SELECT COALESCE(root_path,'') AS root_path FROM session_map_workspaces WHERE id = $1`,
			wsID)
		if err != nil {
			return nil, err
		}
		if row != nil {
			if root := strings.TrimSpace(stringOf(row["root_path"])); root != "" {
				roots = append(roots, root)
			}
		}
		return roots, nil
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT DISTINCT root_path FROM session_map_workspaces
		  WHERE COALESCE(root_path,'') <> ''
		  LIMIT $1`, checkpointGcRootsLimit)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if root := strings.TrimSpace(stringOf(row["root_path"])); root != "" {
			roots = append(roots, root)
		}
	}
	return roots, nil
}
