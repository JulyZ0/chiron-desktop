package isolation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeResolver 构造一个可控的解析器。
func fakeResolver(isAbs bool, home string) ShadowPathResolver {
	return ShadowPathResolver{
		IsAbs:        func(string) bool { return isAbs },
		EvalSymlinks: func(p string) (string, error) { return p, nil },
		HomeDir:      home,
	}
}

func TestShadowPathConstants(t *testing.T) {
	if ShadowRootEnv != "CHIRON_SHADOW_ROOT" {
		t.Fatalf("环境变量名不对：%q", ShadowRootEnv)
	}
	if ShadowSafeComponentMaxChars != 80 {
		t.Fatalf("段长上限应为 80，实际 %d", ShadowSafeComponentMaxChars)
	}
	if ShadowDefaultComponent != "default" {
		t.Fatalf("默认段不对：%q", ShadowDefaultComponent)
	}
	if ShadowDigestChars != 12 {
		t.Fatalf("摘要长度应为 12，实际 %d", ShadowDigestChars)
	}
}

// ---------- 安全路径段 ----------

// **未改动时保持原样（幂等）**。
func TestSafeComponentUnchanged(t *testing.T) {
	for _, value := range []string{"my-project", "proj_1", "a.b", "ABC123"} {
		if got := SafeComponent(value); got != value {
			t.Errorf("%q 不该改：%q", value, got)
		}
	}
}

// 非法字符替换。
func TestSafeComponentReplace(t *testing.T) {
	got := SafeComponent("a/b")

	if strings.Contains(got, "/") {
		t.Fatalf("不该含分隔符：%q", got)
	}
	if !strings.HasPrefix(got, "a_b-") {
		t.Fatalf("应是 a_b + 摘要：%q", got)
	}
}

// **改动后必须追加摘要，否则不同项目会串号**。
func TestSafeComponentDigestDisambiguates(t *testing.T) {
	first := SafeComponent("a/b")
	second := SafeComponent("a_b")

	// 清洗结果相同，但摘要不同
	if first == second {
		t.Fatalf("不同原文不该得到同一个段：%q vs %q", first, second)
	}
	// a_b 是合法的，不改动
	if second != "a_b" {
		t.Fatalf("合法段不该改：%q", second)
	}
}

// 空值用默认。
func TestSafeComponentEmpty(t *testing.T) {
	if got := SafeComponent(""); got != ShadowDefaultComponent {
		t.Fatalf("空应用默认：%q", got)
	}
	if got := SafeComponent("   "); got != ShadowDefaultComponent {
		t.Fatalf("空白应用默认：%q", got)
	}
}

// 清洗后为空也应用默认。
func TestSafeComponentOnlyUnsafe(t *testing.T) {
	got := SafeComponent("///")

	// 清洗成 "___"，trim 后为空 → default
	if !strings.HasPrefix(got, ShadowDefaultComponent) {
		t.Fatalf("应用默认前缀：%q", got)
	}
}

// 超长截断。
func TestSafeComponentTruncates(t *testing.T) {
	long := strings.Repeat("a", ShadowSafeComponentMaxChars+50)

	got := SafeComponent(long)

	// 截到 80 + "-" + 12 位摘要
	if len(got) > ShadowSafeComponentMaxChars+1+ShadowDigestChars {
		t.Fatalf("应截断：%d", len(got))
	}
	if !strings.HasPrefix(got, strings.Repeat("a", ShadowSafeComponentMaxChars)) {
		t.Fatalf("应保留前 80：%q", got[:20])
	}
}

// 首尾的 `._-` 要去掉。
func TestSafeComponentTrimsEdges(t *testing.T) {
	got := SafeComponent("._-proj-._")

	if strings.HasPrefix(got, ".") || strings.HasPrefix(got, "_") || strings.HasPrefix(got, "-") {
		t.Fatalf("不该以特殊字符开头：%q", got)
	}
	if strings.HasSuffix(got, ".") || strings.HasSuffix(got, "_") || strings.HasSuffix(got, "-") {
		t.Fatalf("不该以特殊字符结尾：%q", got)
	}
}

// 摘要稳定：同输入同输出。
func TestSafeComponentDeterministic(t *testing.T) {
	first := SafeComponent("有中文的/项目")
	second := SafeComponent("有中文的/项目")

	if first != second {
		t.Fatalf("应确定：%q vs %q", first, second)
	}
}

// ---------- 路径拼接 ----------

