package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrDatabaseNotAvailable = errors.New("database not available")

type DBManager struct {
	mu               sync.RWMutex
	lastTuneTime     time.Time
	tuneInterval     time.Duration
	minConns         int32
	maxConns         int32
	autoTunerRunning bool
}

func NewDBManager() *DBManager {
	return &DBManager{}
}

func (m *DBManager) GetPool() (*pgxpool.Pool, error) {
	PoolMu.RLock()
	p := Pool
	PoolMu.RUnlock()
	if p == nil {
		return nil, ErrDatabaseNotAvailable
	}
	return p, nil
}

func (m *DBManager) GetReadPool() (*pgxpool.Pool, error) {
	PoolMu.RLock()
	p := Pool
	PoolMu.RUnlock()
	if Router != nil {
		pool := Router.Read()
		if pool == nil {
			return nil, ErrDatabaseNotAvailable
		}
		return pool, nil
	}
	if p == nil {
		return nil, ErrDatabaseNotAvailable
	}
	return p, nil
}

const defaultDBOpTimeout = 30 * time.Second

func dbOpContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultDBOpTimeout)
}

type cancelOnCloseRows struct {
	pgx.Rows
	cancel context.CancelFunc
}

func (r *cancelOnCloseRows) Close() {
	r.Rows.Close()
	r.cancel()
}

type cancelOnScanRow struct {
	pgx.Row
	cancel context.CancelFunc
}

func (r *cancelOnScanRow) Scan(dest ...any) error {
	defer r.cancel()
	return r.Row.Scan(dest...)
}

func (m *DBManager) Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	pool, err := m.GetReadPool()
	if err != nil {
		return nil, fmt.Errorf("db manager: %w", err)
	}
	ctx, cancel := dbOpContext(ctx)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		cancel()
		return nil, err
	}
	return &cancelOnCloseRows{Rows: rows, cancel: cancel}, nil
}

func (m *DBManager) QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row {
	pool, err := m.GetReadPool()
	if err != nil {
		return errorRow{err: err}
	}
	ctx, cancel := dbOpContext(ctx)
	return &cancelOnScanRow{Row: pool.QueryRow(ctx, sql, args...), cancel: cancel}
}

func (m *DBManager) Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	pool, err := m.GetPool()
	if err != nil {
		return pgconn.CommandTag{}, fmt.Errorf("db manager: %w", err)
	}
	ctx, cancel := dbOpContext(ctx)
	defer cancel()
	return pool.Exec(ctx, sql, args...)
}

func (m *DBManager) Begin(ctx context.Context) (pgx.Tx, error) {
	pool, err := m.GetPool()
	if err != nil {
		return nil, fmt.Errorf("db manager: %w", err)
	}
	return pool.Begin(ctx)
}

func (m *DBManager) Ping(ctx context.Context) error {
	pool, err := m.GetPool()
	if err != nil {
		return err
	}
	return pool.Ping(ctx)
}

func (m *DBManager) IsAvailable() bool {
	PoolMu.RLock()
	p := Pool
	PoolMu.RUnlock()
	return p != nil
}

