package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	migrationRevisionRe = regexp.MustCompile(`(?m)^revision\s*(?::\s*[^=
]+)?=\s*['"]([^'"]+)['"]`)
	migrationDownRe = regexp.MustCompile(`(?m)^down_revision\s*(?::\s*[^=
]+)?=\s*(.+)$`)
	migrationQuotedRe = regexp.MustCompile(`['"]([^'"]+)['"]`)
)

func MigrationsDir() string {
	if v := strings.TrimSpace(os.Getenv(config.MigrationsDirEnv)); v != "" {
		return v
	}
	return config.ResourcePath("migrations/versions")
}

func ParseMigrationHead(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("migration dir not resolved: %s not found (checked %s, <exe>/resources, <exe>, repository root); set %s",
			"migrations/versions", config.ResourcesDirEnv, config.MigrationsDirEnv)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("read migrations dir %s: %w", dir, err)
	}
	revisions := map[string]bool{}
	referenced := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".py") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		content := string(data)
		m := migrationRevisionRe.FindStringSubmatch(content)
		if m == nil {
			continue
		}
		revisions[m[1]] = true
		if d := migrationDownRe.FindStringSubmatch(content); d != nil {
			for _, ref := range migrationQuotedRe.FindAllStringSubmatch(d[1], -1) {
				referenced[ref[1]] = true
			}
		}
	}
	if len(revisions) == 0 {
		return "", fmt.Errorf("no migration files with `revision:` found in %s", dir)
	}
	heads := make([]string, 0, 1)
	for rev := range revisions {
		if !referenced[rev] {
			heads = append(heads, rev)
		}
	}
	switch len(heads) {
	case 1:
		return heads[0], nil
	case 0:
		return "", fmt.Errorf("migration chain in %s has no head (cycle?)", dir)
	default:
		sort.Strings(heads)
		return "", fmt.Errorf("multiple migration heads in %s: %v — merge them before deploying", dir, heads)
	}
}

// ExpectedSchemaHead 解析"本次构建期望的 schema 版本"。
//
// 解析顺序：
//  1. `migrations/versions/*.py`（Alembic 修订文件）——开发态与历史安装有它
//  2. `migrations/sql/head.txt`（静态 SQL 终点）——**只有 SQL 的安装包靠它**
//
// 为什么要有第 2 条：把 Python 从安装包里拿掉之后，`migrations/versions/`
// 不再随包，只剩静态 SQL。若仍强依赖 Alembic 的 `.py` 来算 head，
// 校验会直接报 "migration dir not resolved"——那是把"文件不在"误报成"库不对"。
// 两条都能算时**以 .py 为准**：它是迁移的真实来源，SQL 是它的导出产物。
func ExpectedSchemaHead() (string, string, error) {
	if head, err := ParseMigrationHead(MigrationsDir()); err == nil {
		return head, "alembic", nil
	}
	if head, err := StaticSQLHead(StaticSQLDir()); err == nil {
		return head, "static-sql", nil
	}
	// 两条都没有：报错，但把两个位置都写出来，方便判断是打包漏了还是路径没配。
	_, alembicErr := ParseMigrationHead(MigrationsDir())
	_, sqlErr := StaticSQLHead(StaticSQLDir())
	return "", "", fmt.Errorf(
		"schema head not resolved: alembic(%s): %v; static sql(%s): %v",
		MigrationsDir(), alembicErr, StaticSQLDir(), sqlErr)
}

func CheckSchemaVersion(ctx context.Context) (expected, actual string, match bool, err error) {
	expected, _, err = ExpectedSchemaHead()
	if err != nil {
		return "", "", false, err
	}
	if Pool == nil {
		return expected, "", false, errors.New("database pool not initialized")
	}
	if err := Pool.QueryRow(ctx, `SELECT version_num FROM alembic_version`).Scan(&actual); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return expected, "", false, nil
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			return expected, "", false, nil
		}
		return expected, "", false, fmt.Errorf("read alembic_version: %w", err)
	}
	return expected, actual, expected == actual, nil
}