func TestShadowPathJoin(t *testing.T) {
	root := filepath.Join("tmp", "shadows")

	dir := ProjectShadowDir(root, "proj-1")
	if dir != filepath.Join(root, "proj-1") {
		t.Fatalf("项目目录不对：%q", dir)
	}

	if got := ShadowWorktree(root, "proj-1"); got != filepath.Join(dir, "worktree") {
		t.Fatalf("工作树不对：%q", got)
	}
	if got := ShadowMetaPath(root, "proj-1"); got != filepath.Join(dir, "meta.json") {
		t.Fatalf("元数据路径不对：%q", got)
	}
	if got := ShadowManifestPath(root, "proj-1"); got != filepath.Join(dir, "manifest.json") {
		t.Fatalf("清单路径不对：%q", got)
	}
	if got := ShadowJournalDir(root, "proj-1"); got != filepath.Join(dir, "journal") {
		t.Fatalf("日志目录不对：%q", got)
	}
}

// 不安全的项目 id 会被清洗。
func TestShadowPathUnsafeProjectID(t *testing.T) {
	root := filepath.Join("tmp", "shadows")

	dir := ProjectShadowDir(root, "a/b")

	// 不该多出一层目录
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		t.Fatalf("相对路径失败：%v", err)
	}
	if strings.Contains(rel, string(filepath.Separator)) {
		t.Fatalf("不该多一层：%q", rel)
	}
}

// ---------- 根目录解析 ----------

// **三级优先**。
func TestShadowRootDir(t *testing.T) {
	SetShadowScopeRoot("", fakeResolver(true, ""))
	defer func() {
		SetShadowScopeRoot("", fakeResolver(true, ""))
		_ = os.Unsetenv(ShadowRootEnv)
	}()

	resolver := fakeResolver(true, "")

	// 1. 作用域优先
	SetShadowScopeRoot(filepath.Join("scoped", "root"), resolver)
	if got := ShadowRootDir("/sandbox", resolver); got != filepath.Join("scoped", "root") {
		t.Fatalf("应用作用域：%q", got)
	}

	// 2. 环境变量
	SetShadowScopeRoot("", resolver)
	_ = os.Setenv(ShadowRootEnv, filepath.Join("env", "root"))
	if got := ShadowRootDir("/sandbox", resolver); got != filepath.Join("env", "root") {
		t.Fatalf("应用环境变量：%q", got)
	}

	// 3. 沙箱目录兜底
	_ = os.Unsetenv(ShadowRootEnv)
	if got := ShadowRootDir(filepath.Join("sb"), resolver); got != filepath.Join("sb", "shadows") {
		t.Fatalf("应兜底沙箱：%q", got)
	}
}

// ---------- 影子根校验 ----------

// 空值通过（表示不设影子）。
func TestValidateShadowRootEmpty(t *testing.T) {
	if got := ValidateShadowRoot("", "", fakeResolver(true, "")); got != "" {
		t.Fatalf("空应通过：%q", got)
	}
}

// **必须绝对路径**。
func TestValidateShadowRootNotAbsolute(t *testing.T) {
	got := ValidateShadowRoot("relative/path", "", fakeResolver(false, ""))

	if got != ShadowRootNotAbsolute {
		t.Fatalf("应报非绝对：%q", got)
	}
}

// **不能可解析时报告**。
func TestValidateShadowRootUnresolvable(t *testing.T) {
	resolver := ShadowPathResolver{
		IsAbs:        func(string) bool { return true },
		EvalSymlinks: func(string) (string, error) { return "", os.ErrNotExist },
		HomeDir:      "",
	}

	got := ValidateShadowRoot("/bad/link", "", resolver)

	if !strings.Contains(got, "not resolvable") {
		t.Fatalf("应报不可解析：%q", got)
	}
}

// **不能落在项目 .git 里**（优先于「项目根内」报告）。
func TestValidateShadowRootInsideGit(t *testing.T) {
	project := filepath.Join("proj", "root")
	root := filepath.Join(project, ".git", "shadow")

	got := ValidateShadowRoot(root, project, fakeResolver(true, ""))

	if got != ShadowRootInsideGit {
		t.Fatalf("应报 .git：%q", got)
	}
}

// **不能落在项目根里**。
func TestValidateShadowRootInsideProject(t *testing.T) {
	project := filepath.Join("proj", "root")
	root := filepath.Join(project, "shadows")

	got := ValidateShadowRoot(root, project, fakeResolver(true, ""))

	if got != ShadowRootInsideProject {
		t.Fatalf("应报项目根：%q", got)
	}
}

