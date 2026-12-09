package api

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

const (
	retentionIntervalDefault = time.Hour
	turnRetentionDaysDefault = 90
	retentionTimeout         = 2 * time.Minute
	retentionLockTTL         = 15 * time.Minute

	settingsCategoryRetention = "retention"

	retentionUsageDaysDefault      = 180
	retentionShareDaysDefault      = 90
	retentionCheckpointDaysDefault = 90

	retentionBatchLimit = 5000
	retentionMaxBatches = 200
	retentionMaxDays    = 3650
)

type retentionConfig struct {
	UsageDays      int `json:"usage_days"`
	ShareDays      int `json:"share_days"`
	CheckpointDays int `json:"checkpoint_days"`
}

func defaultRetentionConfig() retentionConfig {
	return retentionConfig{
		UsageDays:      retentionUsageDaysDefault,
		ShareDays:      retentionShareDaysDefault,
		CheckpointDays: retentionCheckpointDaysDefault,
	}
}

func (c retentionConfig) normalize() retentionConfig {
	d := defaultRetentionConfig()
	clamp := func(v, def int) int {
		if v <= 0 {
			return def
		}
		if v > retentionMaxDays {
			return retentionMaxDays
		}
		return v
	}
	return retentionConfig{
		UsageDays:      clamp(c.UsageDays, d.UsageDays),
		ShareDays:      clamp(c.ShareDays, d.ShareDays),
		CheckpointDays: clamp(c.CheckpointDays, d.CheckpointDays),
	}
}

func loadRetentionConfig(ctx context.Context) retentionConfig {
	cfg := defaultRetentionConfig()
	if db.Pool == nil {
		return cfg
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT key, (value #>> '{}') AS raw FROM system_settings WHERE category = $1`,
		settingsCategoryRetention)
	if err != nil {
		slog.Debug("retention config load failed, using defaults", "error", err)
		return cfg
	}
	defer rows.Close()
	for rows.Next() {
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			continue
		}
		switch key {
		case "usage_days":
			cfg.UsageDays = n
		case "share_days":
			cfg.ShareDays = n
		case "checkpoint_days":
			cfg.CheckpointDays = n
		}
	}
	return cfg.normalize()
}

type retentionExecutor interface {
	CountBefore(ctx context.Context, cutoff time.Time) (int64, error)
	DeleteBatchBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

type sqlRetentionTable struct {
	name      string
	countSQL  string
	deleteSQL string
}

func (t *sqlRetentionTable) CountBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	if db.Pool == nil {
		return 0, fmt.Errorf("postgres 未配置")
	}
	var n int64
	err := db.Pool.QueryRow(ctx, t.countSQL, cutoff).Scan(&n)
	return n, err
}

func (t *sqlRetentionTable) DeleteBatchBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if db.Pool == nil {
		return 0, fmt.Errorf("postgres 未配置")
	}
	tag, err := db.Pool.Exec(ctx, t.deleteSQL, cutoff, limit)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func usageEventsRetentionTable() *sqlRetentionTable {
	return &sqlRetentionTable{
		name: "usage_events",
		countSQL: `SELECT COUNT(*) FROM usage_events
		            WHERE created_at < $1`,
		deleteSQL: `DELETE FROM usage_events
		             WHERE id IN (SELECT id FROM usage_events
		                           WHERE created_at < $1
		                           ORDER BY created_at
		                           LIMIT $2)`,
	}
}

func conversationSharesRetentionTable() *sqlRetentionTable {
	const predicate = `((expires_at IS NOT NULL AND expires_at < $1)
	                     OR (revoked_at IS NOT NULL AND revoked_at < $1))`
	return &sqlRetentionTable{
		name:     "conversation_shares",
		countSQL: `SELECT COUNT(*) FROM conversation_shares WHERE ` + predicate,
		deleteSQL: `DELETE FROM conversation_shares WHERE id IN (` +
			`SELECT id FROM conversation_shares WHERE ` + predicate +
			` ORDER BY COALESCE(revoked_at, expires_at) LIMIT $2)`,
	}
}

