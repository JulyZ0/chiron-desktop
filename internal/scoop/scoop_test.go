package scoop

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// venvRuntimeStore 模拟 runtime_venvs 里仍有 python base 的引用。
type venvRuntimeStore struct {
	noopRuntimeStore
	lastVersion string
}

func (v *venvRuntimeStore) VenvsByBase(_ context.Context, kind, version string) ([]runtimepkg.Venv, error) {
	v.lastVersion = version
	return []runtimepkg.Venv{{
		ScopeKind:   runtimepkg.ScopeWorkspace,
		ScopeID:     "ws-a",
		BaseKind:    kind,
		BaseVersion: "3.14.1",
		VenvPath:    filepath.Join("venvs", "ws-a"),
	}}, nil
}

func TestUninstallRejectsVenvReference(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
	}{
		{"explicit version", "3.14.1"},
		{"all versions", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &venvRuntimeStore{}
			service := NewService(Config{DataDir: t.TempDir()}, nil, store, nil)
			err := service.Uninstall(context.Background(), "python", tc.version)
			if !errors.Is(err, ErrInUse) {
				t.Fatalf("err=%v, want ErrInUse", err)
			}
			var inUse *InUseError
			if !errors.As(err, &inUse) {
				t.Fatalf("err=%T, want *InUseError", err)
			}
			if len(inUse.Venvs) != 1 || inUse.Venvs[0].ScopeID != "ws-a" {
				t.Fatalf("Venvs=%+v", inUse.Venvs)
			}
			if len(inUse.Scopes) != 1 || inUse.Scopes[0].ID != "ws-a" {
				t.Fatalf("Scopes=%+v", inUse.Scopes)
			}
			if !strings.Contains(err.Error(), "venv") || !strings.Contains(err.Error(), "workspace/ws-a") {
				t.Fatalf("错误信息未说明 venv 引用：%v", err)
			}
			if tc.version == "" && store.lastVersion != "" {
				t.Fatalf("version 为空时应按 kind 查全部版本，实际传了 %q", store.lastVersion)
			}
		})
	}
}

func TestPartialInstallError(t *testing.T) {
	base := errors.New("db down")
	err := &PartialInstallError{App: "demo", Version: "1.2.3", Err: base}
	text := err.Error()
	for _, want := range []string{"demo@1.2.3", "已安装到磁盘", "扫描磁盘重建登记", "db down"} {
		if !strings.Contains(text, want) {
			t.Fatalf("PartialInstallError 缺少 %q：%s", want, text)
		}
	}
	if !errors.Is(err, base) {
		t.Fatal("PartialInstallError 应保留底层错误")
	}
}

