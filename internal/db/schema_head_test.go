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

func TestExpectedSchemaHeadPrefersAlembic(t *testing.T) {
	versions := t.TempDir()
	writeRevision(t, versions, "0026_sessions_list_indexes.py", "0026_sessions_list_indexes", "0025_git_network_policy")
	sqlDir := t.TempDir()
	writeFileStr(t, filepath.Join(sqlDir, "head.txt"), "0099_other\n")

	t.Setenv(config.MigrationsDirEnv, versions)
	t.Setenv(StaticSQLDirEnv, sqlDir)

	head, source, err := ExpectedSchemaHead()
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if head != "0026_sessions_list_indexes" || source != "alembic" {
		t.Fatalf("有 .py 时应当以 Alembic 为准：%q %q", head, source)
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
