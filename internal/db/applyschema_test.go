package db

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSQL(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeSQLDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeSQL(t, dir, "0001_base.sql", "BEGIN; SELECT 1; COMMIT;")
	writeSQL(t, dir, "0002_more.sql", "BEGIN; SELECT 2; COMMIT;")
	writeSQL(t, dir, "0003_last.sql", "BEGIN; SELECT 3; COMMIT;")
	writeSQL(t, dir, "head.txt", "0003_last\n")
	return dir
}

func TestStaticSQLHeadReadsTrimmed(t *testing.T) {
	dir := makeSQLDir(t)
	head, err := StaticSQLHead(dir)
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if head != "0003_last" {
		t.Fatalf("head 应当去掉换行：%q", head)
	}
}

func TestPlanStaticSQLFromScratch(t *testing.T) {
	dir := makeSQLDir(t)
	plan, err := PlanStaticSQL(dir, "")
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if len(plan.Pending) != 3 {
		t.Fatalf("空库应当三个都待执行：%+v", plan.Pending)
	}
	if plan.UpToDate || plan.Ahead {
		t.Fatalf("空库不该标记完成或超前：%+v", plan)
	}
	// 顺序必须按文件名（0001 → 0002 → 0003）。
	if StaticSQLVersion(plan.Pending[0]) != "0001_base" {
		t.Fatalf("顺序不对：%+v", plan.Pending)
	}
}

func TestPlanStaticSQLPartial(t *testing.T) {
	dir := makeSQLDir(t)
	plan, _ := PlanStaticSQL(dir, "0002_more")
	if len(plan.Pending) != 1 {
		t.Fatalf("已到 0002 时只剩一个待执行：%+v", plan.Pending)
	}
	if StaticSQLVersion(plan.Pending[0]) != "0003_last" {
		t.Fatalf("待执行的应当是 0003：%+v", plan.Pending)
	}
}

func TestPlanStaticSQLUpToDate(t *testing.T) {
	dir := makeSQLDir(t)
	plan, _ := PlanStaticSQL(dir, "0003_last")
	if !plan.UpToDate || len(plan.Pending) != 0 {
		t.Fatalf("已到 head 不该有待执行：%+v", plan)
	}
}

func TestPlanStaticSQLAhead(t *testing.T) {
	dir := makeSQLDir(t)
	// 库里版本比静态 SQL 新（有人用 Alembic 往前跑了）：**一条 SQL 都不该执行**。
	plan, _ := PlanStaticSQL(dir, "0004_from_alembic")
	if !plan.Ahead {
		t.Fatalf("应当标记超前：%+v", plan)
	}
	if len(plan.Pending) != 0 {
		t.Fatalf("超前时不该补跑旧脚本（会冲突）：%+v", plan.Pending)
	}
}

func TestStaticSQLMissingHead(t *testing.T) {
	dir := t.TempDir()
	writeSQL(t, dir, "0001_base.sql", "SELECT 1;")
	if _, err := StaticSQLHead(dir); err == nil {
		t.Fatal("缺 head.txt 应当报错（不能猜终点）")
	}
	if _, err := PlanStaticSQL(dir, ""); err == nil {
		t.Fatal("PlanStaticSQL 也应当报错")
	}
}

func TestStaticSQLDirRespectsEnv(t *testing.T) {
	custom := t.TempDir()
	t.Setenv(StaticSQLDirEnv, custom)
	if got := StaticSQLDir(); got != custom {
		t.Fatalf("应当用环境变量指定的目录：%q", got)
	}
	t.Setenv(StaticSQLDirEnv, "")
	// 默认值应从 migrations/versions 的同级 sql 目录推导。
	got := StaticSQLDir()
	if filepath.Base(got) != "sql" {
		t.Fatalf("默认目录应当是 .../sql：%q", got)
	}
}
