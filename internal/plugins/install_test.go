package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestInstallPluginFromLocalDir(t *testing.T) {
	root := t.TempDir()
	source := t.TempDir()
	writeTestFile(t, filepath.Join(source, "skills", "demo", "SKILL.md"), "# demo")
	writeTestFile(t, filepath.Join(source, "plugin.json"), `{"version":"1.2.3","license":"MIT"}`)

	result, err := InstallPlugin(context.Background(), InstallRequest{
		Source: source,
		Name:   "demo-plugin",
		Root:   root,
	})
	if err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}
	if result.Name != "demo-plugin" || result.SHA256 == "" {
		t.Fatalf("result=%+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "demo-plugin", "skills", "demo", "SKILL.md")); err != nil {
		t.Fatalf("安装目录缺少技能文件：%v", err)
	}

	packages := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true})
	if len(packages) != 1 {
		t.Fatalf("单清单应只返回一个包：%+v", packages)
	}
	pkg := packages[0]
	if pkg.Name != "demo-plugin" || !pkg.Loadable() {
		t.Fatalf("包不可加载：%+v", pkg)
	}
	if pkg.Version != "1.2.3" || pkg.License != "MIT" {
		t.Fatalf("元数据未写入清单：%+v", pkg)
	}
	if pkg.Skills != "skills" {
		t.Fatalf("skills 字段=%q", pkg.Skills)
	}
}

func TestInstallPluginRejectsExisting(t *testing.T) {
	root := t.TempDir()
	source := t.TempDir()
	writeTestFile(t, filepath.Join(source, "skills", "x", "SKILL.md"), "# x")

	if _, err := InstallPlugin(context.Background(), InstallRequest{
		Source: source, Name: "x", Root: root,
	}); err != nil {
		t.Fatalf("首次安装: %v", err)
	}
	_, err := InstallPlugin(context.Background(), InstallRequest{
		Source: source, Name: "x", Root: root,
	})
	if !errors.Is(err, ErrPluginExists) {
		t.Fatalf("应拒绝重复安装：%v", err)
	}
}

func TestInstallPluginRejectsTraversalName(t *testing.T) {
	source := t.TempDir()
	writeTestFile(t, filepath.Join(source, "skills", "x", "SKILL.md"), "# x")

	_, err := InstallPlugin(context.Background(), InstallRequest{
		Source: source, Name: "../evil", Root: t.TempDir(),
	})
	if !errors.Is(err, ErrInvalidPluginSource) {
		t.Fatalf("应拒绝路径穿越名称：%v", err)
	}
}

func TestInstallPluginRejectsEmptyTree(t *testing.T) {
	_, err := InstallPlugin(context.Background(), InstallRequest{
		Source: t.TempDir(), Name: "empty", Root: t.TempDir(),
	})
	if !errors.Is(err, ErrInvalidPluginSource) {
		t.Fatalf("应拒绝没有插件入口的目录：%v", err)
	}
}

func TestInstallPluginRejectsSymlink(t *testing.T) {
	source := t.TempDir()
	writeTestFile(t, filepath.Join(source, "skills", "x", "SKILL.md"), "# x")
	if err := os.Symlink(filepath.Join(source, "skills"), filepath.Join(source, "linked")); err != nil {
		t.Skipf("当前环境不能创建符号链接：%v", err)
	}

	_, err := InstallPlugin(context.Background(), InstallRequest{
		Source: source, Name: "linked", Root: t.TempDir(),
	})
	if !errors.Is(err, ErrInvalidPluginSource) {
		t.Fatalf("应拒绝符号链接：%v", err)
	}
}

func TestZcodeRootsIncludesUserAndBundled(t *testing.T) {
	dataDir := t.TempDir()
	bundled := t.TempDir()
	t.Setenv(PluginDataDirEnv, dataDir)
	t.Setenv(ZcodeBundledRootEnv, bundled)
	if err := os.MkdirAll(UserZcodeRoot(), 0o755); err != nil {
		t.Fatalf("mkdir user root: %v", err)
	}

	roots := ZcodeRoots()
	if len(roots) != 2 {
		t.Fatalf("roots=%+v", roots)
	}
	if roots[0] != UserZcodeRoot() {
		t.Fatalf("用户根应优先：%+v", roots)
	}
}
