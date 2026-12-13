package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveScoopUsesBinDirs(t *testing.T) {
	store := newMemStore()
	root := t.TempDir()
	store.installs["scoop-jq"] = Install{
		ID: "scoop-jq", Kind: "jq", Version: "1.7.1", Platform: DefaultPlatform,
		RootPath: root, Status: "installed", Backend: "scoop", BinDirs: []string{"bin"},
	}
	store.bindings["workspace:ws-1"] = []Binding{{Kind: "jq", Version: "1.7.1"}}
	service := NewService(store, Index{}, t.TempDir())

	resolved, err := service.Resolve(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws-1"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := filepath.Join(root, "bin")
	if !strings.Contains(resolved.Env["PATH"], want) {
		t.Fatalf("PATH = %q，缺 %q", resolved.Env["PATH"], want)
	}
	if resolved.Env["TEMP"] == "" || resolved.Env["TMP"] == "" {
		t.Fatalf("TEMP/TMP 未注入：%+v", resolved.Env)
	}
	if _, ok := resolved.Env["JAVA_HOME"]; ok {
		t.Fatal("未绑定 java 时不应注入 JAVA_HOME")
	}
}

func TestResolveInjectsScopeIsolation(t *testing.T) {
	store := newMemStore()
	dataDir := t.TempDir()
	root := t.TempDir()
	install := func(kind string) {
		store.installs[kind] = Install{
			ID: kind, Kind: kind, Version: "1.0.0", Platform: DefaultPlatform,
			RootPath: filepath.Join(root, kind), EntryPath: filepath.Join(root, kind, "tool.exe"),
			Status: "installed",
		}
	}
	for _, kind := range []string{"node", "ruby", "go"} {
		install(kind)
	}
	venvPath := filepath.Join(dataDir, "venvs", "test")
	if err := os.MkdirAll(venvPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venvPath, "pyvenv.cfg"), []byte("home = "+root+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := Scope{Kind: ScopeWorkspace, ID: "ws-env"}
	store.venvs = append(store.venvs, Venv{
		ID: "v1", ScopeKind: scope.Kind, ScopeID: scope.ID,
		BaseKind: "python", BaseVersion: "3.12.0", VenvPath: venvPath,
	})
	store.bindings["workspace:ws-env"] = []Binding{
		{Kind: "node", Version: "1.0.0", Position: 0},
		{Kind: "ruby", Version: "1.0.0", Position: 1},
		{Kind: "go", Version: "1.0.0", Position: 2},
	}
	service := NewService(store, Index{}, dataDir)

	resolved, err := service.Resolve(context.Background(), scope)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.Env["VIRTUAL_ENV"] != venvPath {
		t.Fatalf("VIRTUAL_ENV = %q", resolved.Env["VIRTUAL_ENV"])
	}
	if resolved.Env["PYTHONNOUSERSITE"] != "1" {
		t.Fatal("有 venv 时应设置 PYTHONNOUSERSITE=1")
	}
	if !strings.HasPrefix(resolved.Env["PATH"], filepath.Join(venvPath, "Scripts")) {
		t.Fatalf("PATH 应以 venv Scripts 开头：%q", resolved.Env["PATH"])
	}
	if resolved.Env["npm_config_prefix"] == "" {
		t.Fatal("绑定 node 时应注入 npm_config_prefix")
	}
	if resolved.Env["GEM_HOME"] == "" || resolved.Env["GEM_HOME"] != resolved.Env["GEM_PATH"] {
		t.Fatalf("GEM_HOME/GEM_PATH = %q/%q", resolved.Env["GEM_HOME"], resolved.Env["GEM_PATH"])
	}
	if resolved.Env["GOPATH"] == "" || resolved.Env["GOMODCACHE"] == "" {
		t.Fatalf("GOPATH/GOMODCACHE = %q/%q", resolved.Env["GOPATH"], resolved.Env["GOMODCACHE"])
	}
	if len(resolved.SharedDirs) != 1 || resolved.SharedDirs[0] != resolved.Env["GOMODCACHE"] {
		t.Fatalf("SharedDirs = %+v", resolved.SharedDirs)
	}
	if !strings.Contains(resolved.Env["TEMP"], service.scopeKey(scope)) {
		t.Fatalf("TEMP 未按作用域隔离：%q", resolved.Env["TEMP"])
	}
}

func TestValidateVenv(t *testing.T) {
	base := t.TempDir()
	valid := filepath.Join(t.TempDir(), "venv")
	if err := os.MkdirAll(valid, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(valid, "pyvenv.cfg"), []byte("home = "+base+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateVenv(valid); err != nil {
		t.Fatalf("有效 venv 校验失败：%v", err)
	}

	broken := filepath.Join(t.TempDir(), "venv")
	if err := os.MkdirAll(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "pyvenv.cfg"), []byte("home = "+filepath.Join(base, "gone")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateVenv(broken); !errors.Is(err, ErrVenvBroken) {
		t.Fatalf("err = %v", err)
	}
	if err := ValidateVenv(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, ErrVenvBroken) {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureVenvRejectsUnsupportedKind(t *testing.T) {
	service := NewService(newMemStore(), Index{}, t.TempDir())
	_, err := service.EnsureVenv(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws"}, "node", "1.0.0")
	if !errors.Is(err, ErrVenvUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

// TestEnsureVenvLifecycle 需要本机 Python；没有则跳过。
func TestEnsureVenvLifecycle(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		t.Skip("本机没有 python，跳过 venv 集成测试")
	}
	if abs, err := filepath.Abs(python); err == nil {
		python = abs
	}
	dataDir := t.TempDir()
	store := newMemStore()
	store.installs["python"] = Install{
		ID: "python", Kind: "python", Version: "3.12.0", Platform: DefaultPlatform,
		RootPath: filepath.Dir(python), EntryPath: python, Status: "installed",
	}
	service := NewService(store, Index{}, dataDir)
	scope := Scope{Kind: ScopeWorkspace, ID: "ws-venv"}

	venv, err := service.EnsureVenv(context.Background(), scope, "python", "3.12.0")
	if err != nil {
		t.Fatalf("EnsureVenv: %v", err)
	}
	if venv.VenvPath != service.VenvDir(scope) {
		t.Fatalf("VenvPath = %q", venv.VenvPath)
	}
	if err := ValidateVenv(venv.VenvPath); err != nil {
		t.Fatalf("新建 venv 校验失败：%v", err)
	}
	if _, found, err := store.VenvByScope(context.Background(), scope); err != nil || !found {
		t.Fatalf("venv 未写入 store：found=%v err=%v", found, err)
	}
	if _, err := service.EnsureVenv(context.Background(), scope, "python", "3.12.0"); err != nil {
		t.Fatalf("复用已有 venv 失败：%v", err)
	}

	// 卸载 base 前必须拒绝：仍有 venv 引用。
	if err := service.Uninstall(context.Background(), "python"); !errors.Is(err, ErrVenvBaseInUse) {
		t.Fatalf("err = %v, want ErrVenvBaseInUse", err)
	}

	if err := os.RemoveAll(venv.VenvPath); err != nil {
		t.Fatal(err)
	}
	if _, err := service.EnsureVenv(context.Background(), scope, "python", "3.12.0"); !errors.Is(err, ErrVenvBroken) {
		t.Fatalf("损坏的 venv 应返回 ErrVenvBroken：%v", err)
	}
}
