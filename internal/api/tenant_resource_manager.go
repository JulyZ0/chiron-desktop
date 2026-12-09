package api

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)


const tenantSemaphoreAcquireTimeout = 1 * time.Second

const tenantResourceSyncDefault = 5 * time.Minute

const maxInt = int64(^uint(0) >> 1)

type TenantResourceConfig struct {
	TenantID        string
	MaxConcurrency  int
	MaxStorageBytes int64
	MaxStorageFiles int
}

type TenantResourceManager struct {
	mu         sync.RWMutex
	rdb        db.RedisClient
	quotas     map[string]*TenantResourceConfig
	semaphores map[string]*SharedSemaphore
}

func NewTenantResourceManager(rdb db.RedisClient, _ ...int) *TenantResourceManager {
	return &TenantResourceManager{
		rdb:        rdb,
		quotas:     make(map[string]*TenantResourceConfig),
		semaphores: make(map[string]*SharedSemaphore),
	}
}

func (trm *TenantResourceManager) StartCleanup(ctx context.Context, interval time.Duration) {
	trm.StartSync(ctx, interval)
}

func (trm *TenantResourceManager) StartSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = tenantResourceSyncDefault
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		trm.SyncFromDB(ctx)
		slog.Info("tenant resource sync started", "interval", interval.String())
		for {
			select {
			case <-ctx.Done():
				slog.Info("tenant resource sync stopped")
				return
			case <-ticker.C:
				trm.SyncFromDB(ctx)
			}
		}
	}()
}

func (trm *TenantResourceManager) SyncFromDB(ctx context.Context) {
	if db.GlobalDBManager == nil {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	rows, err := db.GlobalDBManager.Query(cctx,
		`SELECT tenant_id::text, resource_type, COALESCE(total_amount, 0)
		   FROM ent_quota_pools
		  WHERE resource_type IN ('concurrency', 'storage_mb')`)
	if err != nil {
		slog.Warn("tenant resource: sync from ent_quota_pools failed, keeping previous quotas", "error", err)
		return
	}
	defer rows.Close()

	loaded := map[string]*TenantResourceConfig{}
	for rows.Next() {
		var tenantID, resourceType string
		var amount int64
		if err := rows.Scan(&tenantID, &resourceType, &amount); err != nil {
			slog.Warn("tenant resource: scan quota row failed", "error", err)
			continue
		}
		cfg, ok := loaded[tenantID]
		if !ok {
			cfg = &TenantResourceConfig{TenantID: tenantID}
			loaded[tenantID] = cfg
		}
		switch resourceType {
		case "concurrency":
			if amount > 0 && amount <= maxInt {
				cfg.MaxConcurrency = int(amount)
			}
		case "storage_mb":
			if amount > 0 {
				cfg.MaxStorageBytes = amount * 1024 * 1024
			}
		}
	}
	if err := rows.Err(); err != nil {
		slog.Warn("tenant resource: iterate quota rows failed, keeping previous quotas", "error", err)
		return
	}

	trm.mu.Lock()
	defer trm.mu.Unlock()
	trm.quotas = loaded
	for tenantID, sem := range trm.semaphores {
		cfg, ok := loaded[tenantID]
		if !ok || cfg.MaxConcurrency <= 0 || sem.limit != int64(cfg.MaxConcurrency) {
			delete(trm.semaphores, tenantID)
		}
	}
	for tenantID, cfg := range loaded {
		if cfg.MaxConcurrency <= 0 {
			continue
		}
		if _, ok := trm.semaphores[tenantID]; !ok {
			trm.semaphores[tenantID] = NewSharedSemaphore(trm.rdb, "tenant:"+tenantID, cfg.MaxConcurrency)
		}
	}
	slog.Debug("tenant resource: quotas synced", "tenants", len(loaded))
}

func (trm *TenantResourceManager) SetQuota(cfg TenantResourceConfig) {
	trm.mu.Lock()
	defer trm.mu.Unlock()
	c := cfg
	trm.quotas[c.TenantID] = &c
	if c.MaxConcurrency > 0 {
		trm.semaphores[c.TenantID] = NewSharedSemaphore(trm.rdb, "tenant:"+c.TenantID, c.MaxConcurrency)
	} else {
		delete(trm.semaphores, c.TenantID)
	}
	slog.Info("tenant resource quota set",
		"tenant", c.TenantID,
		"max_concurrency", c.MaxConcurrency,
		"max_storage_bytes", c.MaxStorageBytes,
	)
}

func (trm *TenantResourceManager) GetQuota(tenantID string) *TenantResourceConfig {
	trm.mu.RLock()
	defer trm.mu.RUnlock()
	return trm.quotas[tenantID]
}

func (trm *TenantResourceManager) RemoveQuota(tenantID string) {
	trm.mu.Lock()
	defer trm.mu.Unlock()
	delete(trm.quotas, tenantID)
	delete(trm.semaphores, tenantID)
}

func (trm *TenantResourceManager) Acquire(tenantID string) (release func(), acquired bool) {
	trm.mu.RLock()
	sem := trm.semaphores[tenantID]
	trm.mu.RUnlock()
	if sem == nil {
		return func() {}, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), tenantSemaphoreAcquireTimeout)
	defer cancel()
	return sem.TryAcquire(ctx)
}