type retentionTaskStats struct {
	Table     string    `json:"table"`
	Cutoff    time.Time `json:"cutoff"`
	Deleted   int64     `json:"deleted"`
	Matched   int64     `json:"matched,omitempty"`
	Batches   int       `json:"batches"`
	DryRun    bool      `json:"dry_run"`
	Truncated bool      `json:"truncated,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func runRetentionPurge(
	ctx context.Context,
	table retentionExecutor,
	name string,
	cutoff time.Time,
	batchLimit int,
	dryRun bool,
) retentionTaskStats {
	stats := retentionTaskStats{Table: name, Cutoff: cutoff.UTC(), DryRun: dryRun}
	if batchLimit <= 0 {
		batchLimit = retentionBatchLimit
	}
	if dryRun {
		n, err := table.CountBefore(ctx, cutoff)
		if err != nil {
			stats.Error = err.Error()
			return stats
		}
		stats.Matched = n
		return stats
	}
	for i := 0; i < retentionMaxBatches; i++ {
		n, err := table.DeleteBatchBefore(ctx, cutoff, batchLimit)
		if err != nil {
			stats.Error = err.Error()
			return stats
		}
		stats.Deleted += n
		stats.Batches++
		if n < int64(batchLimit) {
			return stats
		}
	}
	stats.Truncated = true
	return stats
}

type checkpointGcStats struct {
	RetentionDays int    `json:"retention_days"`
	DryRun        bool   `json:"dry_run"`
	Roots         int    `json:"roots"`
	Deleted       int64  `json:"deleted"`
	FreedBytes    int64  `json:"freed_bytes"`
	Expired       int64  `json:"expired"`
	Orphan        int64  `json:"orphan"`
	KeptYoung     int64  `json:"kept_young"`
	Error         string `json:"error,omitempty"`
}

func retentionGcRoots(ctx context.Context) []string {
	roots := make([]string, 0, 8)
	if db.Pool == nil {
		return roots
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT DISTINCT root_path FROM session_map_workspaces
		  WHERE COALESCE(root_path, '') <> ''
		  LIMIT 200`)
	if err != nil {
		slog.Warn("retention: checkpoint roots lookup failed", "error", err)
		return roots
	}
	defer rows.Close()
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			continue
		}
		roots = append(roots, root)
	}
	return roots
}

func runCheckpointRetention(ctx context.Context, python *engine.PythonClient, days int) checkpointGcStats {
	stats := checkpointGcStats{RetentionDays: days, DryRun: false}
	if python == nil {
		stats.Error = "python engine 未配置"
		return stats
	}
	roots := retentionGcRoots(ctx)
	stats.Roots = len(roots)
	payload := map[string]interface{}{
		"roots":          roots,
		"retention_days": days,
		"dry_run":        false,
		"prune_refs":     true,
	}
	var result map[string]interface{}
	if err := python.PostJSON(ctx, "/v1/internal/checkpoints/gc", payload, &result); err != nil {
		stats.Error = err.Error()
		return stats
	}
	stats.Deleted = int64(intOf(result["deleted"]))
	stats.FreedBytes = int64(intOf(result["freed_bytes"]))
	stats.Expired = int64(intOf(result["expired"]))
	stats.Orphan = int64(intOf(result["orphan"]))
	stats.KeptYoung = int64(intOf(result["kept_young"]))
	if failed, ok := result["failed"].([]interface{}); ok && len(failed) > 0 {
		stats.Error = fmt.Sprintf("%d 个分片删除失败（详见引擎日志）", len(failed))
	}
	return stats
}

type retentionRunStats struct {
	RunAt        time.Time            `json:"run_at"`
	DurationMs   float64              `json:"duration_ms"`
	DryRun       bool                 `json:"dry_run"`
	Config       retentionConfig      `json:"config"`
	Tasks        []retentionTaskStats `json:"tasks"`
	Checkpoint   *checkpointGcStats   `json:"checkpoint,omitempty"`
	TotalDeleted int64                `json:"total_deleted"`
}

var lastRetentionRun atomic.Pointer[retentionRunStats]

var retentionPythonClient atomic.Pointer[engine.PythonClient]

func runRetentionCycle(ctx context.Context, cfg retentionConfig, dryRun bool) retentionRunStats {
	cfg = cfg.normalize()
	started := time.Now()
	now := started.UTC()
	out := retentionRunStats{
		RunAt:  now,
		DryRun: dryRun,
		Config: cfg,
		Tasks:  make([]retentionTaskStats, 0, 3),
	}

	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), retentionTimeout)
	defer cancel()

	usageCutoff := now.AddDate(0, 0, -cfg.UsageDays)
	shareCutoff := now.AddDate(0, 0, -cfg.ShareDays)

	usage := runRetentionPurge(cctx, usageEventsRetentionTable(), "usage_events",
		usageCutoff, retentionBatchLimit, dryRun)
	shares := runRetentionPurge(cctx, conversationSharesRetentionTable(), "conversation_shares",
		shareCutoff, retentionBatchLimit, dryRun)

	python := retentionPythonClient.Load()
	var cpStats checkpointGcStats
	if dryRun {
		cpStats = runCheckpointRetentionDryRun(cctx, python, cfg.CheckpointDays)
	} else {
		cpStats = runCheckpointRetention(cctx, python, cfg.CheckpointDays)
	}

	out.Tasks = append(out.Tasks, usage, shares)
	for _, t := range out.Tasks {
		out.TotalDeleted += t.Deleted
	}
	out.Checkpoint = &cpStats
	out.TotalDeleted += cpStats.Deleted
	out.DurationMs = round2(float64(time.Since(started).Microseconds()) / 1000)
	lastRetentionRun.Store(&out)

	slog.Info("retention cycle done",
		"dry_run", dryRun,
		"usage_days", cfg.UsageDays, "share_days", cfg.ShareDays,
		"checkpoint_days", cfg.CheckpointDays,
		"usage_deleted", usage.Deleted, "usage_matched", usage.Matched,
		"shares_deleted", shares.Deleted, "shares_matched", shares.Matched,
		"checkpoint_deleted", cpStats.Deleted, "checkpoint_freed_bytes", cpStats.FreedBytes,
		"total_deleted", out.TotalDeleted, "duration_ms", out.DurationMs)
	return out
}

