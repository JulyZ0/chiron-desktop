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

func CheckSchemaVersion(ctx context.Context) (expected, actual string, match bool, err error) {
	expected, err = ParseMigrationHead(MigrationsDir())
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
