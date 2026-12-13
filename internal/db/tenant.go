package db

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type tenantContextKey struct{}

// WithTenant 把当前请求的租户写进 context。
//
// 连接池的 BeforeAcquire 会读它，并在同一连接上设置
// `app.current_tenant_id`，RLS 策略只认这个 GUC。
func WithTenant(ctx context.Context, tenant string) context.Context {
	return context.WithValue(ctx, tenantContextKey{}, tenant)
}

// TenantFromContext 返回 context 中的租户；没有则返回空串。
func TenantFromContext(ctx context.Context) string {
	tenant, _ := ctx.Value(tenantContextKey{}).(string)
	return tenant
}

// applyTenantHooks 为 RLS 准备连接级租户上下文。
//
// **必须是 session 级（set_config 第三个参数为 false）**：
// 大量查询不走显式事务，事务级 GUC 在 Begin 之前不可见。
// 连接归还时重置为空，防止池复用把上一个请求的租户带过去；
// 重置失败直接销毁连接，宁可慢一点也不能串租户。
func applyTenantHooks(cfg *pgxpool.Config) {
	cfg.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		_, err := conn.Exec(ctx,
			"SELECT set_config('app.current_tenant_id', $1, false)",
			TenantFromContext(ctx))
		return err == nil, err
	}
	cfg.AfterRelease = func(conn *pgx.Conn) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, err := conn.Exec(ctx, "SELECT set_config('app.current_tenant_id', '', false)")
		return err == nil
	}
}
