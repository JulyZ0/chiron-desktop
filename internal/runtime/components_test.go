package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallComponentAndResolve(t *testing.T) {
	dataDir := t.TempDir()
	runtimeSHA := writeZip(t,
		filepath.Join(dataDir, "runtimes", ".download", "node.zip"),
		map[string]string{"pkg/bin/tool.exe": "node"})
	componentSHA := writeZip(t,
		filepath.Join(dataDir, "runtimes", ".download", "pnpm.zip"),
		map[string]string{"pnpm.exe": "pnpm"})
	index := Index{
		BaseURL: "http://127.0.0.1:1",
		Runtimes: []Record{
			{Kind: "node", Version: "1.0.0", Platform: DefaultPlatform, File: "node.zip", SHA256: runtimeSHA, Root: "pkg", Entry: "bin/tool.exe", PathDirs: []string{"bin"}},
			{Kind: "node", Name: "pnpm", Version: "9.0.0", Platform: DefaultPlatform, File: "pnpm.zip", SHA256: componentSHA, Root: "", Entry: "pnpm.exe", PathDirs: []string{"."}},
		},
	}
	service := NewService(newMemStore(), index, dataDir)
	if _, err := service.Install(context.Background(), "node", "1.0.0"); err != nil {
		t.Fatalf("Install runtime: %v", err)
	}
	component, err := service.InstallComponent(context.Background(), "node", "pnpm", "9.0.0")
	if err != nil {
		t.Fatalf("InstallComponent: %v", err)
	}
	if _, err := os.Stat(component.EntryPath); err != nil {
		t.Fatalf("component entry: %v", err)
	}
	if err := service.Bind(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws"}, []Binding{{
		Kind: "node", Version: "1.0.0",
		Components: map[string]any{"pnpm": "9.0.0"},
	}}); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	resolved, err := service.Resolve(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(resolved.Env["PATH"], component.RootPath) {
		t.Fatalf("PATH = %q 不含 %q", resolved.Env["PATH"], component.RootPath)
	}
}

func TestInstallComponentRejectsEmptyName(t *testing.T) {
	service := NewService(newMemStore(), testIndex(testSHA), t.TempDir())
	if _, err := service.InstallComponent(context.Background(), "node", "", "1.0.0"); !errors.Is(err, ErrNotInManifest) {
		t.Fatalf("err = %v", err)
	}
}

func TestSnapshotHashChangesWithBinding(t *testing.T) {
	service, _, _, _ := installTwoVersions(t)
	ctx := context.Background()
	scope := Scope{Kind: ScopeWorkspace, ID: "ws"}
	if err := service.Bind(ctx, scope, []Binding{{Kind: "node", Version: "1.0.0"}}); err != nil {
		t.Fatalf("Bind 1.0.0: %v", err)
	}
	first, err := service.Snapshot(ctx, scope)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if first.Hash == "" {
		t.Fatal("hash 为空")
	}
	if err := service.Bind(ctx, scope, []Binding{{Kind: "node", Version: "2.0.0"}}); err != nil {
		t.Fatalf("Bind 2.0.0: %v", err)
	}
	current, err := service.SnapshotCurrentHash(ctx, scope)
	if err != nil {
		t.Fatalf("SnapshotCurrentHash: %v", err)
	}
	if current == first.Hash {
		t.Fatal("改绑定后 hash 不应相同")
	}
	second, err := service.Snapshot(ctx, scope)
	if err != nil {
		t.Fatalf("Snapshot 2: %v", err)
	}
	if second.Hash == first.Hash {
		t.Fatal("第二次快照 hash 不应相同")
	}
	snapshots, err := service.Snapshots(ctx)
	if err != nil {
		t.Fatalf("Snapshots: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("upsert 后应有 1 条，实际 %d", len(snapshots))
	}
}
