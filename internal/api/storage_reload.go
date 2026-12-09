package api

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

const settingsCategoryStorage = "storage"

func buildStorageStore(cfg map[string]interface{}) (storage.FileStore, error) {
	backend, _ := cfg["backend"].(string)
	switch backend {
	case "local":
		root, _ := cfg["storage_root"].(string)
		if root == "" {
			root = config.LoadAllowUnconfigured().StorageRoot
		}
		return storage.NewStore("local", root, "", "", "", "", false)
	case "s3":
		endpoint, _ := cfg["s3_endpoint"].(string)
		bucket, _ := cfg["s3_bucket"].(string)
		access, _ := cfg["s3_access_key"].(string)
		secret, _ := cfg["s3_secret_key"].(string)
		useSSL, _ := cfg["s3_use_ssl"].(bool)
		if endpoint == "" || bucket == "" || access == "" || secret == "" {
			return nil, fmt.Errorf("s3 backend requires s3_endpoint/s3_bucket/s3_access_key/s3_secret_key")
		}
		return storage.NewStore("s3", "", endpoint, bucket, access, secret, useSSL)
	default:
		return nil, fmt.Errorf("unknown storage backend %q (want local|s3)", backend)
	}
}

func applyStorageFromSettings(ctx context.Context, s *settings.Store, atomic *storage.AtomicStore) bool {
	if s == nil || atomic == nil {
		return false
	}
	cfg, err := s.LoadConfig(ctx, settingsCategoryStorage)
	if err != nil {
		slog.Warn("load storage config from settings failed", "error", err)
		return false
	}
	if len(cfg) == 0 {
		return false
	}
	newStore, err := buildStorageStore(cfg)
	if err != nil {
		slog.Warn("storage config in settings is invalid; keeping current backend", "error", err)
		return false
	}
	previous := atomic.Backend()
	atomic.Swap(newStore)
	slog.Info("storage backend applied from settings", "previous", previous, "current", atomic.Backend())
	return true
}

func storageConfigMap(backend, endpoint, bucket, accessKey, secretKey string, useSSL bool) map[string]interface{} {
	return map[string]interface{}{
		"backend":       backend,
		"s3_endpoint":   endpoint,
		"s3_bucket":     bucket,
		"s3_access_key": accessKey,
		"s3_secret_key": secretKey,
		"s3_use_ssl":    useSSL,
	}
}
