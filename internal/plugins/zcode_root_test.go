package plugins

import (
	"os"
	"path/filepath"
	"testing"
)

// **环境变量覆盖一切**。
func TestResolveZcodeRootEnvOverride(t *testing.T) {
	override := t.TempDir()
	t.Setenv(ZcodeBundledRootEnv, override)

	got := ResolveZcodeRoot()

	if got != override {
		t.Fatalf("应取环境变量：%q", got)
	}
}

// **环境变量指向不存在的目录时返回空**。
//
// 这是刻意的：一个显式配置错了的路径不该被「回退到默认」掩盖。
func TestResolveZcodeRootEnvInvalid(t *testing.T) {
	t.Setenv(ZcodeBundledRootEnv, filepath.Join(t.TempDir(), "does-not-exist"))

	got := ResolveZcodeRoot()

	if got != "" {
		t.Fatalf("显式配置无效应返回空，而不是回退：%q", got)
	}
}

// **无环境变量时从工作目录找 bundled/zcode-plugins**。
func TestResolveZcodeRootFromWorkDir(t *testing.T) {
	// **清掉环境变量，让候选生效**
	t.Setenv(ZcodeBundledRootEnv, "")

	base := t.TempDir()
	bundled := filepath.Join(base, "bundled", "zcode-plugins")
	if err := os.MkdirAll(bundled, 0o755); err != nil {
		t.Fatal(err)
	}

	// **切到临时工作目录**
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(base); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })

	got := ResolveZcodeRoot()

	// **可执行文件同级那个候选不存在，所以应该命中工作目录那个**
	if got == "" {
		t.Fatal("应找到工作目录下的 bundled/zcode-plugins")
	}
	// **路径应指向那个目录**
	if filepath.Base(filepath.Dir(got)) != "bundled" {
		t.Fatalf("路径不对：%q", got)
	}
}

// **全都不存在时返回空**。
func TestResolveZcodeRootNothing(t *testing.T) {
	t.Setenv(ZcodeBundledRootEnv, "")

	base := t.TempDir()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(base); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })

	got := ResolveZcodeRoot()

	// **可执行文件同级与临时工作目录都没有 bundled/zcode-plugins**
	if got != "" {
		t.Fatalf("应返回空：%q", got)
	}
}

// ---------- zcodeRootCandidates ----------

// **两个候选，可执行文件优先**。
func TestZcodeRootCandidates(t *testing.T) {
	got := zcodeRootCandidates()

	if len(got) != 2 {
		t.Fatalf("应有两个候选：%v", got)
	}
	// **都以 bundled/zcode-plugins 结尾**
	for _, candidate := range got {
		if filepath.Base(candidate) != "zcode-plugins" {
			t.Fatalf("候选路径不对：%q", candidate)
		}
		if filepath.Base(filepath.Dir(candidate)) != "bundled" {
			t.Fatalf("候选结构不对：%q", candidate)
		}
	}
	// **第一个来自可执行文件（在 go test 下是测试二进制）**
	if !filepath.IsAbs(got[0]) {
		t.Fatalf("第一个应是绝对路径：%q", got[0])
	}
}

// ---------- 与真实仓库的对照 ----------

// **本仓库的 bundled/zcode-plugins 应当存在**。
//
// 这是个「事实检查」而不是行为测试：Python 的 bundled_plugins_root()
// 默认指向仓库根的 bundled/zcode-plugins，那个目录在本仓是 423 个
// 被 git 跟踪的文件。如果它消失了，说明分发结构变了，那切片的前提
// 也就不成立。
func TestRepoHasBundledZcodePlugins(t *testing.T) {
	// **从包目录向上找到仓库根**
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Join(wd, "..", "..")
	bundled := filepath.Join(repoRoot, "bundled", "zcode-plugins")

	info, err := os.Stat(bundled)
	if err != nil || !info.IsDir() {
		t.Skipf("不做硬断言（可能是源码分发包）：%v", err)
	}

	// **manifest.json 必须在**（LoadZcodePackages 依赖它）
	manifest := filepath.Join(bundled, "manifest.json")
	if _, err := os.Stat(manifest); err != nil {
		t.Fatalf("manifest.json 缺失：%v", err)
	}
}
