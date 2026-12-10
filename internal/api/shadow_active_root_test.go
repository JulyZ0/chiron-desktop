package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShadowSafeComponent(t *testing.T) {
	// 干净的 id 原样保留（不加摘要）。
	if got := ShadowSafeComponent("proj-123_abc.d"); got != "proj-123_abc.d" {
		t.Fatalf("干净 id 不该改：%q", got)
	}
	// 非法字符替换 + 摘要后缀。
	// `项目 A/B` 里中文与空格/斜杠都会变成 `_`，再 trim 掉首尾的 `._-`，
	// 所以结果是 `A_B-<digest>`——这里断言"结果里不含非法字符"比猜具体形状稳。
	got := ShadowSafeComponent("项目 A/B")
	if strings.ContainsAny(got[:strings.LastIndex(got, "-")], "/: ") {
		t.Fatalf("结果里不该残留非法字符：%q", got)
	}
	sum := sha256.Sum256([]byte("项目 A/B"))
	wantSuffix := "-" + hex.EncodeToString(sum[:])[:shadowSafeDigestChars]
	if !strings.HasSuffix(got, wantSuffix) {
		t.Fatalf("清洗后必须带摘要后缀：%q 期望后缀 %q", got, wantSuffix)
	}
	// 空值兜底。
	if got := ShadowSafeComponent("   "); got != "default" {
		t.Fatalf("空值应当 default：%q", got)
	}
	// 长值截断（截断后必然与原值不同 → 带摘要）。
	long := strings.Repeat("a", 200)
	trimmed := ShadowSafeComponent(long)
	if len(trimmed) > shadowSafeComponentMax+1+shadowSafeDigestChars {
		t.Fatalf("应当截断：%d", len(trimmed))
	}
}

func TestShadowSafeComponentAvoidsCollisions(t *testing.T) {
	// 这两个 id 清洗后都是 "a_b"，没有摘要后缀就会撞成同一个目录。
	first := ShadowSafeComponent("a/b")
	second := ShadowSafeComponent("a:b")
	if first == second {
		t.Fatalf("不同 id 撞成同一目录：%q == %q", first, second)
	}
}

func TestShadowProjectDirLayout(t *testing.T) {
	root := t.TempDir()
	dir := ShadowProjectDir(root, "proj-1")
	if dir != filepath.Join(root, "proj-1") {
		t.Fatalf("目录布局不对：%s", dir)
	}
}

func TestLoadShadowMetaAndWorktree(t *testing.T) {
	root := t.TempDir()
	dir := ShadowProjectDir(root, "proj-2")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if meta := LoadShadowMeta(root, "proj-2"); meta != nil {
		t.Fatalf("没有 meta.json 应当 nil：%+v", meta)
	}

	worktree := filepath.Join(dir, "wt-custom")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"worktree": ` + quoteJSON(worktree) + `}`
	if err := os.WriteFile(filepath.Join(dir, shadowMetaFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	meta := LoadShadowMeta(root, "proj-2")
	if meta == nil || meta.Worktree != worktree {
		t.Fatalf("meta 没读出来：%+v", meta)
	}
	if got := ShadowWorktree(root, "proj-2", meta); got != worktree {
		t.Fatalf("应当用 meta 里的 worktree：%s", got)
	}
	// meta 没有 worktree 字段时按约定推。
	if got := ShadowWorktree(root, "proj-2", &ShadowMeta{}); got != filepath.Join(dir, shadowWorktreeDirName) {
		t.Fatalf("约定路径不对：%s", got)
	}
}

func TestLoadShadowMetaBadJSON(t *testing.T) {
	root := t.TempDir()
	dir := ShadowProjectDir(root, "proj-3")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, shadowMetaFileName), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if meta := LoadShadowMeta(root, "proj-3"); meta != nil {
		t.Fatalf("坏 JSON 应当 nil：%+v", meta)
	}
}

func TestActiveShadowRootLocalFallbacks(t *testing.T) {
	// 没有数据库 → 默认配置（非 shadow 模式）→ 直接回真实根。
	if got := ActiveShadowRootLocal(context.Background(), "proj", "/real/root"); got != "/real/root" {
		t.Fatalf("非 shadow 模式应当回真实根：%s", got)
	}
	if got := ActiveShadowRootLocal(context.Background(), "", "/real/root"); got != "/real/root" {
		t.Fatalf("空 project 应当回真实根：%s", got)
	}
	if got := ActiveShadowRootLocal(context.Background(), "proj", ""); got != "" {
		t.Fatalf("空真实根应当原样返回：%s", got)
	}
}

// quoteJSON 是给测试用的小工具（避免为了一个字符串引 json 包）。
func quoteJSON(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + replacer.Replace(value) + `"`
}
