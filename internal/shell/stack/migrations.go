package stack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// 迁移执行器：读构建期生成的静态 SQL（`scripts/gen_migration_sql.py`），
// 按 `alembic_version` 增量执行。
//
// 为什么不再用 alembic：它需要 Python 解释器与 alembic 包，而那正是
// P7 要删掉的东西。生成出来的 SQL 里已经自带 `BEGIN/COMMIT` 与
// `alembic_version` 的 INSERT/UPDATE，所以执行侧只做三件事：
//
//	1. 找出当前版本（表不存在则视为空库）
//	2. 按文件名顺序挑出「当前版本之后」的文件
//	3. 逐个整段执行（不在外面再包事务——文件自己带事务）
//
// **不要在 Exec 外面再套事务**：文件里有 `BEGIN;`，嵌套会变成
// 「已存在事务」的警告 + 提前 COMMIT，出问题时难以回滚。

const (
	// MigrationHeadFile 是 head 版本文件名。
	MigrationHeadFile = "head.txt"
	// MigrationDirname 是静态 SQL 目录名（相对 migrations 目录）。
	MigrationDirname = "sql"
	// MigrationVersionTable 是版本表名（与 alembic 一致）。
	MigrationVersionTable = "alembic_version"
	// MigrationTimeout 是整批迁移的上限。
	MigrationTimeout = 10 * time.Minute
)

// MigrationFile 是一份静态 SQL。
type MigrationFile struct {
	Revision string
	Path     string
	SQL      string
}

// MigrationResult 是一次迁移的结果。
type MigrationResult struct {
	From      string
	To        string
	Applied   []string
	Skipped   []string
	ElapsedMS int64
}

// LoadMigrations 读目录下的静态 SQL 与 head。
//
// 校验三件事：目录存在、head 指向的文件存在、revision 不重复。
// 校验失败**不猜**：迁移错一次就是数据损坏。
func LoadMigrations(dir string) ([]MigrationFile, string, error) {
	root := strings.TrimSpace(dir)
	if root == "" {
		return nil, "", errors.New("迁移目录为空")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, "", fmt.Errorf("读迁移目录失败：%w", err)
	}

	headRaw, err := os.ReadFile(filepath.Join(root, MigrationHeadFile))
	if err != nil {
		return nil, "", fmt.Errorf("缺少 %s：%w", MigrationHeadFile, err)
	}
	head := strings.TrimSpace(string(headRaw))
	if head == "" {
		return nil, "", errors.New("head.txt 为空")
	}

	files := make([]MigrationFile, 0, len(entries))
	seen := map[string]struct{}{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		revision := strings.TrimSuffix(entry.Name(), ".sql")
		if _, dup := seen[revision]; dup {
			return nil, "", fmt.Errorf("迁移 revision 重复：%s", revision)
		}
		seen[revision] = struct{}{}
		path := filepath.Join(root, entry.Name())
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, "", fmt.Errorf("读 %s 失败：%w", entry.Name(), readErr)
		}
		files = append(files, MigrationFile{Revision: revision, Path: path, SQL: string(body)})
	}
	if len(files) == 0 {
		return nil, "", errors.New("迁移目录里没有 .sql")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Revision < files[j].Revision })
	if _, ok := seen[head]; !ok {
		return nil, "", fmt.Errorf("head=%s 没有对应文件", head)
	}
	return files, head, nil
}

// ApplyMigrations 把当前版本之后的 SQL 逐个执行。
func ApplyMigrations(ctx context.Context, dsn string, files []MigrationFile, head string) (MigrationResult, error) {
	started := time.Now()
	result := MigrationResult{To: head}

	runCtx, cancel := context.WithTimeout(ctx, MigrationTimeout)
	defer cancel()

	conn, err := pgx.Connect(runCtx, dsn)
	if err != nil {
		return result, fmt.Errorf("连接数据库失败：%w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	current, err := currentRevision(runCtx, conn)
	if err != nil {
		return result, err
	}
	result.From = current

	order := make(map[string]int, len(files))
	for idx, file := range files {
		order[file.Revision] = idx
	}
	startIdx := 0
	if current != "" {
		if idx, ok := order[current]; ok {
			startIdx = idx + 1
		} else {
			return result, fmt.Errorf("数据库当前版本 %q 不在迁移链里（迁移链被改写过？）", current)
		}
	}

	for idx := startIdx; idx < len(files); idx++ {
		file := files[idx]
		if _, execErr := conn.Exec(runCtx, file.SQL); execErr != nil {
			return result, fmt.Errorf("执行迁移 %s 失败：%w", file.Revision, execErr)
		}
		result.Applied = append(result.Applied, file.Revision)
	}
	if startIdx > 0 {
		for _, file := range files[:startIdx] {
			result.Skipped = append(result.Skipped, file.Revision)
		}
	}
	result.ElapsedMS = time.Since(started).Milliseconds()
	return result, nil
}

// currentRevision 读 `alembic_version`；表不存在视为空库。
func currentRevision(ctx context.Context, conn *pgx.Conn) (string, error) {
	var exists bool
	if err := conn.QueryRow(ctx,
		"SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name=$1)",
		MigrationVersionTable).Scan(&exists); err != nil {
		return "", fmt.Errorf("探测版本表失败：%w", err)
	}
	if !exists {
		return "", nil
	}
	var revision *string
	if err := conn.QueryRow(ctx, "SELECT version_num FROM "+MigrationVersionTable+" LIMIT 1").Scan(&revision); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("读版本号失败：%w", err)
	}
	if revision == nil {
		return "", nil
	}
	return strings.TrimSpace(*revision), nil
}

// MigrationsDirFor 返回本次运行可用的静态 SQL 目录：
// 优先 `<resources>/migrations/sql`，其次仓库 `migrations/sql`（开发态）。
func MigrationsDirFor(resourcesDir, repoRoot string) string {
	candidates := make([]string, 0, 3)
	if strings.TrimSpace(resourcesDir) != "" {
		candidates = append(candidates, filepath.Join(resourcesDir, "migrations", MigrationDirname))
	}
	if strings.TrimSpace(repoRoot) != "" {
		candidates = append(candidates, filepath.Join(repoRoot, "migrations", MigrationDirname))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "migrations", MigrationDirname))
	}
	for _, candidate := range candidates {
		if fileExists(filepath.Join(candidate, MigrationHeadFile)) {
			return candidate
		}
	}
	return ""
}
