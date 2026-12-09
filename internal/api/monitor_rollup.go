package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	monitorRollupTick    = 30 * time.Second
	monitorRollupTimeout = 10 * time.Second

	monitorRollupLockKey int64 = 0x6d6f6e5f726f6c

	monitorRollupDefaultClass = "default"

	monitorHistoryMaxHours = 168
)

const (
	rollupAdvisoryLockSQL   = "SELECT pg_try_advisory_lock($1)"
	rollupAdvisoryUnlockSQL = "SELECT pg_advisory_unlock($1)"
)

const rollupUpsertSQL = `
INSERT INTO metrics_rollup_minute (ts_minute, route_class, count, errors, p95_ms, instance)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (ts_minute, route_class) DO UPDATE
SET count = EXCLUDED.count,
    errors = EXCLUDED.errors,
    p95_ms = EXCLUDED.p95_ms,
    instance = EXCLUDED.instance`

var errRollupNoPostgres = errors.New("postgres 未配置，metrics_rollup_minute 不落库")

const rollupInstanceMaxLen = 64

var (
	rollupInstanceOnce sync.Once
	rollupInstance     string
)

func rollupInstanceID() string {
	rollupInstanceOnce.Do(func() {
		host, err := os.Hostname()
		if err != nil {
			host = ""
		}
		rollupInstance = resolveRollupInstance(os.Getenv("CHIRON_INSTANCE_ID"), host, os.Getpid())
	})
	return rollupInstance
}

func resolveRollupInstance(explicit, host string, pid int) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return truncateInstance(v)
	}
	if host == "" {
		host = "unknown"
	}
	return truncateInstance(fmt.Sprintf("%s:%d", host, pid))
}

func truncateInstance(s string) string {
	if len(s) <= rollupInstanceMaxLen {
		return s
	}
	return textlimit.Bytes(s, rollupInstanceMaxLen)
}

var lastRolledMinute int64

type rollupSampler interface {
	SnapshotIntervalByClass(from, to time.Time) map[string]monitor.IntervalStats
}

type rollupWriterConn interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Release()
}

type rollupConnProvider interface {
	AcquireRollupConn(ctx context.Context) (rollupWriterConn, error)
}

type pgxRollupConns struct{}

func (pgxRollupConns) AcquireRollupConn(ctx context.Context) (rollupWriterConn, error) {
	if db.Pool == nil {
		return nil, errRollupNoPostgres
	}
	return db.Pool.Acquire(ctx)
}

var (
	rollupSamples rollupSampler      = monitor.RequestWindowStats
	rollupConns   rollupConnProvider = pgxRollupConns{}
)

func routeClassOf(path string) string {
	p := strings.Trim(strings.TrimSpace(path), "/")
	if p == "" {
		return "root"
	}
	parts := strings.Split(p, "/")
	class := sanitizeClassSegment(parts[0])
	if class == "" {
		return "other"
	}
	if class == "v1" && len(parts) >= 2 {
		if sub := sanitizeClassSegment(parts[1]); sub != "" {
			return "/v1/" + sub
		}
	}
	return "/" + class
}

func sanitizeClassSegment(seg string) string {
	var b strings.Builder
	for _, r := range seg {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		}
	}
	return b.String()
}

type rollupRow struct {
	Minute time.Time
	Class  string
	Count  int64
	Errors int64
	P95    *float64
}

func rollupRows(minute time.Time, byClass map[string]monitor.IntervalStats) []rollupRow {
	rows := make([]rollupRow, 0, len(byClass))
	for class, st := range byClass {
		if st.Count == 0 {
			continue
		}
		c := strings.TrimSpace(class)
		if c == "" {
			c = monitorRollupDefaultClass
		}
		row := rollupRow{Minute: minute, Class: c, Count: st.Count, Errors: st.Errors}
		if st.P95Ms > 0 {
			v := st.P95Ms
			row.P95 = &v
		}
		rows = append(rows, row)
	}
	return rows
}

