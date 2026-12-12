package stack

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// ensurePGDatabase 确保应用库存在。
//
// 连的是 `postgres` 维护库：`CREATE DATABASE` 不能在事务里跑，
// 也不能在目标库自身上执行。`IF NOT EXISTS` 对 DATABASE 不被支持，
// 所以先查 pg_database 再建。
func ensurePGDatabase(ctx context.Context, port int, database string) error {
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	conn, err := connectPGRetry(connectCtx, BuildPGDSN(port, "postgres"))
	if err != nil {
		return fmt.Errorf("连接 PostgreSQL 维护库失败：%w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	var exists bool
	if err := conn.QueryRow(connectCtx,
		"SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", database).Scan(&exists); err != nil {
		return fmt.Errorf("查询数据库是否存在失败：%w", err)
	}
	if exists {
		return nil
	}
	if _, err := conn.Exec(connectCtx, "CREATE DATABASE "+quoteIdent(database)); err != nil {
		return fmt.Errorf("创建数据库 %s 失败：%w", database, err)
	}
	return nil
}

// connectPGRetry 反复尝试连接，直到成功或 ctx 到期。
//
// 端口可连不等于 PG 可用：实例在恢复阶段会返回
// FATAL 57P03（the database system is starting up）。
// 一次失败就回滚会把「正在启动」误判成「启动失败」。
func connectPGRetry(ctx context.Context, dsn string) (*pgx.Conn, error) {
	var lastErr error
	for {
		conn, err := pgx.Connect(ctx, dsn)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, lastErr
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// quoteIdent 给标识符加双引号并转义内部双引号。
//
// 库名来自常量，但这里是**唯一**拼 SQL 的地方，仍然按标识符规则转义，
// 免得将来有人把用户名或库名改成可配置的。
func quoteIdent(name string) string {
	quoted := `"`
	for _, r := range name {
		if r == '"' {
			quoted += `""`
			continue
		}
		quoted += string(r)
	}
	return quoted + `"`
}

// waitRedisReady 等 Redis 应答 PING。
func waitRedisReady(ctx context.Context, port int, timeout time.Duration) error {
	client := redis.NewClient(&redis.Options{
		Addr:         RedisAddr(port),
		DialTimeout:  time.Second,
		ReadTimeout:  time.Second,
		WriteTimeout: time.Second,
	})
	defer func() { _ = client.Close() }()

	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		lastErr = client.Ping(pingCtx).Err()
		cancel()
		if lastErr == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("本地栈 Redis 在 %s 内没有应答：%w", timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// ShutdownRedis 请求 Redis 自己退出（比直接杀进程安全：会写完日志）。
func ShutdownRedis(ctx context.Context, port int) error {
	client := redis.NewClient(&redis.Options{
		Addr:        RedisAddr(port),
		DialTimeout: 2 * time.Second,
	})
	defer func() { _ = client.Close() }()
	shutdownCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// SHUTDOWN 不返回响应，连接被服务端关闭是预期行为。
	_ = client.ShutdownSave(shutdownCtx).Err()
	return nil
}
