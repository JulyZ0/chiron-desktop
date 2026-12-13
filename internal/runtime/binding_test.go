package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func installTwoVersions(t *testing.T) (*Service, *memStore, Install, Install) {
	t.Helper()
	dataDir := t.TempDir()
	writeArchive := func(name, root, content string) string {
		return writeZip(t, filepath.Join(dataDir, "runtimes", ".download", name),
			map[string]string{root + "/bin/tool.exe": content})
	}
	sha1 := writeArchive("node-1.zip", "pkg-v1", "v1")
	sha2 := writeArchive("node-2.zip", "pkg-v2", "v2")
	index := Index{
		BaseURL: "http://127.0.0.1:1",
		Runtimes: []Record{
			{Kind: "node", Version: "1.0.0", Platform: DefaultPlatform, File: "node-1.zip", SHA256: sha1, Root: "pkg-v1", Entry: "bin/tool.exe", PathDirs: []string{"bin"}},
			{Kind: "node", Version: "2.0.0", Platform: DefaultPlatform, File: "node-2.zip", SHA256: sha2, Root: "pkg-v2", Entry: "bin/tool.exe", PathDirs: []string{"bin"}},
		},
	}
	store := newMemStore()
	service := NewService(store, index, dataDir)
	first, err := service.Install(context.Background(), "node", "1.0.0")
	if err != nil {
		t.Fatalf("Install 1.0.0: %v", err)
	}
	second, err := service.Install(context.Background(), "node", "2.0.0")
	if err != nil {
		t.Fatalf("Install 2.0.0: %v", err)
	}
	return service, store, first, second
}

func TestBindTwoVersionsPerScope(t *testing.T) {
	service, _, first, second := installTwoVersions(t)
	ctx := context.Background()
	if err := service.Bind(ctx, Scope{Kind: ScopeWorkspace, ID: "ws-a"},
		[]Binding{{Kind: "node", Version: "1.0.0"}}); err != nil {
		t.Fatalf("Bind ws-a: %v", err)
	}
	if err := service.Bind(ctx, Scope{Kind: ScopeWorkspace, ID: "ws-b"},
		[]Binding{{Kind: "node", Version: "2.0.0"}}); err != nil {
		t.Fatalf("Bind ws-b: %v", err)
	}

	resolvedA, err := service.Resolve(ctx, Scope{Kind: ScopeWorkspace, ID: "ws-a"})
	if err != nil {
		t.Fatalf("Resolve ws-a: %v", err)
	}
	resolvedB, err := service.Resolve(ctx, Scope{Kind: ScopeWorkspace, ID: "ws-b"})
	if err != nil {
		t.Fatalf("Resolve ws-b: %v", err)
	}
	if !strings.Contains(resolvedA.Env["PATH"], first.RootPath) {
		t.Fatalf("ws-a PATH = %q", resolvedA.Env["PATH"])
	}
	if !strings.Contains(resolvedB.Env["PATH"], second.RootPath) {
		t.Fatalf("ws-b PATH = %q", resolvedB.Env["PATH"])
	}
	if resolvedA.Env["PATH"] == resolvedB.Env["PATH"] {
		t.Fatal("两个作用域的 PATH 不应相同")
	}
}

func TestBindRejectsUnknownVersion(t *testing.T) {
	service, _, _, _ := installTwoVersions(t)
	err := service.Bind(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws"},
		[]Binding{{Kind: "node", Version: "9.9.9"}})
	if !errors.Is(err, ErrNotInManifest) {
		t.Fatalf("err = %v", err)
	}
}

func TestBindRejectsDuplicateKind(t *testing.T) {
	service, _, _, _ := installTwoVersions(t)
	err := service.Bind(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws"},
		[]Binding{{Kind: "node", Version: "1.0.0"}, {Kind: "node", Version: "2.0.0"}})
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("err = %v", err)
	}
}

func TestCatalogShowsPolicy(t *testing.T) {
	service, store, _, _ := installTwoVersions(t)
	store.policy["node@1.0.0"] = "denied"
	entries, err := service.Catalog(context.Background())
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	byVersion := map[string]CatalogEntry{}
	for _, entry := range entries {
		byVersion[entry.Version] = entry
	}
	if got := byVersion["1.0.0"]; got.Policy != "denied" || got.Status != "installed" {
		t.Fatalf("1.0.0 = %+v", got)
	}
	if got := byVersion["2.0.0"]; got.Status != "installed" {
		t.Fatalf("2.0.0 = %+v", got)
	}
}
