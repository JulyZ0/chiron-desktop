package db

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func redactDSN(dsn string) string {
	schemeEnd := strings.Index(dsn, "://")
	if schemeEnd < 0 {
		return dsn
	}
	rest := dsn[schemeEnd+3:]
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return dsn
	}
	userinfo, host := rest[:at], rest[at+1:]
	colon := strings.Index(userinfo, ":")
	if colon < 0 {
		return dsn
	}
	return dsn[:schemeEnd+3] + userinfo[:colon] + ":***@" + host
}

type PoolConfig struct {
	MaxConns          int
	MinConns          int
	MaxConnLifetime   time.Duration
	MaxConnIdleTime   time.Duration
	HealthCheckPeriod time.Duration
}

func DefaultPoolConfig() PoolConfig {
	return PoolConfig{
		MaxConns:          20,
		MinConns:          2,
		MaxConnLifetime:   30 * time.Minute,
		MaxConnIdleTime:   5 * time.Minute,
		HealthCheckPeriod: 30 * time.Second,
	}
}

type DatabaseRouter struct {
	writePool *pgxpool.Pool
	readPools []*pgxpool.Pool
	next      atomic.Uint64
}

var Router *DatabaseRouter

func newPool(ctx context.Context, dsn string, cfg PoolConfig) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	poolCfg.MaxConns = int32(cfg.MaxConns)
	poolCfg.MinConns = int32(cfg.MinConns)
	poolCfg.MaxConnLifetime = cfg.MaxConnLifetime
	poolCfg.MaxConnIdleTime = cfg.MaxConnIdleTime
	poolCfg.HealthCheckPeriod = cfg.HealthCheckPeriod
	applyClientTimeouts(poolCfg)
	applySessionTimeouts(poolCfg)
	applyTenantHooks(poolCfg)

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	return pool, nil
}

func NewDatabaseRouter(ctx context.Context, writeDSN string, readDSNs []string, cfg PoolConfig) (*DatabaseRouter, error) {
	writePool, err := newPool(ctx, writeDSN, cfg)
	if err != nil {
		return nil, fmt.Errorf("write pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := writePool.Ping(pingCtx); err != nil {
		writePool.Close()
		return nil, fmt.Errorf("ping write pool: %w", err)
	}

	readPools := make([]*pgxpool.Pool, 0, len(readDSNs))
	for _, dsn := range readDSNs {
		if dsn == "" {
			continue
		}

		pool, err := newPool(ctx, dsn, cfg)
		if err != nil {
			slog.Warn("failed to create read pool", "dsn", redactDSN(dsn), "error", err)
			continue
		}

		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := pool.Ping(pingCtx); err != nil {
			slog.Warn("failed to ping read pool", "dsn", redactDSN(dsn), "error", err)
			pool.Close()
			cancel()
			continue
		}
		cancel()

		readPools = append(readPools, pool)
	}

	slog.Info("database router initialized",
		"max_conns", cfg.MaxConns,
		"min_conns", cfg.MinConns,
		"read_pools", len(readPools),
	)

	return &DatabaseRouter{
		writePool: writePool,
		readPools: readPools,
	}, nil
}

func (r *DatabaseRouter) Write() *pgxpool.Pool {
	return r.writePool
}

func (r *DatabaseRouter) Read() *pgxpool.Pool {
	if len(r.readPools) == 0 {
		return r.writePool
	}

	idx := r.next.Add(1) % uint64(len(r.readPools))
	return r.readPools[idx]
}

func (r *DatabaseRouter) Close() {
	if r.writePool != nil {
		r.writePool.Close()
	}
	for _, pool := range r.readPools {
		if pool != nil {
			pool.Close()
		}
	}
}

func (r *DatabaseRouter) Stats() map[string]interface{} {
	stats := map[string]interface{}{
		"write_pool": r.writePool.Stat(),
		"read_pools": len(r.readPools),
	}

	for i, pool := range r.readPools {
		stats[fmt.Sprintf("read_pool_%d", i)] = pool.Stat()
	}

	return stats
}

func (r *DatabaseRouter) IsHealthy() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := r.writePool.Ping(ctx); err != nil {
		return false
	}

	if len(r.readPools) > 0 {
		for _, pool := range r.readPools {
			if err := pool.Ping(ctx); err == nil {
				return true
			}
		}
		return false
	}

	return true
}
