package stack

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

const (
	backupInitialDelay = 5 * time.Minute
	backupInterval     = 24 * time.Hour
)

// CreateDatabaseBackup 手动备份本地库（Wails 前端入口）。
func (s *Service) CreateDatabaseBackup(opts BackupOptions) map[string]any {
	result, err := s.runDatabaseBackup(opts)
	if err != nil {
		return map[string]any{"ok": false, "message": err.Error()}
	}
	return map[string]any{
		"ok":        true,
		"path":      result.Path,
		"size":      result.Size,
		"createdAt": result.CreatedAt.Format(time.RFC3339),
		"pruned":    result.Pruned,
	}
}

// ListDatabaseBackups 列出备份目录（Wails 前端入口）。
func (s *Service) ListDatabaseBackups() map[string]any {
	dir := filepath.Join(s.UserDataDir(), "backups")
	files, err := ListDatabaseBackups(dir)
	if err != nil {
		return map[string]any{"ok": false, "message": err.Error()}
	}
	return map[string]any{"ok": true, "dir": dir, "files": files, "count": len(files)}
}

func (s *Service) runDatabaseBackup(opts BackupOptions) (BackupResult, error) {
	s.mu.Lock()
	instance := s.stack
	ctx := s.ctx
	s.mu.Unlock()
	if instance == nil {
		return BackupResult{}, errors.New("本地栈未启动")
	}
	if instance.nativeStack == nil {
		return BackupResult{}, errors.New("当前不是 native 本地栈，无法备份")
	}
	info := instance.nativeStack.Info()
	if info.PgPort == 0 {
		return BackupResult{}, errors.New("本地 PostgreSQL 未就绪")
	}
	return CreateDatabaseBackup(orBackground(ctx), BackupRunOptions{
		ResourcesDir: instance.opt.ResourcesDir,
		UserDataDir:  s.UserDataDir(),
		Port:         info.PgPort,
		Database:     opts.Database,
		OutputDir:    opts.OutputDir,
		Keep:         opts.Keep,
	})
}

// startBackupLoop 启动每日备份。首次延迟 5 分钟，避免和启动风暴抢磁盘。
// CHIRON_DB_BACKUP_DISABLED=1 可关闭。
func (s *Service) startBackupLoop(parent context.Context) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	if os.Getenv("CHIRON_DB_BACKUP_DISABLED") == "1" {
		cancel()
		return cancel
	}
	go func() {
		timer := time.NewTimer(backupInitialDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if result, err := s.runDatabaseBackup(BackupOptions{}); err != nil {
					slog.Warn("自动数据库备份失败", "error", err)
				} else {
					slog.Info("自动数据库备份完成", "path", result.Path, "size", result.Size)
				}
				timer.Reset(backupInterval)
			}
		}
	}()
	return cancel
}
