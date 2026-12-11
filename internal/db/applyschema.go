package db

import (
	"context"
	"fmt"
	"github.com/JulyZ0/chiron-desktop/config"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 静态 SQL 引导：让 Go 侧**自己**把库建起来，不再依赖 Alembic（Python）。
//
// 背景：`migrations/sql/*.sql` 一直随包，但仓库里没有人执行它们——
// schema 校验读的是 `migrations/sql/head.txt`（静态 SQL 的终点版本）。
//
// 历史：这里曾以 `migrations/versions/*.py`（Alembic 修订）为准。那套文件已随
// python-engine 一起删除——留着两套源只会互相打架（versions 停在 0026、
// head.txt 已到 0027 时，校验拿旧值比数据库，报错指向完全错误的方向）。
// 建表实际靠 `alembic upgrade head`。这正是"安装包仍依赖 Python"的残留之一：
// 包里有 SQL，却必须装 Python 才能建库。
//
// 这里补上执行路径。设计与 Alembic 的兼容点：
//
//	alembic_version  0001 脚本自己会建这张表并写入版本，保持与 Alembic 一致
//	head.txt         静态 SQL 的终点版本（唯一权威）
//
// 不做的事（明确边界）：
//   - 不实现 down/回滚（静态 SQL 只有 upgrade 方向；要回滚用备份恢复）
//   - 不替代 Alembic 做增量开发（新迁移仍先写 Alembic 脚本，再导出 SQL）

// StaticSQLDirEnv 指定静态 SQL 目录（默认 <resources>/migrations/sql）。
const StaticSQLDirEnv = "CHIRON_MIGRATIONS_SQL_DIR"

// StaticSQLBootstrapEnv 为 1 时网关启动期自动应用静态 SQL。
const StaticSQLBootstrapEnv = "CHIRON_SQL_BOOTSTRAP"

// StaticSQLDir 解析静态 SQL 目录。
func StaticSQLDir() string {
	if v := strings.TrimSpace(os.Getenv(StaticSQLDirEnv)); v != "" {
		return v
	}
	// 兼容旧语义：MIGRATIONS_DIR 指向 `.../migrations/versions` 时，sql 是它的兄弟目录。
	// （旧安装包的 BuildGatewayEnv 会这样设；新包已不设。）
	if migrations := strings.TrimSpace(MigrationsDir()); migrations != "" {
		sibling := filepath.Join(filepath.Dir(migrations), "sql")
		if info, err := os.Stat(sibling); err == nil && info.IsDir() {
			return sibling
		}
	}
	// 正常路径：直接从资源根解析 `migrations/sql`。
	//
	// **不能再用 `filepath.Join(filepath.Dir(MigrationsDir()), "sql")`**：
	// Alembic 修订目录删掉之后 MigrationsDir() 返回空，`Dir("")` 是 "."，
	// 会拼出一个相对 cwd 的 "sql"——在安装目录里必然找不到，报出来的却是
	// "schema head not resolved"，离根因很远。
	if resolved := config.ResourcePath("migrations/sql"); resolved != "" {
		return resolved
	}
	return filepath.Join("migrations", "sql")
}

// StaticSQLHead 读 head.txt（静态 SQL 的终点版本）。
func StaticSQLHead(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "head.txt"))
	if err != nil {
		return "", fmt.Errorf("read static sql head: %w", err)
	}
	head := strings.TrimSpace(string(raw))
	if head == "" {
		return "", fmt.Errorf("static sql head is empty: %s", dir)
	}
	return head, nil
}

// StaticSQLFiles 返回按文件名排序的迁移文件（排除 head.txt）。
func StaticSQLFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		files = append(files, filepath.Join(dir, entry.Name()))
	}
	sort.Strings(files)
	return files, nil
}

// StaticSQLVersion 从文件名取版本号：`0026_sessions_list_indexes.sql` → `0026_sessions_list_indexes`。
func StaticSQLVersion(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, ".sql")
}

// AppliedStaticSQL 读取库里已应用的静态 SQL 版本（按 alembic_version 表判断）。
//
// **为什么读 alembic_version 而不是自建表**：0001 脚本自己会建并写入这张表，
// 用同一张表意味着"Go 建库"与"Alembic 建库"对外表现一致，
// 之后想切回 Alembic 也不会打架。
func AppliedStaticSQL(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	if pool == nil {
		return "", nil
	}
	var version string
	err := pool.QueryRow(ctx, `SELECT version_num FROM alembic_version LIMIT 1`).Scan(&version)
	if err != nil {
		// 表不存在 / 没有行：视为"未初始化"，不是错误。
		return "", nil
	}
	return strings.TrimSpace(version), nil
}