func TestPersistNotes(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	service := NewService(cfg, nil, nil, nil)
	if notes := service.persistNotes("demo"); len(notes) != 0 {
		t.Fatalf("空 persist 不应告警：%v", notes)
	}
	persistDir := filepath.Join(cfg.Root(), "persist", "demo")
	if err := os.MkdirAll(persistDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(persistDir, "config.json"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	notes := service.persistNotes("demo")
	if len(notes) != 1 {
		t.Fatalf("notes=%v, want 1", notes)
	}
	if !strings.Contains(notes[0], "persist 目录非空") || !strings.Contains(notes[0], "1 个文件") {
		t.Fatalf("告警文案缺少文件统计：%s", notes[0])
	}
}

func TestStatusReportsMissingVendor(t *testing.T) {
	t.Setenv("CHIRON_SCOOP_VENDOR", "")
	service := NewService(Config{DataDir: t.TempDir()}, nil, nil, nil)
	status, err := service.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, note := range status.Notes {
		if strings.Contains(note, "缺少 Scoop 本体") && strings.Contains(note, "scoop-vendor.zip") {
			found = true
		}
	}
	if !found {
		t.Fatalf("notes 未逐项指出缺失的 vendor：%v", status.Notes)
	}
}

func TestAppsReportsPersistUsage(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{DataDir: dataDir}
	writeApp := func(name, version, manifest string) {
		dir := filepath.Join(cfg.AppsDir(), name, version)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeApp("demo", "1.0.0", `{"version":"1.0.0","bin":["demo.exe"]}`)
	writeApp("clean", "1.0.0", `{"version":"1.0.0","bin":["clean.exe"]}`)
	persistDir := filepath.Join(cfg.Root(), "persist", "demo", "config")
	if err := os.MkdirAll(persistDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(persistDir, "settings.json"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewService(cfg, nil, nil, nil)
	apps, err := service.Apps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 2 {
		t.Fatalf("apps=%d, want 2", len(apps))
	}
	for _, app := range apps {
		switch app.Name {
		case "demo":
			if app.PersistFiles != 1 || app.PersistBytes != 5 {
				t.Fatalf("demo persist=%d files/%d bytes, want 1/5", app.PersistFiles, app.PersistBytes)
			}
		case "clean":
			if app.PersistFiles != 0 || app.PersistBytes != 0 {
				t.Fatalf("clean persist=%d files/%d bytes, want 0", app.PersistFiles, app.PersistBytes)
			}
		}
	}
}

func writeVendorZip(t *testing.T, path string, withLibexec bool) {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	files := map[string]string{
		"scoop.ps1":    "#Requires -Version 5\n",
		"lib/core.ps1": "",
	}
	if withLibexec {
		files["libexec/scoop-bucket.ps1"] = ""
	}
	for name, content := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureBootstrapCreatesScoopDirs(t *testing.T) {
	t.Setenv("CHIRON_SCOOP_VENDOR", "")
	dataDir := t.TempDir()
	vendor := filepath.Join(dataDir, "scoop-vendor.zip")
	writeVendorZip(t, vendor, true)
	cfg := Config{DataDir: dataDir, VendorPath: vendor}
	service := &Service{Config: cfg.WithDefaults()}
	// Runner 为 nil 时会在 bucket add 前返回；本测试只关心目录与 vendored 本体。
	_, _ = service.EnsureBootstrap(context.Background())
	for _, dir := range []string{cfg.ShimsDir(), cfg.PersistDir()} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("%s 未创建：%v", dir, err)
		}
	}
	if !fileExists(filepath.Join(cfg.ScoopDir(), "libexec", "scoop-bucket.ps1")) {
		t.Fatal("vendor 的 libexec 未被解包")
	}
}

func TestEnsureBootstrapReinstallsVendorWithoutLibexec(t *testing.T) {
	t.Setenv("CHIRON_SCOOP_VENDOR", "")
	dataDir := t.TempDir()
	vendor := filepath.Join(dataDir, "scoop-vendor.zip")
	writeVendorZip(t, vendor, true)
	cfg := Config{DataDir: dataDir, VendorPath: vendor}
	// 伪造旧版已解包本体：只有 scoop.ps1 + lib/core.ps1。
	if err := os.MkdirAll(filepath.Join(cfg.ScoopDir(), "lib"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.ScoopPS1(), []byte("# old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.ScoopDir(), "lib", "core.ps1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	service := &Service{Config: cfg.WithDefaults()}
	_, _ = service.EnsureBootstrap(context.Background())
	if !fileExists(filepath.Join(cfg.ScoopDir(), "libexec", "scoop-bucket.ps1")) {
		t.Fatal("缺 libexec 的旧本体未被重装")
	}
}

func TestInstallVendoredScoopRejectsMissingLibexec(t *testing.T) {
	t.Setenv("CHIRON_SCOOP_VENDOR", "")
	dataDir := t.TempDir()
	vendor := filepath.Join(dataDir, "old-vendor.zip")
	writeVendorZip(t, vendor, false)
	cfg := Config{DataDir: dataDir, VendorPath: vendor}
	service := &Service{Config: cfg.WithDefaults()}
	_, err := service.installVendoredScoop(context.Background())
	if !errors.Is(err, ErrVendorMissing) {
		t.Fatalf("err=%v, want ErrVendorMissing", err)
	}
	if !strings.Contains(err.Error(), "libexec") {
		t.Fatalf("错误信息未指出 libexec：%v", err)
	}
}