func (trm *TenantResourceManager) CheckStorageQuota(ctx context.Context, tenantID string, fileSize int64) (allowed bool, used int64, limit int64) {
	trm.mu.RLock()
	cfg, ok := trm.quotas[tenantID]
	trm.mu.RUnlock()

	if !ok || cfg.MaxStorageBytes <= 0 {
		return true, 0, 0
	}

	var currentBytes int64
	err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT COALESCE(SUM(file_size), 0)::bigint FROM media WHERE tenant_id = $1`, tenantID).Scan(&currentBytes)
	if err != nil {
		slog.Warn("tenant resource: check storage quota failed", "tenant", tenantID, "error", err)
		return true, 0, cfg.MaxStorageBytes
	}

	if currentBytes+fileSize > cfg.MaxStorageBytes {
		return false, currentBytes, cfg.MaxStorageBytes
	}
	return true, currentBytes, cfg.MaxStorageBytes
}

func (trm *TenantResourceManager) CheckFileCountQuota(ctx context.Context, tenantID string) (allowed bool, current int, limit int) {
	trm.mu.RLock()
	cfg, ok := trm.quotas[tenantID]
	trm.mu.RUnlock()

	if !ok || cfg.MaxStorageFiles <= 0 {
		return true, 0, 0
	}

	var currentCount int
	err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT COUNT(*) FROM media WHERE tenant_id = $1`, tenantID).Scan(&currentCount)
	if err != nil {
		slog.Warn("tenant resource: check file count quota failed", "tenant", tenantID, "error", err)
		return true, 0, cfg.MaxStorageFiles
	}

	if currentCount >= cfg.MaxStorageFiles {
		return false, currentCount, cfg.MaxStorageFiles
	}
	return true, currentCount, cfg.MaxStorageFiles
}

var tenantResMgrForQuota *TenantResourceManager

func SetTenantResourceManager(m *TenantResourceManager) { tenantResMgrForQuota = m }

func CheckUploadAllowed(ctx context.Context, tenantID string, fileSize int64) (bool, string) {
	m := tenantResMgrForQuota
	if m == nil || tenantID == "" {
		return true, ""
	}
	if allowed, used, limit := m.CheckStorageQuota(ctx, tenantID, fileSize); !allowed {
		return false, fmt.Sprintf("租户存储配额不足：已用 %d 字节，上限 %d 字节，本次上传 %d 字节", used, limit, fileSize)
	}
	if allowed, current, limit := m.CheckFileCountQuota(ctx, tenantID); !allowed {
		return false, fmt.Sprintf("租户文件数量已达上限：%d / %d", current, limit)
	}
	return true, ""
}
