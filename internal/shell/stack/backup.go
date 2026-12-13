package stack

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// BackupOptions 是前端手动备份的入参。
type BackupOptions struct {
	OutputDir string `json:"outputDir,omitempty"`
	Keep      int    `json:"keep,omitempty"`
	Database  string `json:"database,omitempty"`
}

// BackupRunOptions 是执行器参数；连接信息由调用方从本地栈读取。
type BackupRunOptions struct {
	ResourcesDir string
	UserDataDir  string
	Port         int
	Database     string
	OutputDir    string
	Keep         int
}

// BackupResult 描述一次成功备份。
type BackupResult struct {
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
	Pruned    []string  `json:"pruned,omitempty"`
}

// BackupFile 是备份目录里的一个文件。
type BackupFile struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

const (
	// DefaultBackupKeep 是默认保留份数。
	DefaultBackupKeep = 7
	backupTimeLayout  = "20060102-150405"
)

// BackupFileName 用 UTC 时间生成排序友好的名字。
func BackupFileName(now time.Time) string {
	return "chiron-" + now.UTC().Format(backupTimeLayout) + ".dump"
}

// BuildPgDumpArgs 构造 pg_dump 参数。
//
// 用自定义格式（-Fc）：pg_restore 可以只恢复单表，plain 格式做不到。
// 口令不进命令行，由调用方通过 PGPASSWORD 传入，避免出现在进程列表里。
func BuildPgDumpArgs(port int, database, output string) []string {
	if database == "" {
		database = LocalPGDatabase
	}
	return []string{
		"-h", "127.0.0.1",
		"-p", strconv.Itoa(port),
		"-U", LocalPGSuperuser,
		"-d", database,
		"-Fc",
		"-f", output,
	}
}

// CreateDatabaseBackup 调 pg_dump 生成一份备份，并按 keep 清理旧文件。
func CreateDatabaseBackup(ctx context.Context, opt BackupRunOptions) (BackupResult, error) {
	binaries, err := LocalPGBinaries(opt.ResourcesDir)
	if err != nil {
		return BackupResult{}, err
	}
	if binaries.PgDump == "" || !fileExists(binaries.PgDump) {
		return BackupResult{}, errors.New("随包 PostgreSQL 缺少 pg_dump.exe，无法备份")
	}
	password, err := os.ReadFile(LocalPGPasswordPath(opt.UserDataDir))
	if err != nil {
		return BackupResult{}, fmt.Errorf("读取本地 PG 口令失败：%w", err)
	}
	outputDir := strings.TrimSpace(opt.OutputDir)
	if outputDir == "" {
		outputDir = filepath.Join(opt.UserDataDir, "backups")
	}
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		return BackupResult{}, fmt.Errorf("创建备份目录失败：%w", err)
	}

	now := time.Now()
	result := BackupResult{Path: filepath.Join(outputDir, BackupFileName(now)), CreatedAt: now}
	args := BuildPgDumpArgs(opt.Port, opt.Database, result.Path)
	command := exec.CommandContext(ctx, binaries.PgDump, args...)
	// pg_dump 是控制台程序：GUI 宿主下不隐藏就会弹一个终端窗口。
	hideWindow(command)
	command.Env = append(os.Environ(),
		"PGPASSWORD="+strings.TrimSpace(string(password)),
		"PGSSLMODE=disable",
	)
	output, err := command.CombinedOutput()
	if err != nil {
		_ = os.Remove(result.Path)
		return BackupResult{}, fmt.Errorf("pg_dump 失败：%w：%s", err, tailText(string(output), 2000))
	}
	info, err := os.Stat(result.Path)
	if err != nil || info.Size() == 0 {
		_ = os.Remove(result.Path)
		return BackupResult{}, errors.New("pg_dump 输出为空")
	}
	result.Size = info.Size()

	pruned, pruneErr := PruneBackups(outputDir, opt.Keep)
	result.Pruned = pruned
	if pruneErr != nil {
		// 备份本身已经成功；清理失败只告警，不把成功改判为失败。
		slog.Warn("清理旧数据库备份失败", "dir", outputDir, "error", pruneErr)
	}
	return result, nil
}

// PruneBackups 只保留最近 keep 份 .dump；keep<=0 用默认值。
//
// 文件名里的 UTC 时间戳让字典序等于时间序，不需要读文件 mtime。
func PruneBackups(dir string, keep int) ([]string, error) {
	if keep <= 0 {
		keep = DefaultBackupKeep
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".dump") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	if len(names) <= keep {
		return nil, nil
	}
	removed := make([]string, 0, len(names)-keep)
	var firstErr error
	for _, name := range names[keep:] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed = append(removed, name)
	}
	return removed, firstErr
}

// ListDatabaseBackups 按时间倒序列出备份文件。
func ListDatabaseBackups(dir string) ([]BackupFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	files := make([]BackupFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".dump") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, BackupFile{
			Name: entry.Name(), Path: filepath.Join(dir, entry.Name()),
			Size: info.Size(), ModTime: info.ModTime(),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime.After(files[j].ModTime) })
	return files, nil
}
