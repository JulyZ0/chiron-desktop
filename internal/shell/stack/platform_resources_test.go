package stack

import (
	"os"
	"path/filepath"
	"testing"
)

// 安装包布局：`<install>/chiron-desktop.exe` + `<install>/resources/{pg,redis}`。
//
// 这条曾经是错的：`defaultResourcesDir()` 只返回 exe 所在目录，没拼 `resources`，
// 于是装好的程序判定"内置 PG/Redis 缺失"，回退已弃用的 Python 引导器，
// 网关永不注入，前端满屏 `gateway not ready`。三种布局都要钉住。

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolveResourcesFromExeDirInstallerLayout(t *testing.T) {
	install := t.TempDir()
	touch(t, filepath.Join(install, "resources", "pg", "bin", "initdb.exe"))
	touch(t, filepath.Join(install, "resources", "redis", "redis-server.exe"))

	got := resolveResourcesFromExeDir(install)
	want := filepath.Join(install, "resources")
	if got != want {
		t.Fatalf("安装包布局应指向 resources 子目录：\n got %q\nwant %q", got, want)
	}
}

func TestResolveResourcesFromExeDirFlatLayout(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "pg", "bin", "initdb.exe"))

	if got := resolveResourcesFromExeDir(dir); got != dir {
		t.Fatalf("扁平布局应返回 exe 目录：%q", got)
	}
}

func TestResolveResourcesFromExeDirRedisOnly(t *testing.T) {
	// 只有 redis（没 pg）也算安装包布局：判定"是不是资源根"不该要求两样都在，
	// 否则只装了 redis 的旧产物又会被打回扁平分支。
	install := t.TempDir()
	touch(t, filepath.Join(install, "resources", "redis", "redis-server.exe"))

	if got := resolveResourcesFromExeDir(install); got != filepath.Join(install, "resources") {
		t.Fatalf("只有 redis 时也应识别为资源根：%q", got)
	}
}

func TestResolveResourcesFromExeDirIgnoresBareResourcesDir(t *testing.T) {
	// `resources/` 存在但没有 pg/redis（比如只有 web 产物）→ 不能当资源根。
	install := t.TempDir()
	if err := os.MkdirAll(filepath.Join(install, "resources", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveResourcesFromExeDir(install); got != install {
		t.Fatalf("空 resources 目录不该被当作资源根：%q", got)
	}
}

func TestResolveResourcesFromExeDirEmptyInput(t *testing.T) {
	if got := resolveResourcesFromExeDir("  "); got != "" {
		t.Fatalf("空输入应返回空：%q", got)
	}
}

func TestUseNativeLocalStackWithInstallerLayout(t *testing.T) {
	// 端到端一点：安装包布局下，自动模式必须选 native（不碰 Python 引导器）。
	install := t.TempDir()
	resources := filepath.Join(install, "resources")
	for _, name := range []string{"initdb.exe", "postgres.exe", "pg_ctl.exe", "pg_isready.exe"} {
		touch(t, filepath.Join(resources, "pg", "bin", name))
	}
	touch(t, filepath.Join(resources, "redis", "redis-server.exe"))

	s := &Stack{opt: Options{ResourcesDir: resources}}
	if !s.useNativeLocalStack() {
		t.Fatal("内置 PG/Redis 都在时必须选 native")
	}
}
