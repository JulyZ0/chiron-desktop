package stack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
)

// pgAuthProbeWindow 是"带口令连一下"的重试窗口。
//
// PG 刚启动时可能还没开始 accept 连接。单次连接失败会把"还没起来"误判成
// "口令不对"，而那条错误会把人引向删除本地数据目录——代价是丢掉全部会话。
const pgAuthProbeWindow = 15 * time.Second

// probePGAuth 在窗口内重试用口令连接；返回 nil 表示口令可用。
//
// 服务端明确拒绝认证（SQLSTATE 28xxx）时立刻返回，不做重试：那才是真的
// 口令不对，重试只是浪费 15 秒。
func probePGAuth(ctx context.Context, port int, password string) error {
	deadline := time.Now().Add(pgAuthProbeWindow)
	var lastErr error
	for {
		conn, err := pgx.Connect(ctx, BuildPGDSN(port, "postgres", password))
		if err == nil {
			_ = conn.Close(context.Background())
			return nil
		}
		lastErr = err
		if isPGAuthFailure(err) || ctx.Err() != nil || time.Now().After(deadline) {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// isPGAuthFailure 判断错误是否为服务端明确拒绝认证。
//
// 只有这一类能说明"口令与库里的不一致"；connection refused / 启动中 /
// 网络错误都不行。
func isPGAuthFailure(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(pgErr.Code, "28")
	}
	return false
}

// ensurePGDatabase 确保应用库存在。
//
// 连的是 `postgres` 维护库：`CREATE DATABASE` 不能在事务里跑，
// 也不能在目标库自身上执行。`IF NOT EXISTS` 对 DATABASE 不被支持，
// 所以先查 pg_database 再建。
func ensurePGDatabase(ctx context.Context, port int, database, password string) error {
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	conn, err := connectPGRetry(connectCtx, BuildPGDSN(port, "postgres", password))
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

// waitRedisReady 等 Redis 应答 PING（带 requirepass 口令）。
func waitRedisReady(ctx context.Context, port int, password string, timeout time.Duration) error {
	client := redis.NewClient(&redis.Options{
		Addr:         RedisAddr(port),
		Password:     password,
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
func ShutdownRedis(ctx context.Context, port int, password string) error {
	client := redis.NewClient(&redis.Options{
		Addr:        RedisAddr(port),
		Password:    password,
		DialTimeout: 2 * time.Second,
	})
	defer func() { _ = client.Close() }()
	shutdownCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// SHUTDOWN 不返回响应，连接被服务端关闭是预期行为。
	_ = client.ShutdownSave(shutdownCtx).Err()
	return nil
}

// ensurePGAuth 确保超级用户有口令、且 pg_hba.conf 使用 scram-sha-256。
//
// 两条路径：
//   - 新目录（initdb -A scram-sha-256）：带口令连接成功，直接返回。
//   - 旧目录（initdb -A trust）：带口令连不上，但 pg_hba 里还有 trust 行，
//     于是用无口令连接补设口令、改写 pg_hba、reload，再用口令验证。
//
// 若 pg_hba 已经收紧且口令文件丢了，没有可用的恢复路径（这正是安全的目标），
// 返回 errPGPasswordLost 让用户显式重置本地数据，而不是悄悄退回 trust。
func ensurePGAuth(ctx context.Context, port int, dataDir, password string) error {
	if !validLocalPassword(password) {
		return errors.New("PostgreSQL 口令格式不合法（应为 32 字节以上的 hex）")
	}

	checkCtx, checkCancel := context.WithTimeout(ctx, 30*time.Second)
	defer checkCancel()
	probeErr := probePGAuth(checkCtx, port, password)
	if probeErr == nil {
		return nil
	}
	// 连不上 ≠ 口令不对。只有服务端明确拒绝认证，才允许得出"口令丢了"的
	// 结论——否则会把"PG 还没起来"说成"请删数据目录重建"。
	if !isPGAuthFailure(probeErr) {
		return fmt.Errorf("连接本地 PostgreSQL 失败（尚未能连上，不能据此判定口令问题）：%w", probeErr)
	}

	if !pgHBATrusts(dataDir) {
		return errPGPasswordLost
	}

	migrateCtx, migrateCancel := context.WithTimeout(ctx, 30*time.Second)
	defer migrateCancel()
	conn, err := connectPGRetry(migrateCtx, BuildPGDSN(port, "postgres", ""))
	if err != nil {
		return fmt.Errorf("连接 PostgreSQL 失败：%w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	// ALTER ROLE 是 utility 语句，不支持参数占位符；口令已用
	// validLocalPassword 限成 hex，直接拼字面量是安全的。
	stmt := "ALTER ROLE " + quoteIdent(LocalPGSuperuser) + " PASSWORD '" + password + "'"
	if _, err := conn.Exec(migrateCtx, stmt); err != nil {
		return fmt.Errorf("设置 PostgreSQL 口令失败：%w", err)
	}
	if err := rewritePGHBA(dataDir); err != nil {
		return fmt.Errorf("收紧 pg_hba.conf 失败：%w", err)
	}
	if _, err := conn.Exec(migrateCtx, "SELECT pg_reload_conf()"); err != nil {
		return fmt.Errorf("重载 PostgreSQL 配置失败：%w", err)
	}

	verify, err := pgx.Connect(migrateCtx, BuildPGDSN(port, "postgres", password))
	if err != nil {
		return fmt.Errorf("收紧认证后仍无法用口令连接：%w", err)
	}
	_ = verify.Close(context.Background())
	return nil
}

// validLocalPassword 只接受 hex 口令：它会被拼进 ALTER ROLE 字面量，
// 也是 EnsureLocalPassword 的唯一产物形状。
func validLocalPassword(password string) bool {
	if len(password) < 32 {
		return false
	}
	for _, r := range password {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

// pgHBATrusts 判断 pg_hba.conf 里是否还有生效的 trust 行。
func pgHBATrusts(dataDir string) bool {
	raw, err := os.ReadFile(filepath.Join(dataDir, "pg_hba.conf"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		method := hbaMethodIndex(fields)
		if method >= 0 && fields[method] == "trust" {
			return true
		}
	}
	return false
}

// rewritePGHBA 把 pg_hba.conf 里的认证方式统一收紧成 scram-sha-256。
//
// 只动认证列，保留顺序、注释与地址行；第一次迁移前留一份
// `pg_hba.conf.trust.bak`，方便排查「升级后连不上」。
func rewritePGHBA(dataDir string) error {
	path := filepath.Join(dataDir, "pg_hba.conf")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	backup := path + ".trust.bak"
	if _, statErr := os.Stat(backup); errors.Is(statErr, os.ErrNotExist) {
		if err := os.WriteFile(backup, raw, 0o600); err != nil {
			return err
		}
	}
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		lines[i] = scramPGHBALine(line)
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600)
}

// scramPGHBALine 把一行 pg_hba 的认证方式换成 scram-sha-256。
func scramPGHBALine(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return line
	}
	fields := strings.Fields(trimmed)
	method := hbaMethodIndex(fields)
	if method < 0 {
		return line
	}
	// reject/peer/ident/cert 有明确语义，不强行改写。
	switch fields[method] {
	case "scram-sha-256", "reject", "peer", "ident", "cert":
		return line
	}
	fields[method] = "scram-sha-256"
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	return indent + strings.Join(fields, "\t")
}

// hbaMethodIndex 返回认证方式在字段里的下标；字段不足返回 -1。
//
// 行格式：`local db user method` 或 `host db user addr method`，
// 因此 local 的认证列是第 4 列（下标 3），其余是第 5 列（下标 4）。
func hbaMethodIndex(fields []string) int {
	if len(fields) < 4 {
		return -1
	}
	method := 4
	if fields[0] == "local" {
		method = 3
	}
	if method >= len(fields) {
		return -1
	}
	return method
}
