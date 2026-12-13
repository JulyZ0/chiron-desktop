package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInstallRejectsQuota(t *testing.T) {
	dataDir := t.TempDir()
	digest := writeZip(t,
		filepath.Join(dataDir, "runtimes", ".download", "node.zip"),
		map[string]string{"pkg/bin/tool.exe": "x"})
	index := Index{Runtimes: []Record{{
		Kind: "node", Version: "1.0.0", Platform: DefaultPlatform,
		File: "node.zip", SHA256: digest, Root: "pkg", Entry: "bin/tool.exe",
		SizeBytes: 100,
	}}}
	service := NewService(newMemStore(), index, dataDir)
	service.QuotaBytes = 1
	if _, err := service.Install(context.Background(), "node", "1.0.0"); !errors.Is(err, ErrDiskQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestPruneKeepsLatest(t *testing.T) {
	service, store, first, second := installTwoVersions(t)
	now := time.Now()
	for id, install := range store.installs {
		at := now.Add(-time.Hour)
		if install.ID == second.ID {
			at = now
		}
		install.LastUsedAt = &at
		store.installs[id] = install
	}
	candidates, err := service.Prune(context.Background(), PruneOptions{Keep: 1})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Install.ID != first.ID {
		t.Fatalf("candidates = %+v", candidates)
	}
	if _, err := service.Prune(context.Background(), PruneOptions{Keep: 1, Apply: true}); err != nil {
		t.Fatalf("Prune apply: %v", err)
	}
	remaining, err := store.Installs(context.Background())
	if err != nil {
		t.Fatalf("Installs: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != second.ID {
		t.Fatalf("remaining = %+v", remaining)
	}
}

func TestPruneSkipsBound(t *testing.T) {
	service, store, first, _ := installTwoVersions(t)
	store.bindings["workspace:ws"] = []Binding{{Kind: "node", Version: first.Version}}
	candidates, err := service.Prune(context.Background(), PruneOptions{Keep: 1})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	for _, candidate := range candidates {
		if candidate.Install.ID == first.ID {
			t.Fatal("被绑定的安装不应被回收")
		}
	}
}

func TestCleanupInstallingAndDownload(t *testing.T) {
	dataDir := t.TempDir()
	store := newMemStore()
	service := NewService(store, Index{}, dataDir)
	target := filepath.Join(dataDir, "runtimes", "node", "9.9.9", DefaultPlatform)
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	store.installs["broken"] = Install{
		ID: "broken", Kind: "node", Version: "9.9.9", Platform: DefaultPlatform,
		Status: "installing", RootPath: target, EntryPath: filepath.Join(target, "node.exe"),
	}
	download := filepath.Join(dataDir, "runtimes", ".download")
	if err := os.MkdirAll(download, 0o700); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(download, "x.part")
	if err := os.WriteFile(cache, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := service.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if len(store.installs) != 0 {
		t.Fatalf("installs = %+v", store.installs)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target 仍存在：%v", err)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatalf("download 未清理：%v", err)
	}
}
