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

	got := withBuiltinSource(nil, nil)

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
	got := withBuiltinSource(input, nil)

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
	got := withBuiltinSource(input, nil)

	if len(got) != 1 {
		t.Fatalf("不该重复追加：%v", got)
	}
}

// ---------- ResolveSkillRootsWith ----------

// **额外根追加在内置之后**。
func TestResolveSkillRootsWithExtra(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin")
	plugin1 := filepath.Join(base, "plugin1-skills")
	plugin2 := filepath.Join(base, "plugin2-skills")
	for _, dir := range []string{builtin, plugin1, plugin2} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)
	t.Setenv(SkillStorePathEnv, filepath.Join(base, "store"))

	roots, err := ResolveSkillRootsWith("", 0, "", "", []string{plugin1, plugin2})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **顺序：tenant → shared → builtin → plugin1 → plugin2**
	//
	// **注意 tenant 层存在**：`tenantID=0` 会经 `fmt.Sprint` 得到
	// `"0"`（非空），所以走的是「有身份」分支而不是全局共享
	// 分支。这是源实现的特征（第 206 轮已记录）。
	if len(roots.Search) != 5 {
		t.Fatalf("应有 5 层：%v", roots.Search)
	}
	if roots.Search[2][0] != builtin {
		t.Fatalf("第 3 层应是内置：%v", roots.Search)
	}
	if roots.Search[3][0] != plugin1 || roots.Search[4][0] != plugin2 {
		t.Fatalf("额外根顺序不对：%v", roots.Search)
	}
	// **三个后缀都是 builtin 作用域**
	for _, entry := range roots.Search[2:] {
		if entry[1] != SkillStoreScopeBuiltin {
			t.Fatalf("应是 builtin 作用域：%v", entry)
		}
	}
}

// **额外根与内置同级，被前面覆盖**。
func TestResolveSkillRootsWithExtraOrder(t *testing.T) {
	base := t.TempDir()
	t.Setenv(SkillStorePathEnv, filepath.Join(base, "store"))
	t.Setenv(SkillMdBuiltinEnv, "")

	extra := filepath.Join(base, "extra")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}

	roots, err := ResolveSkillRootsWith("", 7, "user-1", "", []string{extra})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **user → tenant → shared → extra**
	want := []string{
		SkillStoreScopeUser, SkillStoreScopeTenant,
		SkillStoreScopeShared, SkillStoreScopeBuiltin,
	}
	if len(roots.Search) != len(want) {
		t.Fatalf("应有 %d 层：%v", len(want), roots.Search)
	}
	for index, expected := range want {
		if roots.Search[index][1] != expected {
			t.Fatalf("第 %d 层应是 %q：%v", index, expected, roots.Search)
		}
	}
}

// **显式 root 不追加额外根**。
func TestResolveSkillRootsWithExplicitRootIgnoresExtra(t *testing.T) {
	base := t.TempDir()
	explicit := filepath.Join(base, "explicit")
	extra := filepath.Join(base, "extra")
	for _, dir := range []string{explicit, extra} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	roots, err := ResolveSkillRootsWith(explicit, 7, "user-1", "", []string{extra})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **只有显式 root 一项**
	if len(roots.Search) != 1 {
		t.Fatalf("应只有 1 项：%v", roots.Search)
	}
	if roots.Search[0][1] != SkillStoreScopeRoot {
		t.Fatalf("应是 root 作用域：%v", roots.Search[0])
	}
}

// **空额外根列表与 ResolveSkillRoots 等价**。
func TestResolveSkillRootsWithNoExtra(t *testing.T) {
	base := t.TempDir()
	t.Setenv(SkillStorePathEnv, filepath.Join(base, "store"))
	t.Setenv(SkillMdBuiltinEnv, "")

	withEmpty, err := ResolveSkillRootsWith("", 7, "user-1", "", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	plain, err := ResolveSkillRoots("", 7, "user-1", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if len(withEmpty.Search) != len(plain.Search) {
		t.Fatalf("层数应相同：%v vs %v", withEmpty.Search, plain.Search)
	}
	for index := range plain.Search {
		if withEmpty.Search[index] != plain.Search[index] {
			t.Fatalf("第 %d 层不同：%v vs %v",
				index, withEmpty.Search[index], plain.Search[index])
		}
	}
}

// **重复或空的额外根被跳过**。
func TestResolveSkillRootsWithDuplicateExtra(t *testing.T) {
	base := t.TempDir()
	builtin := filepath.Join(base, "builtin")
	if err := os.MkdirAll(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SkillMdBuiltinEnv, builtin)
	t.Setenv(SkillStorePathEnv, filepath.Join(base, "store"))

	// **内置重复 + 空串 + 两个相同的额外根**
	roots, err := ResolveSkillRootsWith("", 0, "", "",
		[]string{builtin, "", builtin, "  "})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	seen := map[string]int{}
	for _, entry := range roots.Search {
		seen[entry[0]]++
	}
	for path, count := range seen {
		if count > 1 {
			t.Fatalf("%q 重复 %d 次：%v", path, count, roots.Search)
		}
	}
	// **tenant + shared + builtin 三层**（tenant_id=0 产生 tenant 层）
	if len(roots.Search) != 3 {
		t.Fatalf("应是 3 层：%v", roots.Search)
	}
}