// ApplyStaticSQL 执行待应用的静态 SQL。
//
// 逐文件、各自事务（SQL 文件自己的 BEGIN/COMMIT 已在文件里），
// 任何一步失败立即返回：**半边建好的库比没建更难查**。
func ApplyStaticSQL(ctx context.Context, pool *pgxpool.Pool,
	dir string, logf func(format string, args ...any)) (StaticSQLPlan, error) {

	if logf == nil {
		logf = func(string, ...any) {}
	}
	if pool == nil {
		return StaticSQLPlan{}, fmt.Errorf("apply static sql: pool is nil")
	}

	applied, err := AppliedStaticSQL(ctx, pool)
	if err != nil {
		return StaticSQLPlan{}, err
	}
	plan, err := PlanStaticSQL(dir, applied)
	if err != nil {
		return StaticSQLPlan{}, err
	}
	if plan.Ahead {
		logf("static sql: 库里版本 %s 比静态 SQL 终点 %s 更新，跳过（不清空、不回退）",
			plan.Applied, plan.Head)
		return plan, nil
	}
	if plan.UpToDate {
		logf("static sql: 已是最新（%s）", plan.Head)
		return plan, nil
	}

	for _, file := range plan.Pending {
		version := StaticSQLVersion(file)
		raw, readErr := os.ReadFile(file)
		if readErr != nil {
			return plan, fmt.Errorf("read %s: %w", version, readErr)
		}
		// **必须用 simple protocol**：静态 SQL 文件含多条语句（BEGIN/COMMIT + 多个 DDL），
		// 扩展协议一次只允许一条，否则报 "cannot insert multiple commands into a
		// prepared statement"。把 QueryExecMode 作为首个参数传进去即可。
		if _, execErr := pool.Exec(ctx, string(raw), pgx.QueryExecModeSimpleProtocol); execErr != nil {
			return plan, fmt.Errorf("apply %s: %w", version, execErr)
		}
		logf("static sql: 已应用 %s", version)
	}
	logf("static sql: 完成，当前终点 %s", plan.Head)
	return plan, nil
}

// StaticSQLPlan 是一次引导的计划（纯计算，便于测试）。
type StaticSQLPlan struct {
	// Dir 是 SQL 目录。
	Dir string
	// Head 是目标版本。
	Head string
	// Applied 是当前库里已应用的版本（空表示没初始化）。
	Applied string
	// Pending 是待执行的文件（按顺序）。
	Pending []string
	// UpToDate 表示已到 head，无需执行。
	UpToDate bool
	// Ahead 表示库里版本比静态 SQL 还新（说明有人用 Alembic 跑过新迁移）。
	Ahead bool
}

// PlanStaticSQL 计算引导计划。
func PlanStaticSQL(dir, applied string) (StaticSQLPlan, error) {
	head, err := StaticSQLHead(dir)
	if err != nil {
		return StaticSQLPlan{}, err
	}
	files, err := StaticSQLFiles(dir)
	if err != nil {
		return StaticSQLPlan{}, err
	}
	plan := StaticSQLPlan{Dir: dir, Head: head, Applied: applied}

	// 库里版本比静态 SQL 终点还新：**不要执行任何 SQL**。
	// 那意味着有人已经用 Alembic 往前跑了，此时补跑旧脚本只会冲突。
	if applied != "" && !containsVersion(files, applied) {
		plan.Ahead = true
		return plan, nil
	}

	passed := applied == ""
	for _, file := range files {
		version := StaticSQLVersion(file)
		if !passed {
			if version == applied {
				passed = true
			}
			continue
		}
		plan.Pending = append(plan.Pending, file)
	}
	plan.UpToDate = len(plan.Pending) == 0
	return plan, nil
}

// containsVersion 判断库里版本是否对应某个静态 SQL 文件。
func containsVersion(files []string, version string) bool {
	for _, file := range files {
		if StaticSQLVersion(file) == version {
			return true
		}
	}
	return false
}

// SQLBootstrapEnabled 判断是否允许 Go 侧自动建库。
//
// **默认开启**（P7-5 收口）：桌面安装包不该要求用户先装 Python 跑 Alembic。
// 安全性来自 `PlanStaticSQL` 的三条判据，而不是靠默认关闭：
//
//	库已是最新   → 一条 SQL 都不执行（存量库无事发生）
//	库里版本超前 → 一条 SQL 都不执行（有人用 Alembic 跑过新迁移，不冲突）
//	事务边界    → SQL 文件自带 BEGIN/COMMIT，失败即回滚
//
// 关掉的方式：`CHIRON_SQL_BOOTSTRAP=0`（保留给"只读账号连生产库"这类场景）。
func SQLBootstrapEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(StaticSQLBootstrapEnv))) {
	case "0", "false", "no", "off":
		return false
	}
	return true
}

// BootstrapSchema 在需要时应用静态 SQL，然后重新校验版本。
//
// **调用点设计**：只在网关启动期、schema 校验之前调用一次。
// 不开这个开关时行为与原来完全一致（必须有 Alembic 建好的库）。
//
// 返回 (已处理, 错误)：
//   - 开关关闭 → (false, nil)，调用方继续走原校验
//   - 开关打开但 SQL 目录缺失 → (false, 错误)：**不静默跳过**，
//     否则用户会看到"启动成功但所有接口 503"这种最难查的状态
func BootstrapSchema(ctx context.Context, pool *pgxpool.Pool,
	logf func(format string, args ...any)) (bool, error) {

	if !SQLBootstrapEnabled() {
		return false, nil
	}
	dir := StaticSQLDir()
	if _, err := os.Stat(dir); err != nil {
		return false, fmt.Errorf("%s=%s 已开启，但静态 SQL 目录不可用（%s）：%w",
			StaticSQLBootstrapEnv, "on", dir, err)
	}
	plan, err := ApplyStaticSQL(ctx, pool, dir, logf)
	if err != nil {
		return true, err
	}
	_ = plan
	return true, nil
}
