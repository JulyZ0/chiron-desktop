package pathresolve

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---------- Resolve ----------

// **完整存在的路径**。
func TestResolveExisting(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(file)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("应是绝对路径：%q", got)
	}
	// **文件存在，内容可读**
	if _, statErr := os.Stat(got); statErr != nil {
		t.Fatalf("应指向存在的文件：%v", statErr)
	}
}

// **不存在的路径也返回绝对路径**。
func TestResolveMissing(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does", "not", "exist.txt")

	got, err := Resolve(missing)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("应是绝对路径：%q", got)
	}
	// **末几段被拼回**
	if !strings.HasSuffix(got, filepath.Join("does", "not", "exist.txt")) {
		t.Fatalf("应保留剩余部分：%q", got)
	}
}

// **相对路径也能解析**。
func TestResolveRelative(t *testing.T) {
	got, err := Resolve(".")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("应是绝对路径：%q", got)
	}
}

// 空路径。
func TestResolveEmpty(t *testing.T) {
	got, err := Resolve("")

	// **空路径的 Abs 是当前目录，不报错**
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got == "" {
		t.Fatal("不该返回空")
	}
}

// ---------- 已存在前缀的关键行为 ----------

// **不存在的末段 + 符号链接祖先**。
func TestResolveExistingPrefix(t *testing.T) {
	parent := t.TempDir()
	inside := filepath.Join(parent, "inside")
	outside := filepath.Join(parent, "outside")
	for _, dir := range []string{inside, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	link := filepath.Join(inside, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("此平台不支持符号链接")
	}

	// **末段不存在，但祖先 `escape` 是符号链接**
	target := filepath.Join(link, "newdir")

	got, err := Resolve(target)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **应解析到根外**
	want := filepath.Join(outside, "newdir")
	if !samePath(got, want) {
		t.Fatalf("应解析到根外：%q，期望 %q", got, want)
	}

	// **对照：纯 Abs 会留在根内**（这里必须做字面比较，samePath 会把
	// 两边都解析成真实路径，反而看不出 Resolve 是否展开符号链接）
	naive, _ := filepath.Abs(target)
	if strings.EqualFold(filepath.Clean(naive), filepath.Clean(got)) {
		t.Fatal("解析结果不该与纯 Abs 相同")
	}
}

// **多级符号链接**。
func TestResolveNestedSymlinks(t *testing.T) {
	parent := t.TempDir()
	real := filepath.Join(parent, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	// **两级链接：a -> b, b -> real**
	linkB := filepath.Join(parent, "b")
	if err := os.Symlink(real, linkB); err != nil {
		t.Skip("此平台不支持符号链接")
	}
	linkA := filepath.Join(parent, "a")
	if err := os.Symlink(linkB, linkA); err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(linkA)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **完全解析到 real**
	if !samePath(got, real) {
		t.Fatalf("应完全解析：%q，期望 %q", got, real)
	}
}

// ---------- ResolveAbsolute ----------

// **不做 Abs、不返回 error**。
func TestResolveAbsolute(t *testing.T) {
	dir := t.TempDir()

	got := ResolveAbsolute(dir)

	if !samePath(got, dir) {
		t.Fatalf("不对：%q vs %q", got, dir)
	}
}

// **不存在的绝对路径**。
func TestResolveAbsoluteMissing(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope", "deep.txt")

	got := ResolveAbsolute(missing)

	// **末段保留**
	if !strings.HasSuffix(got, "deep.txt") {
		t.Fatalf("应保留末段：%q", got)
	}
}

// ---------- IsWithin ----------

// **基本判定**。
func TestIsWithin(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "a", "b")

	// 相等
	if !IsWithin(root, root) {
		t.Fatal("自身应在内")
	}
	// 子路径
	if !IsWithin(root, filepath.Join(root, "c")) {
		t.Fatal("子路径应在内")
	}
	if !IsWithin(root, filepath.Join(root, "c", "d")) {
		t.Fatal("孙路径应在内")
	}
	// 父路径
	if IsWithin(root, filepath.Join(string(filepath.Separator), "a")) {
		t.Fatal("父路径不该在内")
	}
	// **前缀相似的兄弟**
	if IsWithin(root, root+"c") {
		t.Fatal("前缀相似的兄弟不该在内")
	}
}

// **不能只用 HasPrefix**。
func TestIsWithinPrefixSibling(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "a", "b")

	// `/a/bc` 以 `/a/b` 开头
	sibling := root + "c"

	if IsWithin(root, sibling) {
		t.Fatal("前缀相似的兄弟必须被拒")
	}
	// **对照：HasPrefix 会误判**
	if !strings.HasPrefix(sibling, root) {
		t.Fatal("样本应确实以 root 开头")
	}
}