// 项目根本身也拒绝。
func TestValidateShadowRootEqualsProject(t *testing.T) {
	project := filepath.Join("proj", "root")

	got := ValidateShadowRoot(project, project, fakeResolver(true, ""))

	if got != ShadowRootInsideProject {
		t.Fatalf("项目根自身应拒绝：%q", got)
	}
}

// 合法的外部路径通过（真实文件系统）。
func TestValidateShadowRootValid(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "proj")
	shadow := filepath.Join(base, "shadow")

	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}

	got := ValidateShadowRoot(shadow, project, DefaultShadowPathResolver())
	if got != "" {
		t.Fatalf("应通过：%q", got)
	}

	// 目录应被创建
	if _, err := os.Stat(shadow); err != nil {
		t.Fatalf("应已创建：%v", err)
	}
	// **探针文件应已清理**
	if _, err := os.Stat(filepath.Join(shadow, ShadowProbeName)); err == nil {
		t.Fatal("探针文件应被删除")
	}
}

// 不可创建时报错。
func TestValidateShadowRootNotCreatable(t *testing.T) {
	// 用一个文件当父路径，无法在其下建目录
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}

	got := ValidateShadowRoot(filepath.Join(blocker, "shadow"), "", DefaultShadowPathResolver())

	if !strings.Contains(got, "not creatable") {
		t.Fatalf("应报不可创建：%q", got)
	}
}

// ---------- 作用域状态 ----------

func TestSetShadowScopeRootInvalidRecordsReason(t *testing.T) {
	SetShadowScopeRoot("", fakeResolver(true, ""))

	// 相对路径 → 拒绝并记原因
	result := SetShadowScopeRoot("relative", fakeResolver(false, ""))
	if result != "" {
		t.Fatalf("应返回空：%q", result)
	}
	if got := LastInvalidShadowRoot(); got != ShadowRootNotAbsolute {
		t.Fatalf("应记录原因：%q", got)
	}
}

func TestSetShadowScopeRootClears(t *testing.T) {
	SetShadowScopeRoot(filepath.Join("x", "y"), fakeResolver(true, ""))

	// 空值清空
	if got := SetShadowScopeRoot("", fakeResolver(true, "")); got != "" {
		t.Fatalf("应清空：%q", got)
	}
}

// 展开 `~`。
func TestSetShadowScopeRootExpandsHome(t *testing.T) {
	home := filepath.Join("home", "user")
	resolver := fakeResolver(true, home)

	got := SetShadowScopeRoot("~/shadows", resolver)

	if !strings.HasPrefix(got, home) {
		t.Fatalf("应展开家目录：%q", got)
	}
}

// ---------- 端到端 ----------

// 项目 id 清洗 → 路径拼接的完整链路。
func TestShadowPathsEndToEnd(t *testing.T) {
	root := filepath.Join("tmp", "shadows")

	// 1. 两个看起来相似但不同的项目 id
	first := ProjectShadowDir(root, "my/project")
	second := ProjectShadowDir(root, "my_project")

	// 2. **必须落在不同目录**
	if first == second {
		t.Fatalf("不该串号：%q", first)
	}

	// 3. 各自的工作树也不同
	if ShadowWorktree(root, "my/project") == ShadowWorktree(root, "my_project") {
		t.Fatal("工作树不该串号")
	}
}

// 校验 → 解析 → 拼接的完整链路。
func TestShadowRootEndToEnd(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "proj")
	shadow := filepath.Join(base, "shadow")

	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}

	resolver := DefaultShadowPathResolver()

	// 1. 校验通过
	if got := ValidateShadowRoot(shadow, project, resolver); got != "" {
		t.Fatalf("应通过：%q", got)
	}

	// 2. 设为作用域根
	SetShadowScopeRoot(shadow, resolver)
	defer SetShadowScopeRoot("", resolver)

	// 3. 解析根
	root := ShadowRootDir("", resolver)
	if root != shadow {
		t.Fatalf("根不对：%q vs %q", root, shadow)
	}

	// 4. 拼出项目路径
	dir := ProjectShadowDir(root, "demo")
	if !strings.HasPrefix(dir, shadow) {
		t.Fatalf("应在根下：%q", dir)
	}
	if !strings.HasSuffix(dir, "demo") {
		t.Fatalf("应以 id 结尾：%q", dir)
	}
}
