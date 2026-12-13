package db

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JulyZ0/chiron-desktop/internal/monitor"
)

var PoolMu sync.RWMutex

var Pool *pgxpool.Pool

var sessionTimeoutParams = map[string]string{
	"statement_timeout":                   "30000",
	"lock_timeout":                        "5000",
	"idle_in_transaction_session_timeout": "60000",
}

func applySessionTimeouts(cfg *pgxpool.Config) []string {
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = make(map[string]string)
	}
	var applied []string
	for k, v := range sessionTimeoutParams {
		if _, set := cfg.ConnConfig.RuntimeParams[k]; set {
			continue
		}
		cfg.ConnConfig.RuntimeParams[k] = v
		applied = append(applied, k)
	}
	return applied
}

const (
	defaultConnectTimeout = 10 * time.Second
	defaultPingTimeout    = 5 * time.Second
)

func applyClientTimeouts(cfg *pgxpool.Config) {
	if cfg.ConnConfig.ConnectTimeout == 0 {
		cfg.ConnConfig.ConnectTimeout = defaultConnectTimeout
	}
	if cfg.PingTimeout == 0 {
		cfg.PingTimeout = defaultPingTimeout
	}
}

func ConnectPostgres(ctx context.Context, dsn string, maxConn, minConn int) error {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("pgx parse config: %w", err)
	}

	cfg.MaxConns = int32(maxConn)
	cfg.MinConns = int32(minConn)
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second

	cfg.ConnConfig.RuntimeParams["default_transaction_isolation"] = "read committed"

	applyClientTimeouts(cfg)
	applyTenantHooks(cfg)

	appliedTimeouts := applySessionTimeouts(cfg)
	slog.Info("PG 会话超时已写入 startup packet", "params", appliedTimeouts)

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("pgx new pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return fmt.Errorf("pgx ping: %w", err)
	}

	PoolMu.Lock()
	Pool = pool
	PoolMu.Unlock()
	slog.Info("postgres connected", "max_conns", maxConn, "min_conns", minConn)

	logPoolCapacity(ctx, pool, maxConn)

	monitor.RegisterExtraStats(PoolStats)
	return nil
}

func pgMaxConnections(ctx context.Context, pool *pgxpool.Pool) int {
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var n int
	if err := pool.QueryRow(qctx,
		"SELECT current_setting('max_connections')::int").Scan(&n); err != nil {
		slog.Debug("read pg max_connections failed", "error", err)
		return 0
	}
	return n
}

func logPoolCapacity(ctx context.Context, pool *pgxpool.Pool, maxConn int) {
	if maxConn <= 0 {
		return
	}
	pgMax := pgMaxConnections(ctx, pool)
	if pgMax <= 0 {
		return
	}
	instances := pgMax / maxConn
	slog.Info("postgres pool capacity",
		"pool_max_conns", maxConn,
		"pg_max_connections", pgMax,
		"instances_supported", instances)
	if instances < 4 {
		slog.Warn("postgres pool headroom is thin for horizontal scaling: "+
			"gateway and engine each hold their own pool against the same PG "+
			"(engine side is DB_POOL_MAX_SIZE)",
			"pool_max_conns", maxConn,
			"pg_max_connections", pgMax,
			"instances_supported", instances)
	}
}

func ClosePostgres() {
	PoolMu.Lock()
	p := Pool
	Pool = nil
	PoolMu.Unlock()
	if p != nil {
		p.Close()
		slog.Info("postgres disconnected")
	}
}

func ReadPool() *pgxpool.Pool {
	PoolMu.RLock()
	p := Pool
	PoolMu.RUnlock()
	if Router != nil {
		return Router.Read()
	}
	return p
}

func PoolStats() map[string]interface{} {
	PoolMu.RLock()
	p := Pool
	PoolMu.RUnlock()
	if p == nil {
		return nil
	}
	s := p.Stat()
	return map[string]interface{}{
		"total_conns":         s.TotalConns(),
		"idle_conns":          s.IdleConns(),
		"acquired_conns":      s.AcquiredConns(),
		"empty_acquire":       s.EmptyAcquireCount(),
		"acquire_duration_ms": s.AcquireDuration().Milliseconds(),
	}
}