// **`..` 路径**。
func TestIsWithinTraversal(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "a", "b")

	if IsWithin(root, filepath.Join(root, "..", "c")) {
		t.Fatal("穿越路径不该在内")
	}
}

// **Windows 大小写**（仅在 Windows 上验证行为）。
func TestIsWithinCaseSensitivity(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 上验证")
	}
	root := filepath.Join(string(filepath.Separator), "A", "B")
	target := filepath.Join(string(filepath.Separator), "a", "b")

	// **`filepath.Rel` 在 Windows 上自己处理大小写**
	got := IsWithin(root, target)
	// 记录实际行为（不强断言，因为 Rel 的大小写处理是平台相关的）
	t.Logf("Windows 大小写差异：IsWithin(%q, %q) = %v", root, target, got)
}

// ---------- ResolveWithin ----------

// **三步组合**。
func TestResolveWithin(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "sub", "file.txt")

	got, within, err := ResolveWithin(root, inside)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !within {
		t.Fatalf("应在根内：%q", got)
	}
}

// **根外被拒**。
func TestResolveWithinOutside(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	_, within, err := ResolveWithin(root, outside)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if within {
		t.Fatal("根外不该判为在内")
	}
}

// **符号链接逃逸被拒**。
func TestResolveWithinSymlinkEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	outside := filepath.Join(parent, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("此平台不支持符号链接")
	}

	// **末段不存在的逃逸**
	_, within, err := ResolveWithin(root, filepath.Join(link, "new.txt"))

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if within {
		t.Fatal("符号链接逃逸必须被拒")
	}
}

// ---------- 端到端 ----------

// 一次完整的「安全拼接」链。
func TestPathResolveEndToEnd(t *testing.T) {
	root := t.TempDir()

	// 1. **合法相对路径**
	target := filepath.Join(root, "sub", "file.txt")
	resolved, within, err := ResolveWithin(root, target)
	if err != nil || !within {
		t.Fatalf("应通过：%v %v", err, within)
	}

	// 2. **穿越尝试**
	escape := filepath.Join(root, "..", "escape.txt")
	resolved, within, err = ResolveWithin(root, escape)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if within {
		t.Fatalf("穿越应被拒：%q", resolved)
	}

	// 3. **前缀相似的兄弟**
	sibling := root + "-evil"
	resolved, within, _ = ResolveWithin(root, sibling)
	if within {
		t.Fatalf("前缀相似应被拒：%q", resolved)
	}
}

// 一次「不存在的目标也要安全」的链。
func TestPathResolveNonexistentTargetEndToEnd(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	outside := filepath.Join(parent, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("此平台不支持符号链接")
	}

	// **目标是「将要创建」的目录**
	target := filepath.Join(link, "will-be-created")

	// 1. **解析到根外**
	resolved, err := Resolve(target)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !samePath(resolved, filepath.Join(outside, "will-be-created")) {
		t.Fatalf("应解析到根外：%q", resolved)
	}

	// 2. **包含检查拒绝**
	_, within, _ := ResolveWithin(root, target)
	if within {
		t.Fatal("必须拒绝")
	}
}

// samePath 比较两个路径是否指向同一个位置（平台无关）。
//
// 两边都解析到真实路径再比：Windows 的 `t.TempDir()` 可能返回 8.3 短名
// （`C:\Users\RUNNER~1\...`），而 `Resolve` 返回长名；直接字符串比较会在
// 这类环境里误报。`ResolveAbsolute` 对不存在的末段也会解析已存在的前缀。
func samePath(a, b string) bool {
	a = ResolveAbsolute(filepath.Clean(a))
	b = ResolveAbsolute(filepath.Clean(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