func runCheckpointRetentionDryRun(ctx context.Context, python *engine.PythonClient, days int) checkpointGcStats {
	stats := checkpointGcStats{RetentionDays: days, DryRun: true}
	if python == nil {
		stats.Error = "python engine 未配置"
		return stats
	}
	roots := retentionGcRoots(ctx)
	stats.Roots = len(roots)
	payload := map[string]interface{}{
		"roots":          roots,
		"retention_days": days,
		"dry_run":        true,
	}
	var result map[string]interface{}
	if err := python.PostJSON(ctx, "/v1/internal/checkpoints/gc", payload, &result); err != nil {
		stats.Error = err.Error()
		return stats
	}
	stats.Deleted = int64(intOf(result["deleted"]))
	stats.FreedBytes = int64(intOf(result["freed_bytes"]))
	stats.Expired = int64(intOf(result["expired"]))
	stats.Orphan = int64(intOf(result["orphan"]))
	stats.KeptYoung = int64(intOf(result["kept_young"]))
	return stats
}

var retentionLockKey = db.RedisKey("retention:lock")

const retentionLockAcquireLua = `
if redis.call('SET', KEYS[1], ARGV[1], 'NX', 'EX', ARGV[2]) then
  return 1
end
return 0
`

func tryAcquireRetentionLock(ctx context.Context) (release func(), ok bool) {
	if db.Redis == nil {
		return func() {}, true
	}
	res := db.Redis.Eval(ctx, retentionLockAcquireLua,
		[]string{retentionLockKey}, "1", int(retentionLockTTL.Seconds()))
	if err := res.Err(); err != nil {
		slog.Debug("retention lock acquire failed, skipping this round", "error", err)
		return nil, false
	}
	if n, err := res.Int(); err != nil || n != 1 {
		return nil, false
	}
	return func() {
		_ = db.Redis.Del(context.Background(), retentionLockKey).Err()
	}, true
}

func StartRetentionCleaner(ctx context.Context, python *engine.PythonClient) {
	if python != nil {
		retentionPythonClient.Store(python)
	}
	if db.Pool == nil {
		slog.Debug("retention cleaner not started: postgres unavailable")
		return
	}
	interval := retentionInterval()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		slog.Info("retention cleaner started",
			"interval_minutes", int(interval.Minutes()),
			"tables", "turns, usage_events, conversation_shares, checkpoints")
		for {
			select {
			case <-ctx.Done():
				slog.Info("retention cleaner stopped")
				return
			case <-ticker.C:
				release, ok := tryAcquireRetentionLock(ctx)
				if !ok {
					slog.Debug("retention cycle skipped: another instance is running it")
					continue
				}
				runBackgroundCycle("retention", func() {
					purgeTurns(ctx)
					cfg := loadRetentionConfig(ctx)
					runRetentionCycle(ctx, cfg, false)
				})
				release()
			}
		}
	}()
}

func retentionInterval() time.Duration {
	if v := os.Getenv("RETENTION_INTERVAL_HOURS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Hour
		}
	}
	return retentionIntervalDefault
}

func turnRetentionDays() int {
	if v := os.Getenv("TURN_RETENTION_DAYS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return turnRetentionDaysDefault
}

func purgeTurns(ctx context.Context) {
	days := turnRetentionDays()
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), retentionTimeout)
	defer cancel()
	tag, err := db.Pool.Exec(cctx,
		`DELETE FROM turns
		 WHERE status <> 'running'
		   AND created_at < ((NOW() - make_interval(days => $1))::text)`,
		days)
	if err != nil {
		slog.Warn("turn retention purge failed", "retention_days", days, "error", err)
		return
	}
	if n := tag.RowsAffected(); n > 0 {
		slog.Info("turn retention purge done", "removed", n, "retention_days", days)
	}
}
