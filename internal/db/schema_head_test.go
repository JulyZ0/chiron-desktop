package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/config"
)

func TestSQLBootstrapEnabledDefaultsOn(t *testing.T) {
	t.Setenv(StaticSQLBootstrapEnv, "")
	if !SQLBootstrapEnabled() {
		t.Fatal("默认应当开启（桌面安装包不该要求先装 Python）")
	}
	for _, off := range []string{"0", "false", "NO", "off", " Off "} {
		t.Setenv(StaticSQLBootstrapEnv, off)
		if SQLBootstrapEnabled() {
			t.Fatalf("%q 应当关闭", off)
		}
	}
	t.Setenv(StaticSQLBootstrapEnv, "1")
	if !SQLBootstrapEnabled() {
		t.Fatal("显式开启应当生效")
	}
}

// 静态 SQL 是**唯一权威**：Alembic 那套已随 python-engine 删除。
//
// 这条曾经反过来（alembic 优先），后果是真事故：`migrations/versions` 停在 0026
// 而 `sql/head.txt` 已到 0027 时，Go 侧拿 0026 去和数据库比，报
// "数据库 schema 与本次构建不匹配"，但数据库其实是对的。
func TestExpectedSchemaHeadPrefersStaticSQL(t *testing.T) {
	// 两套源都在，且刻意给出**不同**的版本号。
	versions := t.TempDir()
	writeRevision(t, versions, "0026_sessions_list_indexes.py", "0026_sessions_list_indexes", "0025_git_network_policy")
	sqlDir := t.TempDir()
	writeFileStr(t, filepath.Join(sqlDir, "head.txt"), "0027_runtime_installs\n")

	t.Setenv(config.MigrationsDirEnv, versions)
	t.Setenv(StaticSQLDirEnv, sqlDir)

	head, source, err := ExpectedSchemaHead()
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if head != "0027_runtime_installs" || source != "static-sql" {
		t.Fatalf("两套源都在时必须静态 SQL 优先：%q %q", head, source)
	}
}

// 兼容旧环境：只有 Alembic 修订文件、没有静态 SQL 时仍然能算出 head。
//
// 保留这条是为了"装了旧版资源"的环境不至于直接起不来——它的 MIGRATIONS_DIR
// 由 BuildGatewayEnv 显式设置（新包已不设）。
func TestExpectedSchemaHeadFallsBackToAlembic(t *testing.T) {
	versions := t.TempDir()
	writeRevision(t, versions, "0026_sessions_list_indexes.py", "0026_sessions_list_indexes", "0025_git_network_policy")

	t.Setenv(config.MigrationsDirEnv, versions)
	t.Setenv(StaticSQLDirEnv, filepath.Join(t.TempDir(), "nope"))

	head, source, err := ExpectedSchemaHead()
	if err != nil {
		t.Fatalf("只有 alembic 时应当回落到它：%v", err)
	}
	if head != "0026_sessions_list_indexes" || source != "alembic" {
		t.Fatalf("应当报 alembic：%q %q", head, source)
	}
}

func TestExpectedSchemaHeadFallsBackToStaticSQL(t *testing.T) {
	// 模拟"安装包里没有 migrations/versions，只有 sql"。
	missingVersions := filepath.Join(t.TempDir(), "nope")
	sqlDir := t.TempDir()
	writeFileStr(t, filepath.Join(sqlDir, "head.txt"), "0026_sessions_list_indexes\n")

	t.Setenv(config.MigrationsDirEnv, missingVersions)
	t.Setenv(StaticSQLDirEnv, sqlDir)

	head, source, err := ExpectedSchemaHead()
	if err != nil {
		t.Fatalf("缺 .py 时应当回落到静态 SQL：%v", err)
	}
	if head != "0026_sessions_list_indexes" || source != "static-sql" {
		t.Fatalf("应当报 static-sql：%q %q", head, source)
	}
}

func TestExpectedSchemaHeadBothMissing(t *testing.T) {
	t.Setenv(config.MigrationsDirEnv, filepath.Join(t.TempDir(), "nope"))
	t.Setenv(StaticSQLDirEnv, filepath.Join(t.TempDir(), "nope"))
	_, _, err := ExpectedSchemaHead()
	if err == nil {
		t.Fatal("两边都没有时应当报错")
	}
	// 错误里要同时出现两个位置，便于判断是打包漏了还是路径没配。
	message := err.Error()
	if !strings.Contains(message, "alembic") || !strings.Contains(message, "static sql") {
		t.Fatalf("错误应当同时点出两处来源：%s", message)
	}
}

// ---- 测试辅助 ----

func writeFileStr(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeRevision(t *testing.T, dir, name, revision, down string) {
	t.Helper()
	body := "revision = '" + revision + "'\ndown_revision = '" + down + "'\n"
	writeFileStr(t, filepath.Join(dir, name), body)
}