func (m *DBManager) FetchOne(ctx context.Context, sql string, args ...interface{}) (map[string]interface{}, error) {
	pool, err := m.GetReadPool()
	if err != nil {
		return nil, fmt.Errorf("db manager: %w", err)
	}

	ctx, cancel := dbOpContext(ctx)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()
	defer cancel()

	if !rows.Next() {
		return nil, nil
	}

	columns := rows.FieldDescriptions()
	values := make([]interface{}, len(columns))
	valuePtrs := make([]interface{}, len(columns))
	for i := range values {
		valuePtrs[i] = &values[i]
	}

	if err := rows.Scan(valuePtrs...); err != nil {
		return nil, fmt.Errorf("scan failed: %w", err)
	}

	result := make(map[string]interface{})
	if err := scanIntoRow(columns, values, result); err != nil {
		return nil, err
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return result, nil
}

func scanIntoRow(columns []pgconn.FieldDescription, values []interface{}, row map[string]interface{}) error {
	for i, col := range columns {
		if _, exists := row[col.Name]; exists {
			return fmt.Errorf(
				"scan failed: duplicate column name %q in result set — "+
					"give the expression an alias (e.g. `COALESCE(x,'') AS x`)",
				col.Name,
			)
		}
		row[col.Name] = values[i]
	}
	return nil
}

func (m *DBManager) FetchAll(ctx context.Context, sql string, args ...interface{}) ([]map[string]interface{}, error) {
	pool, err := m.GetReadPool()
	if err != nil {
		return nil, fmt.Errorf("db manager: %w", err)
	}

	ctx, cancel := dbOpContext(ctx)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()
	defer cancel()

	var results []map[string]interface{}
	columns := rows.FieldDescriptions()

	for rows.Next() {
		values := make([]interface{}, len(columns))
		valuePtrs := make([]interface{}, len(columns))
		for i := range values {
			valuePtrs[i] = &values[i]
		}

		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}

		row := make(map[string]interface{})
		if err := scanIntoRow(columns, values, row); err != nil {
			return nil, err
		}
		results = append(results, row)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return results, nil
}

func (m *DBManager) Execute(ctx context.Context, sql string, args ...interface{}) (int64, error) {
	pool, err := m.GetPool()
	if err != nil {
		return 0, fmt.Errorf("db manager: %w", err)
	}

	ctx, cancel := dbOpContext(ctx)
	defer cancel()
	tag, err := pool.Exec(ctx, sql, args...)
	if err != nil {
		return 0, fmt.Errorf("exec failed: %w", err)
	}

	return tag.RowsAffected(), nil
}

func (m *DBManager) BatchExecute(ctx context.Context, queries []string) error {
	pool, err := m.GetPool()
	if err != nil {
		return fmt.Errorf("db manager: %w", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction failed: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, query := range queries {
		if _, err := tx.Exec(ctx, query); err != nil {
			return fmt.Errorf("batch exec failed: %w", err)
		}
	}

	return tx.Commit(ctx)
}

func (m *DBManager) HealthCheck(ctx context.Context) map[string]interface{} {
	result := map[string]interface{}{
		"available": m.IsAvailable(),
		"timestamp": time.Now().Unix(),
	}

	if !m.IsAvailable() {
		return result
	}

	pool, _ := m.GetPool()
	if pool != nil {
		stats := pool.Stat()
		result["stats"] = map[string]interface{}{
			"total_conns":      stats.TotalConns(),
			"idle_conns":       stats.IdleConns(),
			"acquired_conns":   stats.AcquiredConns(),
			"empty_acquire":    stats.EmptyAcquireCount(),
			"acquire_duration": stats.AcquireDuration().Milliseconds(),
		}

		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err := pool.Ping(pingCtx)
		result["ping_ok"] = err == nil
		if err != nil {
			result["ping_error"] = "database ping failed"
		}
	}

	return result
}

type errorRow struct {
	err error
}

func (r errorRow) Scan(dest ...interface{}) error {
	return r.err
}

var GlobalDBManager = NewDBManager()

type TxFunc func(tx pgx.Tx) error

func (m *DBManager) WithTransaction(ctx context.Context, fn TxFunc) error {
	pool, err := m.GetPool()
	if err != nil {
		return fmt.Errorf("db manager: %w", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction failed: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(tx); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (m *DBManager) QueryRowWithScan(ctx context.Context, dest interface{}, sql string, args ...interface{}) error {
	pool, err := m.GetReadPool()
	if err != nil {
		return fmt.Errorf("db manager: %w", err)
	}

	ctx, cancel := dbOpContext(ctx)
	row := &cancelOnScanRow{Row: pool.QueryRow(ctx, sql, args...), cancel: cancel}
	return row.Scan(dest)
}

func (m *DBManager) QueryWithRows(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	pool, err := m.GetReadPool()
	if err != nil {
		return nil, fmt.Errorf("db manager: %w", err)
	}
	ctx, cancel := dbOpContext(ctx)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		cancel()
		return nil, err
	}
	return &cancelOnCloseRows{Rows: rows, cancel: cancel}, nil
}

func (m *DBManager) ExecWithResult(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	pool, err := m.GetPool()
	if err != nil {
		return pgconn.CommandTag{}, fmt.Errorf("db manager: %w", err)
	}
	ctx, cancel := dbOpContext(ctx)
	defer cancel()
	return pool.Exec(ctx, sql, args...)
}

func (m *DBManager) BeginTx(ctx context.Context) (pgx.Tx, error) {
	pool, err := m.GetPool()
	if err != nil {
		return nil, fmt.Errorf("db manager: %w", err)
	}
	return pool.Begin(ctx)
}

func (m *DBManager) SetTuneInterval(interval time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tuneInterval = interval
}

func (m *DBManager) AutoTuneConnectionPool(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if time.Since(m.lastTuneTime) < m.tuneInterval {
		return nil
	}

	pool, err := m.GetPool()
	if err != nil {
		return err
	}

	stats := pool.Stat()
	totalConns := stats.TotalConns()
	usedConns := stats.AcquiredConns()

	if totalConns == 0 {
		return nil
	}

	utilization := float64(usedConns) / float64(totalConns)

	slog.Info("connection pool stats",
		"total", totalConns,
		"used", usedConns,
		"utilization", fmt.Sprintf("%.2f%%", utilization*100),
		"idle", stats.IdleConns(),
		"max_conns", stats.MaxConns())

	currentMax := m.maxConns
	if currentMax == 0 {
		currentMax = stats.MaxConns()
	}

	newMax := currentMax

	if utilization > 0.85 {
		increase := int32(math.Ceil(float64(currentMax) * 0.2))
		newMax = currentMax + increase
		if newMax > 200 {
			newMax = 200
		}
		slog.Warn("connection pool under high load, increasing max connections",
			"from", currentMax, "to", newMax,
			"cpu_goroutines", runtime.NumGoroutine())
	} else if utilization < 0.3 && currentMax > m.minConns {
		decrease := int32(math.Ceil(float64(currentMax-m.minConns) * 0.2))
		newMax = currentMax - decrease
		if newMax < m.minConns {
			newMax = m.minConns
		}
		slog.Info("connection pool underutilized, decreasing max connections",
			"from", currentMax, "to", newMax)
	}

	if newMax != currentMax {
		slog.Info("connection pool tuning recommendation",
			"current_max", currentMax,
			"recommended_max", newMax,
			"action", "update POSTGRES_MAX_CONN env var and restart")

		recordTuningRecommendation(newMax, utilization)
	}

	m.lastTuneTime = time.Now()
	return nil
}

func (m *DBManager) StartAutoTuner(ctx context.Context) {
	m.mu.Lock()
	if m.autoTunerRunning {
		m.mu.Unlock()
		return
	}
	m.autoTunerRunning = true
	m.mu.Unlock()

	if m.tuneInterval == 0 {
		m.tuneInterval = 5 * time.Minute
	}

	go func() {
		ticker := time.NewTicker(m.tuneInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				m.mu.Lock()
				m.autoTunerRunning = false
				m.mu.Unlock()
				slog.Info("connection pool auto-tuner stopped")
				return
			case <-ticker.C:
				if err := m.AutoTuneConnectionPool(ctx); err != nil {
					slog.Error("auto-tune connection pool failed", "error", err)
				}
			}
		}
	}()

	slog.Info("connection pool auto-tuner started", "interval", m.tuneInterval)
}

func (m *DBManager) GetPoolStats() map[string]interface{} {
	pool, err := m.GetPool()
	if err != nil {
		return map[string]interface{}{"error": err.Error()}
	}

	stats := pool.Stat()
	m.mu.RLock()
	defer m.mu.RUnlock()

	return map[string]interface{}{
		"acquired_conns":      stats.AcquiredConns(),
		"idle_conns":          stats.IdleConns(),
		"total_conns":         stats.TotalConns(),
		"max_conns":           stats.MaxConns(),
		"empty_acquire_count": stats.EmptyAcquireCount(),
		"acquire_duration_ms": stats.AcquireDuration().Milliseconds(),
		"tune_interval":       m.tuneInterval.String(),
		"last_tune_time":      m.lastTuneTime,
		"auto_tuner_running":  m.autoTunerRunning,
	}
}

func recordTuningRecommendation(newMax int32, utilization float64) {
	slog.Debug("pool tuning recommendation recorded",
		"recommended_max", newMax,
		"current_utilization", utilization,
		"timestamp", time.Now().Unix())
}
