package isolation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------- 模式判定 ----------

// **缺省是 full**。
func TestShadowTryIsLazy(t *testing.T) {
	// nil 元数据
	if ShadowTryIsLazy(nil) {
		t.Fatal("nil 不该是懒模式")
	}

	// **空元数据 → 回落 full**
	if ShadowTryIsLazy(map[string]any{}) {
		t.Fatal("空元数据应是 full")
	}

	// 显式 full
	if ShadowTryIsLazy(map[string]any{"mode": ShadowLazyModeFull}) {
		t.Fatal("full 不该是懒模式")
	}

	// 显式 lazy
	if !ShadowTryIsLazy(map[string]any{"mode": ShadowLazyModeLazy}) {
		t.Fatal("lazy 应是懒模式")
	}
}

// **假值回落到 full**。
func TestShadowTryIsLazyFalsy(t *testing.T) {
	// **空串 → full**
	if ShadowTryIsLazy(map[string]any{"mode": ""}) {
		t.Fatal("空串应回落 full")
	}
	// **nil → full**
	if ShadowTryIsLazy(map[string]any{"mode": nil}) {
		t.Fatal("nil 应回落 full")
	}
	// **0 → full**（Python 的 `0 or "full"`）
	if ShadowTryIsLazy(map[string]any{"mode": 0}) {
		t.Fatal("0 应回落 full")
	}
}

// **大小写敏感**。
func TestShadowTryIsLazyCaseSensitive(t *testing.T) {
	// **大写不认**
	for _, mode := range []string{"LAZY", "Lazy", "lAzy"} {
		if ShadowTryIsLazy(map[string]any{"mode": mode}) {
			t.Errorf("%q 不该被当成懒模式", mode)
		}
	}

	// 对照：小写认
	if !ShadowTryIsLazy(map[string]any{"mode": "lazy"}) {
		t.Fatal("小写应认")
	}
}

// **拼写错误不生效**。
func TestShadowTryIsLazyTypo(t *testing.T) {
	for _, mode := range []string{"lazzy", "laz", "lazy ", " lazy"} {
		if ShadowTryIsLazy(map[string]any{"mode": mode}) {
			t.Errorf("%q 不该生效", mode)
		}
	}
}

// materialized 是 is_lazy 的反面。
func TestShadowIsMaterialized(t *testing.T) {
	if !ShadowIsMaterialized(nil) {
		t.Fatal("nil 应是已物化")
	}
	if !ShadowIsMaterialized(map[string]any{"mode": ShadowLazyModeFull}) {
		t.Fatal("full 应是已物化")
	}
	if ShadowIsMaterialized(map[string]any{"mode": ShadowLazyModeLazy}) {
		t.Fatal("lazy 不该是已物化")
	}
}

// ---------- 真实根 ----------

// **strip**。
func TestShadowRealOf(t *testing.T) {
	// 正常
	root, ok := ShadowRealOf(map[string]any{"real_root": "/real/path"})
	if !ok || root != "/real/path" {
		t.Fatalf("不对：%q %v", root, ok)
	}

	// **去空白**
	root, ok = ShadowRealOf(map[string]any{"real_root": "  /real/path  "})
	if !ok || root != "/real/path" {
		t.Fatalf("应去空白：%q", root)
	}

	// 缺失
	if _, ok := ShadowRealOf(map[string]any{}); ok {
		t.Fatal("缺失应无根")
	}
	// nil 元数据
	if _, ok := ShadowRealOf(nil); ok {
		t.Fatal("nil 应无根")
	}
	// **纯空白**
	if _, ok := ShadowRealOf(map[string]any{"real_root": "   "}); ok {
		t.Fatal("空白应无根")
	}
	// nil 值
	if _, ok := ShadowRealOf(map[string]any{"real_root": nil}); ok {
		t.Fatal("nil 值应无根")
	}
}

// **只有懒模式才有回退**。
func TestShadowFallbackFor(t *testing.T) {
	// **非懒模式 + 有真实根 → 无回退**
	_, ok := ShadowFallbackFor(map[string]any{
		"mode": ShadowLazyModeFull, "real_root": "/real",
	})
	if ok {
		t.Fatal("非懒模式不该有回退")
	}

	// **懒模式 + 有真实根 → 有回退**
	root, ok := ShadowFallbackFor(map[string]any{
		"mode": ShadowLazyModeLazy, "real_root": "/real",
	})
	if !ok || root != "/real" {
		t.Fatalf("应有回退：%q %v", root, ok)
	}

	// **懒模式 + 无真实根 → 无回退**
	if _, ok := ShadowFallbackFor(map[string]any{
		"mode": ShadowLazyModeLazy,
	}); ok {
		t.Fatal("无真实根不该有回退")
	}

	// nil
	if _, ok := ShadowFallbackFor(nil); ok {
		t.Fatal("nil 不该有回退")
	}
}

