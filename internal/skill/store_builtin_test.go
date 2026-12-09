package skill

import (
	"os"
	"path/filepath"
	"testing"
)

// **内置技能追加在末尾**。
//
// 对应 Python `store.py` 的 `_with_builtin_source(search)`：内置排在
// 所有用户/租户/共享目录之后，所以同名时前面的胜出（用户可覆盖内置）。
func TestResolveSkillRootsIncludesBuiltin(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin-skills")
	if err := os.MkdirAll(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)
	t.Setenv(SkillStorePathEnv, filepath.Join(base, "store"))

	roots, err := ResolveSkillRoots("", 0, "", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **最后一项是内置**
	last := roots.Search[len(roots.Search)-1]
	if last[1] != SkillStoreScopeBuiltin {
		t.Fatalf("最后一项应是内置作用域：%v", last)
	}
	if last[0] != builtin {
		t.Fatalf("内置路径不对：%q", last[0])
	}
}

// **有用户身份时内置仍在末尾**。
func TestResolveSkillRootsBuiltinLast(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin-skills")
	if err := os.MkdirAll(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)
	t.Setenv(SkillStorePathEnv, filepath.Join(base, "store"))

	roots, err := ResolveSkillRoots("", 7, "user-1", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **顺序应是 user → tenant → shared → builtin**
	wantScopes := []string{
		SkillStoreScopeUser, SkillStoreScopeTenant,
		SkillStoreScopeShared, SkillStoreScopeBuiltin,
	}
	if len(roots.Search) != len(wantScopes) {
		t.Fatalf("应有 %d 层：%v", len(wantScopes), roots.Search)
	}
	for index, want := range wantScopes {
		if roots.Search[index][1] != want {
			t.Fatalf("第 %d 层应是 %q：%v", index, want, roots.Search)
		}
	}
}

// **显式 root 不追加内置**。
//
// 源实现如此：`if root: return SkillRoots(search=((root, ROOT),))` 直接
// 返回，没调 `_with_builtin_source`。
func TestResolveSkillRootsExplicitRootNoBuiltin(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin-skills")
	if err := os.MkdirAll(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)

	explicit := filepath.Join(base, "explicit")
	roots, err := ResolveSkillRoots(explicit, 7, "user-1", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **只有一项，且是 root 作用域**
	if len(roots.Search) != 1 {
		t.Fatalf("应只有 1 项：%v", roots.Search)
	}
	if roots.Search[0][1] != SkillStoreScopeRoot {
		t.Fatalf("应是 root 作用域：%v", roots.Search[0])
	}
}

// **没有内置目录时不追加**。
func TestResolveSkillRootsNoBuiltin(t *testing.T) {
	base := t.TempDir()
	// **环境变量指向不存在的目录**
	t.Setenv(SkillMdBuiltinEnv, filepath.Join(base, "does-not-exist"))
	t.Setenv(SkillStorePathEnv, filepath.Join(base, "store"))

	roots, err := ResolveSkillRoots("", 0, "", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **只有共享层**
	for _, entry := range roots.Search {
		if entry[1] == SkillStoreScopeBuiltin {
			t.Fatalf("不该有内置层：%v", roots.Search)
		}
	}
}

// **内置目录已在列表里时不重复追加**。
func TestResolveSkillRootsBuiltinNoDuplicate(t *testing.T) {
	base := t.TempDir()
	// **把 store 路径与内置路径设成同一个**
	shared := filepath.Join(base, "shared")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, shared)
	t.Setenv(SkillStorePathEnv, base)

	roots, err := ResolveSkillRoots("", 0, "", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **同一个路径只出现一次**
	seen := map[string]int{}
	for _, entry := range roots.Search {
		seen[entry[0]]++
	}
	for path, count := range seen {
		if count > 1 {
			t.Fatalf("%q 重复出现 %d 次：%v", path, count, roots.Search)
		}
	}
}

// ---------- withBuiltinSource 直接测试 ----------

// **空列表不追加**。
func TestWithBuiltinSourceEmpty(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin")
	if err := os.MkdirAll(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)

	got := withBuiltinSource(nil)

	if len(got) != 0 {
		t.Fatalf("空列表不该追加：%v", got)
	}
}

// **追加到末尾**。
func TestWithBuiltinSourceAppends(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin")
	if err := os.MkdirAll(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)

	input := [][2]string{{"/a", SkillStoreScopeUser}}
	got := withBuiltinSource(input)

	if len(got) != 2 {
		t.Fatalf("应追加一项：%v", got)
	}
	// **原项不动**
	if got[0][0] != "/a" {
		t.Fatalf("首项被改了：%v", got)
	}
	// **内置在末尾**
	if got[1][1] != SkillStoreScopeBuiltin {
		t.Fatalf("末项应是内置：%v", got)
	}
}

// **已在列表里时不追加**。
func TestWithBuiltinSourceAlreadyPresent(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin")
	if err := os.MkdirAll(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)

	input := [][2]string{{builtin, SkillStoreScopeShared}}
	got := withBuiltinSource(input)

	if len(got) != 1 {
		t.Fatalf("不该重复追加：%v", got)
	}
}