func StartMonitorRollup(ctx context.Context) {
	if db.Pool == nil {
		slog.Debug("monitor rollup writer not started: postgres unavailable")
		return
	}
	go func() {
		ticker := time.NewTicker(monitorRollupTick)
		defer ticker.Stop()
		slog.Info("monitor rollup writer started",
			"tick", monitorRollupTick.String(), "table", "metrics_rollup_minute")
		for {
			select {
			case <-ctx.Done():
				slog.Info("monitor rollup writer stopped")
				return
			case <-ticker.C:
				runBackgroundCycle("monitor-rollup", func() {
					writeRollupMinute(ctx, time.Now())
				})
			}
		}
	}()
}

func writeRollupMinute(ctx context.Context, now time.Time) {
	minuteEnd := now.Truncate(time.Minute)
	minuteStart := minuteEnd.Add(-time.Minute)
	if minuteStart.Unix() <= lastRolledMinute {
		return
	}
	byClass := rollupSamples.SnapshotIntervalByClass(minuteStart, minuteEnd)
	rows := rollupRows(minuteStart, byClass)
	if len(rows) == 0 {
		lastRolledMinute = minuteStart.Unix()
		return
	}

	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), monitorRollupTimeout)
	defer cancel()

	conn, err := rollupConns.AcquireRollupConn(cctx)
	if err != nil {
		if !errors.Is(err, errRollupNoPostgres) {
			slog.Warn("monitor rollup: acquire connection failed", "error", err)
		}
		return
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(cctx, rollupAdvisoryLockSQL, monitorRollupLockKey).Scan(&locked); err != nil {
		slog.Warn("monitor rollup: advisory lock failed", "error", err)
		return
	}
	if !locked {
		lastRolledMinute = minuteStart.Unix()
		slog.Debug("monitor rollup skipped: another replica holds the advisory lock",
			"minute", minuteStart.Format(time.RFC3339))
		return
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), rollupAdvisoryUnlockSQL, monitorRollupLockKey); err != nil {
			slog.Debug("monitor rollup: unlock failed", "error", err)
		}
	}()

	instance := rollupInstanceID()
	var written int
	for _, row := range rows {
		if _, err := conn.Exec(cctx, rollupUpsertSQL,
			row.Minute, row.Class, row.Count, row.Errors, row.P95, instance); err != nil {
			slog.Warn("monitor rollup: upsert failed",
				"minute", row.Minute.Format(time.RFC3339), "route_class", row.Class, "error", err)
			return
		}
		written++
	}
	lastRolledMinute = minuteStart.Unix()
	slog.Debug("monitor rollup written",
		"minute", minuteStart.Format(time.RFC3339), "rows", written, "instance", instance)
}

type rollupWindowSplit struct {
	RollupFrom time.Time
	RollupTo   time.Time
	TailFrom   time.Time
	TailTo     time.Time
}

func splitRollupWindow(now time.Time, window time.Duration) rollupWindowSplit {
	if window <= 0 {
		window = 15 * time.Minute
	}
	rollupTo := now.Truncate(time.Minute)
	start := now.Add(-window)
	rollupFrom := start.Truncate(time.Minute)
	if rollupFrom.Before(start) {
		rollupFrom = rollupFrom.Add(time.Minute)
	}
	if rollupFrom.After(rollupTo) {
		rollupFrom = rollupTo
	}
	return rollupWindowSplit{
		RollupFrom: rollupFrom,
		RollupTo:   rollupTo,
		TailFrom:   rollupTo,
		TailTo:     now,
	}
}

type rollupRowSample struct {
	Minute   time.Time
	Class    string
	Count    int64
	Errors   int64
	P95Ms    float64
	Instance string
}

type rollupWindowAgg struct {
	Count     int64
	Errors    int64
	MaxP95    float64
	Rows      int64
	Instances int64
}

type monitorRollupReader interface {
	Rows(ctx context.Context, from, to time.Time) ([]rollupRowSample, error)
}

type pgRollupReader struct{}