// ---------- 命令拒绝 ----------

// **话术的三处要点**。
func TestShadowLazyShellDenialText(t *testing.T) {
	text := ShadowLazyShellDenial

	// 1. **说明为什么假失败**
	if !strings.Contains(text, "假失败") {
		t.Fatal("应说明假失败")
	}
	if !strings.Contains(text, "未物化") {
		t.Fatal("应解释未物化")
	}

	// 2. **给出具体动作与耗时**
	if !strings.Contains(text, "物化全部文件") {
		t.Fatal("应给出动作")
	}
	if !strings.Contains(text, "6–9 s") {
		t.Fatal("应给出耗时")
	}

	// 3. **给出替代方案**
	if !strings.Contains(text, "文件工具") {
		t.Fatal("应给出替代")
	}

	// **有固定前缀便于识别**
	if !strings.HasPrefix(text, "shadow_lazy_shell:") {
		t.Fatal("应有固定前缀")
	}
}

// **三道，全满足才拒**。
func TestShouldDenyLazyShell(t *testing.T) {
	lazyMeta := map[string]any{"mode": ShadowLazyModeLazy}

	// **全满足 → 拒**
	text, deny := ShouldDenyLazyShell("/shadow", "proj", lazyMeta, true)
	if !deny {
		t.Fatal("应拒绝")
	}
	if text != ShadowLazyShellDenial {
		t.Fatalf("话术不对：%q", text)
	}

	// **1. 无影子根 → 不拒**
	if _, deny := ShouldDenyLazyShell("", "proj", lazyMeta, true); deny {
		t.Fatal("无影子根不该拒")
	}
	if _, deny := ShouldDenyLazyShell("   ", "proj", lazyMeta, true); deny {
		t.Fatal("空白影子根不该拒")
	}

	// **2. 无项目 ID → 不拒**
	if _, deny := ShouldDenyLazyShell("/shadow", "", lazyMeta, true); deny {
		t.Fatal("无项目 ID 不该拒")
	}

	// **3. 无元数据 → 不拒**
	if _, deny := ShouldDenyLazyShell("/shadow", "proj", nil, false); deny {
		t.Fatal("无元数据不该拒")
	}
	if _, deny := ShouldDenyLazyShell("/shadow", "proj", nil, true); deny {
		t.Fatal("nil 元数据不该拒")
	}

	// **非懒模式 → 不拒**
	if _, deny := ShouldDenyLazyShell("/shadow", "proj",
		map[string]any{"mode": ShadowLazyModeFull}, true); deny {
		t.Fatal("full 模式不该拒")
	}
}

// ---------- 读根 ----------

// **四支**。
func TestShadowReadRoots(t *testing.T) {
	worktree := t.TempDir()
	realRoot := t.TempDir()

	// **懒模式 + 真实根存在**
	got, fallback, hasFallback := ShadowReadRoots(worktree, map[string]any{
		"mode": ShadowLazyModeLazy, "real_root": realRoot,
	})
	if !hasFallback {
		t.Fatal("应有回退")
	}
	if got != worktree || fallback != realRoot {
		t.Fatalf("根不对：%q %q", got, fallback)
	}

	// **真实根不存在 → 无回退**
	got, _, hasFallback = ShadowReadRoots(worktree, map[string]any{
		"mode":      ShadowLazyModeLazy,
		"real_root": filepath.Join(realRoot, "nonexistent"),
	})
	if hasFallback {
		t.Fatal("不存在的真实根不该回退")
	}
	if got != worktree {
		t.Fatalf("应只读 worktree：%q", got)
	}

	// **非懒模式 → 无回退**
	_, _, hasFallback = ShadowReadRoots(worktree, map[string]any{
		"mode": ShadowLazyModeFull, "real_root": realRoot,
	})
	if hasFallback {
		t.Fatal("非懒模式不该回退")
	}

	// 无元数据
	_, _, hasFallback = ShadowReadRoots(worktree, nil)
	if hasFallback {
		t.Fatal("无元数据不该回退")
	}
}

