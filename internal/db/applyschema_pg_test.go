package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 真库测试：只在设了 CHIRON_TEST_PG_DSN 时跑（默认跳过）。
//
// 为什么要有这一条：静态 SQL 引导最容易死在"多语句必须用 simple protocol"
// 这种只有真库才暴露的地方；纯单测全绿、一上真库就炸，是最典型的假绿灯。
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("CHIRON_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("未设置 CHIRON_TEST_PG_DSN，跳过真库测试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("连接失败：%v", err)
	}
	if pingErr := pool.Ping(ctx); pingErr != nil {
		pool.Close()
		t.Fatalf("ping 失败：%v", pingErr)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestApplyStaticSQLOnRealDatabase(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	// 干净起点：删掉可能存在的 schema（用独立 schema 避免影响别的库）。
	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS public CASCADE`, pgxSimple()); err != nil {
		t.Fatalf("清理失败：%v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE SCHEMA public`, pgxSimple()); err != nil {
		t.Fatalf("建 schema 失败：%v", err)
	}

	dir := filepath.Join("..", "..", "migrations", "sql")
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Skipf("找不到静态 SQL 目录：%v", statErr)
	}

	var lines []string
	plan, err := ApplyStaticSQL(ctx, pool, dir, func(format string, args ...any) {
		lines = append(lines, format)
	})
	if err != nil {
		t.Fatalf("应用静态 SQL 失败：%v", err)
	}
	if len(plan.Pending) == 0 {
		t.Fatal("空库应当有待执行文件")
	}

	// 建完之后必须能读到 head 版本，且关键表存在。
	applied, err := AppliedStaticSQL(ctx, pool)
	if err != nil {
		t.Fatalf("读版本失败：%v", err)
	}
	if applied != plan.Head {
		t.Fatalf("版本应当是 %s，实际 %q", plan.Head, applied)
	}
	// 老表 + 本次新增的运行时表：迁移文件"写对了"和"真能建出来"是两件事。
	for _, table := range []string{
		"sessions", "tenants", "knowledge_bases",
		"runtime_installs", "runtime_bindings", "runtime_components",
		"runtime_policy", "environment_manifests",
	} {
		var exists bool
		if err := pool.QueryRow(ctx,
			`SELECT to_regclass('public.'||$1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("查表 %s 失败：%v", table, err)
		}
		if !exists {
			t.Fatalf("表 %s 应当已建出来", table)
		}
	}

	// 再跑一次必须幂等（不报错、无待执行）。
	second, err := ApplyStaticSQL(ctx, pool, dir, nil)
	if err != nil {
		t.Fatalf("重复应用应当幂等：%v", err)
	}
	if !second.UpToDate || len(second.Pending) != 0 {
		t.Fatalf("第二次应当直接判定最新：%+v", second)
	}
}

// pgxSimple 返回 simple protocol 执行模式（多语句 DDL 必须用它）。
func pgxSimple() pgx.QueryExecMode { return pgx.QueryExecModeSimpleProtocol }