func (pgRollupReader) Rows(ctx context.Context, from, to time.Time) ([]rollupRowSample, error) {
	if db.Pool == nil {
		return nil, errRollupNoPostgres
	}
	pgRows, err := db.Pool.Query(ctx, `
		SELECT ts_minute,
		       route_class,
		       count,
		       errors,
		       COALESCE(p95_ms, 0)::float8,
		       COALESCE(instance, '')
		  FROM metrics_rollup_minute
		 WHERE ts_minute >= $1 AND ts_minute < $2
		 ORDER BY ts_minute ASC`, from, to)
	if err != nil {
		return nil, err
	}
	defer pgRows.Close()

	out := make([]rollupRowSample, 0, 64)
	for pgRows.Next() {
		var row rollupRowSample
		if err := pgRows.Scan(&row.Minute, &row.Class, &row.Count, &row.Errors, &row.P95Ms, &row.Instance); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, pgRows.Err()
}

var rollupReads monitorRollupReader = pgRollupReader{}

func aggregateRollupRows(rows []rollupRowSample) rollupWindowAgg {
	agg := rollupWindowAgg{Rows: int64(len(rows))}
	instances := make(map[string]struct{}, 4)
	for _, row := range rows {
		agg.Count += row.Count
		agg.Errors += row.Errors
		if row.P95Ms > agg.MaxP95 {
			agg.MaxP95 = row.P95Ms
		}
		if inst := strings.TrimSpace(row.Instance); inst != "" {
			instances[inst] = struct{}{}
		}
	}
	agg.Instances = int64(len(instances))
	return agg
}

func aggregateRollupBuckets(rows []rollupRowSample, widthSeconds int) []monitor.WindowBucket {
	if widthSeconds <= 0 {
		widthSeconds = 300
	}
	width := int64(widthSeconds)
	type acc struct {
		bucket monitor.WindowBucket
	}
	byBucket := make(map[int64]*acc, 16)
	order := make([]int64, 0, 16)
	for _, row := range rows {
		key := row.Minute.Unix() / width * width
		a, ok := byBucket[key]
		if !ok {
			a = &acc{bucket: monitor.WindowBucket{At: time.Unix(key, 0).UTC()}}
			byBucket[key] = a
			order = append(order, key)
		}
		a.bucket.Count += row.Count
		a.bucket.Errors += row.Errors
		if row.P95Ms > a.bucket.P95Ms {
			a.bucket.P95Ms = row.P95Ms
		}
	}
	if len(order) == 0 {
		return nil
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := make([]monitor.WindowBucket, 0, len(order))
	for _, key := range order {
		out = append(out, byBucket[key].bucket)
	}
	return out
}

func mergeRollupWithTail(agg rollupWindowAgg, tail monitor.IntervalStats) monitor.IntervalStats {
	out := monitor.IntervalStats{
		Count:      agg.Count + tail.Count,
		Errors:     agg.Errors + tail.Errors,
		HasSamples: agg.Rows > 0 || tail.HasSamples,
	}
	if agg.MaxP95 > tail.P95Ms {
		out.P95Ms = agg.MaxP95
	} else {
		out.P95Ms = tail.P95Ms
	}
	return out
}

func queryRollupBuckets(ctx context.Context, from, to time.Time, widthSeconds int) ([]monitor.WindowBucket, error) {
	if db.Pool == nil {
		return nil, fmt.Errorf("postgres 未配置")
	}
	if widthSeconds <= 0 {
		widthSeconds = 300
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT to_timestamp(floor(extract(epoch FROM ts_minute) / $3) * $3) AS bucket_at,
		       SUM(count)::bigint,
		       SUM(errors)::bigint,
		       COALESCE(MAX(p95_ms), 0)::float8
		  FROM metrics_rollup_minute
		 WHERE ts_minute >= $1 AND ts_minute < $2
		 GROUP BY bucket_at
		 ORDER BY bucket_at`, from, to, widthSeconds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]monitor.WindowBucket, 0, 32)
	for rows.Next() {
		var (
			at     time.Time
			count  int64
			errs   int64
			p95    float64
			bucket monitor.WindowBucket
		)
		if err := rows.Scan(&at, &count, &errs, &p95); err != nil {
			return nil, err
		}
		bucket = monitor.WindowBucket{At: at.UTC(), Count: count, Errors: errs, P95Ms: p95}
		out = append(out, bucket)
	}
	return out, rows.Err()
}

func bucketWidthSeconds(window time.Duration, bucketCount int) int {
	if bucketCount <= 0 {
		bucketCount = 24
	}
	w := int(window.Seconds()) / bucketCount
	if w <= 0 {
		w = 1
	}
	return w
}

func appendTailBucket(buckets []monitor.WindowBucket, at time.Time, tail monitor.IntervalStats) []monitor.WindowBucket {
	if !tail.HasSamples {
		return buckets
	}
	merged := monitor.WindowBucket{At: at, Count: tail.Count, Errors: tail.Errors, P95Ms: tail.P95Ms}
	for i := range buckets {
		if buckets[i].At.Equal(at) {
			buckets[i].Count += merged.Count
			buckets[i].Errors += merged.Errors
			if merged.P95Ms > buckets[i].P95Ms {
				buckets[i].P95Ms = merged.P95Ms
			}
			return buckets
		}
	}
	return append(buckets, merged)
}

type MonitorHistoryPoint struct {
	At     time.Time `json:"at"`
	Count  int64     `json:"count"`
	Errors int64     `json:"errors"`
	P95Ms  *float64  `json:"p95_ms"`
}

type MonitorHistory struct {
	GeneratedAt time.Time               `json:"generated_at"`
	From        time.Time               `json:"from"`
	To          time.Time               `json:"to"`
	Hours       int                     `json:"hours"`
	StepSeconds int                     `json:"step_seconds"`
	Status      string                  `json:"status"`
	Sources     []string                `json:"sources"`
	Errors      []MonitorComponentError `json:"errors"`
	Points      []MonitorHistoryPoint   `json:"points"`
	TotalCount  int64                   `json:"total_count"`
	TotalErrors int64                   `json:"total_errors"`
	Note        string                  `json:"note,omitempty"`
}

func (h *AdminHandler) GetMonitorHistory(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if raw := strings.TrimSpace(r.URL.Query().Get("hours")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			BadRequest(w, "invalid hours: must be a positive integer")
			return
		}
		if n > monitorHistoryMaxHours {
			n = monitorHistoryMaxHours
		}
		hours = n
	}
	step := 300
	if hours <= 1 {
		step = 60
	} else if hours > 24 {
		step = 1800
	}

	now := time.Now().UTC()
	from := now.Add(-time.Duration(hours) * time.Hour)
	to := now
	from = from.Truncate(time.Duration(step) * time.Second)
	to = to.Truncate(time.Duration(step) * time.Second)

	out := MonitorHistory{
		GeneratedAt: now,
		From:        from,
		To:          to,
		Hours:       hours,
		StepSeconds: step,
		Status:      monitorStatusOK,
		Sources:     []string{"postgres metrics_rollup_minute（分钟聚合，多副本合计）"},
		Errors:      []MonitorComponentError{},
		Points:      []MonitorHistoryPoint{},
		Note:        "每个点是窗口内该桶的 count/errors 合计与分钟 p95 的最大值（分位数不可加，取最大是保守近似）。进程停机期间的分钟不会补写，趋势上表现为空洞。",
	}
	if db.Pool == nil {
		out.Status = monitorStatusUnavailable
		out.Errors = append(out.Errors, MonitorComponentError{
			Component: "postgres", Message: "数据库未配置，历史趋势不可用",
		})
		OK(w, out)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	buckets, err := queryRollupBuckets(ctx, from, to, step)
	if err != nil {
		out.Status = monitorStatusUnavailable
		out.Errors = append(out.Errors, MonitorComponentError{
			Component: "postgres", Message: "查询 metrics_rollup_minute 失败: " + err.Error(),
		})
		OK(w, out)
		return
	}
	for _, b := range buckets {
		var p95 *float64
		if b.P95Ms > 0 {
			v := b.P95Ms
			p95 = &v
		}
		out.Points = append(out.Points, MonitorHistoryPoint{
			At: b.At, Count: b.Count, Errors: b.Errors, P95Ms: p95,
		})
		out.TotalCount += b.Count
		out.TotalErrors += b.Errors
	}
	if len(out.Points) == 0 {
		out.Status = monitorStatusPartial
		out.Errors = append(out.Errors, MonitorComponentError{
			Component: "metrics_rollup_minute",
			Message:   "窗口内没有任何 rollup 行（落库循环可能尚未跑满一分钟，或进程刚启动）",
		})
	}
	OK(w, out)
}