// **真实根是文件不是目录**。
func TestShadowReadRootsNotDir(t *testing.T) {
	worktree := t.TempDir()
	parent := t.TempDir()
	filePath := filepath.Join(parent, "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, hasFallback := ShadowReadRoots(worktree, map[string]any{
		"mode": ShadowLazyModeLazy, "real_root": filePath,
	})

	if hasFallback {
		t.Fatal("文件不该当回退根")
	}
}

// ---------- 读解析 ----------

// **五个返回点**。
func TestResolveShadowRead(t *testing.T) {
	worktree := t.TempDir()
	realRoot := t.TempDir()

	// 1. **无回退 → 原路径**
	path := filepath.Join(worktree, "a.txt")
	if got := ResolveShadowRead(path, worktree, "", false); got != path {
		t.Fatalf("无回应返回原路径：%q", got)
	}

	// **准备：worktree 有已物化的文件**
	materialized := filepath.Join(worktree, "materialized.txt")
	if err := os.WriteFile(materialized, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	// **回退侧也有同名文件（旧内容）**
	if err := os.WriteFile(filepath.Join(realRoot, "materialized.txt"),
		[]byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. **已物化的优先读 worktree**
	got := ResolveShadowRead(materialized, worktree, realRoot, true)
	if got != materialized {
		t.Fatalf("应读 worktree：%q", got)
	}

	// **准备：只有回退侧有的文件**
	onlyReal := filepath.Join(realRoot, "only-real.txt")
	if err := os.WriteFile(onlyReal, []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. **穿透到回退侧**
	target := filepath.Join(worktree, "only-real.txt")
	got = ResolveShadowRead(target, worktree, realRoot, true)
	if got != onlyReal {
		t.Fatalf("应穿透：%q", got)
	}
}

// **两边都不存在 → 原路径**。
func TestResolveShadowReadBothMissing(t *testing.T) {
	worktree := t.TempDir()
	realRoot := t.TempDir()

	target := filepath.Join(worktree, "missing.txt")
	got := ResolveShadowRead(target, worktree, realRoot, true)

	if got != target {
		t.Fatalf("应返回原路径：%q", got)
	}
}

// **不在 worktree 之下 → 原路径**。
func TestResolveShadowReadOutsideWorktree(t *testing.T) {
	worktree := t.TempDir()
	other := t.TempDir()
	realRoot := t.TempDir()

	// 一个在 worktree 之外的路径
	target := filepath.Join(other, "outside.txt")

	got := ResolveShadowRead(target, worktree, realRoot, true)

	if got != target {
		t.Fatalf("不该穿透 worktree 外的路径：%q", got)
	}
}

// **穿越尝试**。
func TestResolveShadowReadTraversal(t *testing.T) {
	worktree := t.TempDir()
	realRoot := t.TempDir()

	// `../escape` 形式的路径
	target := filepath.Join(worktree, "..", "escape.txt")

	got := ResolveShadowRead(target, worktree, realRoot, true)

	// **解析后不在 worktree 下 → 原路径**
	if got != target {
		t.Fatalf("不该穿透：%q", got)
	}
}

// ---------- 列表根 ----------

// **三支**。
func TestResolveShadowListRoots(t *testing.T) {
	worktree := t.TempDir()
	realRoot := t.TempDir()

	// 有回退 → 两个
	roots := ResolveShadowListRoots(worktree, map[string]any{
		"mode": ShadowLazyModeLazy, "real_root": realRoot,
	})
	if len(roots) != 2 {
		t.Fatalf("应有两个根：%v", roots)
	}
	// **worktree 在前**
	if roots[0] != worktree {
		t.Fatalf("worktree 应在先：%v", roots)
	}
	if roots[1] != realRoot {
		t.Fatalf("回退应在后：%v", roots)
	}

	// 无回退 → 一个
	roots = ResolveShadowListRoots(worktree, nil)
	if len(roots) != 1 || roots[0] != worktree {
		t.Fatalf("应只有一个：%v", roots)
	}
}

// ---------- 描述 ----------

func TestDescribeShadowReadMode(t *testing.T) {
	// full
	desc := DescribeShadowReadMode(nil)
	if !strings.Contains(desc, "full") {
		t.Fatalf("应说 full：%q", desc)
	}

	// lazy 有真实根
	desc = DescribeShadowReadMode(map[string]any{
		"mode": ShadowLazyModeLazy, "real_root": "/real",
	})
	if !strings.Contains(desc, "lazy") {
		t.Fatalf("应说 lazy：%q", desc)
	}
	if !strings.Contains(desc, "real root") {
		t.Fatalf("应说真实根：%q", desc)
	}

	// lazy 无真实根
	desc = DescribeShadowReadMode(map[string]any{"mode": ShadowLazyModeLazy})
	if !strings.Contains(desc, "no real root") {
		t.Fatalf("应说无根：%q", desc)
	}
}

func TestDescribeShadowReadResolution(t *testing.T) {
	// 落在 worktree
	desc := DescribeShadowReadResolution("/a/b", "/a/b")
	if !strings.Contains(desc, "worktree") {
		t.Fatalf("应说 worktree：%q", desc)
	}

	// 穿透
	desc = DescribeShadowReadResolution("/a/b", "/real/b")
	if !strings.Contains(desc, "through") {
		t.Fatalf("应说穿透：%q", desc)
	}
	// **不含路径**
	if strings.Contains(desc, "/a/") || strings.Contains(desc, "/real/") {
		t.Fatalf("不该含路径：%q", desc)
	}
}

// ---------- 端到端 ----------

// 懒模式的完整读链。
func TestShadowLazyReadEndToEnd(t *testing.T) {
	worktree := t.TempDir()
	realRoot := t.TempDir()

	// 1. **元数据标记懒模式**
	meta := map[string]any{
		"mode":      ShadowLazyModeLazy,
		"real_root": realRoot,
	}

	// 2. **判定是懒模式**
	if !ShadowTryIsLazy(meta) {
		t.Fatal("应是懒模式")
	}
	if ShadowIsMaterialized(meta) {
		t.Fatal("不该是已物化")
	}

	// 3. **命令该被拒**
	_, deny := ShouldDenyLazyShell(worktree, "proj", meta, true)
	if !deny {
		t.Fatal("应拒绝外部命令")
	}

	// 4. **读根**
	base, fallback, hasFallback := ShadowReadRoots(worktree, meta)
	if !hasFallback || base != worktree || fallback != realRoot {
		t.Fatalf("读根不对：%q %q %v", base, fallback, hasFallback)
	}

	// 5. **列目录看两个根**
	roots := ResolveShadowListRoots(worktree, meta)
	if len(roots) != 2 {
		t.Fatalf("应看两个根：%v", roots)
	}

	// 6. **未物化的文件穿透**
	realFile := filepath.Join(realRoot, "unmaterialized.txt")
	if err := os.WriteFile(realFile, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(worktree, "unmaterialized.txt")
	resolved := ResolveShadowRead(target, worktree, fallback, true)
	if resolved != realFile {
		t.Fatalf("应穿透：%q", resolved)
	}

	// 7. **物化后读 worktree**
	if err := os.WriteFile(target, []byte("materialized"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved = ResolveShadowRead(target, worktree, fallback, true)
	if resolved != target {
		t.Fatalf("应读 worktree：%q", resolved)
	}
}

// full 模式的完整链。
func TestShadowFullReadEndToEnd(t *testing.T) {
	worktree := t.TempDir()
	realRoot := t.TempDir()

	// **full 模式，即使元数据里有 real_root**
	meta := map[string]any{
		"mode":      ShadowLazyModeFull,
		"real_root": realRoot,
	}

	// 1. **不是懒模式**
	if ShadowTryIsLazy(meta) {
		t.Fatal("不该是懒模式")
	}

	// 2. **不拒绝命令**
	if _, deny := ShouldDenyLazyShell(worktree, "proj", meta, true); deny {
		t.Fatal("full 模式不该拒")
	}

	// 3. **无回退**
	_, _, hasFallback := ShadowReadRoots(worktree, meta)
	if hasFallback {
		t.Fatal("full 模式不该回退")
	}

	// 4. **只列 worktree**
	roots := ResolveShadowListRoots(worktree, meta)
	if len(roots) != 1 {
		t.Fatalf("应只一个根：%v", roots)
	}

	// 5. **真实根里有文件也不穿透**
	realFile := filepath.Join(realRoot, "only-real.txt")
	if err := os.WriteFile(realFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(worktree, "only-real.txt")
	resolved := ResolveShadowRead(target, worktree, "", false)
	if resolved != target {
		t.Fatalf("不该穿透：%q", resolved)
	}

	// 6. 描述
	if !strings.Contains(DescribeShadowReadMode(meta), "full") {
		t.Fatal("描述应说 full")
	}
}
