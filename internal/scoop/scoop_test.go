package scoop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	runtimepkg "github.com/JulyZ0/chiron-desktop/internal/runtime"
)

func TestManifestBinDirs(t *testing.T) {
	cases := []struct {
		name string
		bin  string
		want []string
	}{
		{"single", `"foo.exe"`, []string{"."}},
		{"list", `["bin/foo.exe","bin/bar.exe"]`, []string{"bin"}},
		{"object", `{"rg":"bin/rg.exe"}`, []string{"bin"}},
		{"nested", `[["bin/a.exe","a"],{"path":"lib/b.exe","alias":"b"}]`, []string{"bin", "lib"}},
		{"empty", ``, []string{"."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := Manifest{Version: "1.0.0", Bin: []byte(tc.bin)}
			got, err := BinDirs(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("BinDirs=%v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("BinDirs=%v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestManifestRejectsTraversal(t *testing.T) {
	manifest := Manifest{Version: "1.0.0", Bin: []byte(`"../evil.exe"`)}
	if _, err := BinDirs(manifest); err == nil {
		t.Fatal("bin 包含 .. 应当报错")
	}
}

func TestManifestHasScript(t *testing.T) {
	if (Manifest{Version: "1"}).HasScript() {
		t.Fatal("空 installer 不应标记脚本")
	}
	if !(Manifest{Version: "1", Installer: ManifestInstaller{Script: []byte(`["installer.ps1"]`)}}).HasScript() {
		t.Fatal("数组脚本应当被识别")
	}
	if !(Manifest{Version: "1", Installer: ManifestInstaller{Script: []byte(`"installer.ps1"`)}}).HasScript() {
		t.Fatal("字符串脚本应当被识别")
	}
}

func TestManifestPreferArch(t *testing.T) {
	manifest := Manifest{
		Version: "1.0.0",
		URL:     []byte(`"https://example.com/all.zip"`),
		Architecture: map[string]ManifestArch{
			"64bit": {URL: []byte(`"https://example.com/64.zip"`), Bin: []byte(`["bin/x.exe"]`)},
		},
	}
	effective := manifest.PreferArch()
	if got := effective.URLs(); len(got) != 1 || got[0] != "https://example.com/64.zip" {
		t.Fatalf("URLs=%v", got)
	}
	if got, _ := BinDirs(effective); len(got) != 1 || got[0] != "bin" {
		t.Fatalf("BinDirs=%v", got)
	}
}

func TestLocksTryLock(t *testing.T) {
	locks := NewLocks()
	release, ok := locks.TryLock("scoop:foo")
	if !ok {
		t.Fatal("首次 TryLock 应当成功")
	}
	if _, second := locks.TryLock("scoop:foo"); second {
		t.Fatal("同 key 第二次 TryLock 应当失败")
	}
	release()
	release2, ok := locks.TryLock("scoop:foo")
	if !ok {
		t.Fatal("释放后 TryLock 应当成功")
	}
	release2()
}

func TestValidateAppName(t *testing.T) {
	for _, valid := range []string{"ripgrep", "python311", "node-20", "a.b_c+d"} {
		if err := validateAppName(valid); err != nil {
			t.Fatalf("%q 应当合法：%v", valid, err)
		}
	}
	for _, invalid := range []string{"", "..", "a/b", "a b", "a;rm", "-x"} {
		if err := validateAppName(invalid); err == nil {
			t.Fatalf("%q 应当非法", invalid)
		}
	}
}

func TestPreview(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{
		DataDir: dataDir,
		Buckets: []BucketSpec{{Name: "main", URL: "https://example.com/main"}},
	}
	manifest := `{"version":"1.2.3","description":"x","url":"https://example.com/x.zip","hash":"abc","bin":["bin/x.exe"]}`
	manifestPath := filepath.Join(cfg.BucketsDir(), "main", "bucket", "demo.json")
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewService(cfg, nil, nil, nil)
	preview, err := service.Preview(context.Background(), "demo", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Version != "1.2.3" || preview.Bucket != "main" {
		t.Fatalf("preview=%+v", preview)
	}
	if preview.HasScript {
		t.Fatal("没有 installer.script 不应标记脚本")
	}
	if !preview.Pinned {
		t.Fatal("没有记录时 bucket 默认 pin")
	}
	if len(preview.BinDirs) != 1 || preview.BinDirs[0] != "bin" {
		t.Fatalf("BinDirs=%v", preview.BinDirs)
	}
}

func TestInstallRequiresBootstrap(t *testing.T) {
	service := NewService(Config{DataDir: t.TempDir()}, nil, &noopRuntimeStore{}, nil)
	_, err := service.Install(context.Background(), InstallRequest{App: "demo"})
	if !errors.Is(err, ErrNotBootstrapped) {
		t.Fatalf("err=%v, want ErrNotBootstrapped", err)
	}
}

func TestPruneCache(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{DataDir: dataDir, CacheLimitBytes: 5}
	cache := cfg.CacheDir()
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(cache, "old.zip")
	newer := filepath.Join(cache, "new.zip")
	if err := os.WriteFile(old, []byte("1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	service := NewService(cfg, nil, nil, nil)
	candidates, total, err := service.PruneCache(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if total != 20 || len(candidates) == 0 {
		t.Fatalf("total=%d candidates=%d", total, len(candidates))
	}
	if candidates[0].Path != old {
		t.Fatalf("应当先清理最旧文件，得到 %s", candidates[0].Path)
	}
	if _, _, err := service.PruneCache(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("apply 后最旧文件应当被删除")
	}
}

// noopRuntimeStore 只满足接口，测试里不会走到写入路径。
type noopRuntimeStore struct{}

func (n *noopRuntimeStore) Installs(context.Context) ([]runtimepkg.Install, error) { return nil, nil }
func (n *noopRuntimeStore) InstallByKey(context.Context, string, string, string) (runtimepkg.Install, bool, error) {
	return runtimepkg.Install{}, false, nil
}
func (n *noopRuntimeStore) InsertInstall(context.Context, runtimepkg.Install) error { return nil }
func (n *noopRuntimeStore) UpdateInstallStatus(context.Context, string, string, string) error {
	return nil
}
func (n *noopRuntimeStore) MarkVerified(context.Context, string, time.Time) error { return nil }
func (n *noopRuntimeStore) TouchInstall(context.Context, string, time.Time) error { return nil }
func (n *noopRuntimeStore) DeleteInstall(context.Context, string) error           { return nil }
func (n *noopRuntimeStore) Bindings(context.Context, runtimepkg.Scope) ([]runtimepkg.Binding, error) {
	return nil, nil
}
func (n *noopRuntimeStore) ReplaceBindings(context.Context, runtimepkg.Scope, []runtimepkg.Binding) error {
	return nil
}
func (n *noopRuntimeStore) BindingCount(context.Context, string, string) (int, error) {
	return 0, nil
}
func (n *noopRuntimeStore) BindingScopes(context.Context, string, string) ([]runtimepkg.Scope, error) {
	return nil, nil
}
func (n *noopRuntimeStore) PolicyState(context.Context, string, string, string) (string, error) {
	return "", nil
}
func (n *noopRuntimeStore) Components(context.Context, string, string) ([]runtimepkg.Component, error) {
	return nil, nil
}
func (n *noopRuntimeStore) ComponentByKey(context.Context, string, string, string) (runtimepkg.Component, bool, error) {
	return runtimepkg.Component{}, false, nil
}
func (n *noopRuntimeStore) UpsertComponent(context.Context, runtimepkg.Component) error { return nil }
func (n *noopRuntimeStore) Snapshots(context.Context) ([]runtimepkg.Snapshot, error) {
	return nil, nil
}
func (n *noopRuntimeStore) SaveSnapshot(context.Context, runtimepkg.Snapshot) error { return nil }
func (n *noopRuntimeStore) VenvByScope(context.Context, runtimepkg.Scope) (runtimepkg.Venv, bool, error) {
	return runtimepkg.Venv{}, false, nil
}
func (n *noopRuntimeStore) VenvsByBase(context.Context, string, string) ([]runtimepkg.Venv, error) {
	return nil, nil
}
func (n *noopRuntimeStore) UpsertVenv(context.Context, runtimepkg.Venv) error  { return nil }
func (n *noopRuntimeStore) DeleteVenv(context.Context, runtimepkg.Scope) error { return nil }
