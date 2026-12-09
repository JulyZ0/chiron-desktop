package db

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

const DefaultTenantID int16 = 1

func EnsureDefaultTenant(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name) VALUES ($1, 'default') ON CONFLICT (id) DO NOTHING`,
		DefaultTenantID); err != nil {
		return err
	}
	_, err := pool.Exec(ctx,
		`SELECT setval(pg_get_serial_sequence('tenants', 'id'), GREATEST((SELECT COALESCE(MAX(id), 1) FROM tenants), 1))`)
	return err
}
