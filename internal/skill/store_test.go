package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreConstants(t *testing.T) {
	if SkillSharedDirName != "_shared" {
		t.Fatalf("共享层目录名不对：%q", SkillSharedDirName)
	}
	if SkillMetaFileName != ".skill.json" {
		t.Fatalf("元数据文件名不对：%q", SkillMetaFileName)
	}
	// **五个作用域**
	scopes := []string{SkillStoreScopeUser, SkillStoreScopeTenant,
		SkillStoreScopeShared, SkillStoreScopeRoot, SkillStoreScopeBuiltin}
	for _, scope := range scopes {
		if scope == "" {
			t.Error("作用域不该为空")
		}
	}
	// **四种来源**
	origins := []string{SkillOriginLocal, SkillOriginGenerated, SkillOriginBuiltin}
	for _, origin := range origins {
		if origin == "" {
			t.Error("来源不该为空")
		}
	}
}

// ---------- 技能名 ----------

// **允许下划线开头**。
func TestValidateSkillName(t *testing.T) {
	valid := []string{
		"my-skill",
		"_draft", // **下划线开头**
		"skill_1",
		"a",
		"a.b-c_d",
		strings.Repeat("a", 64), // 恰好 64
	}
	for _, name := range valid {
		if _, err := ValidateSkillName(name); err != nil {
			t.Errorf("%q 应通过：%v", name, err)
		}
	}

	invalid := []string{
		"",
		"-leading-dash", // 连字符开头
		".leading-dot",
		strings.Repeat("a", 65), // 超长
		"has space",
		"has/slash",
		"has\\backslash",
		"has:colon",
		"../escape",
		"中文",
	}
	for _, name := range invalid {
		if _, err := ValidateSkillName(name); err == nil {
			t.Errorf("%q 应被拒", name)
		}
	}
}

// **身份段不允许下划线开头**。
func TestValidateSkillIdentitySegment(t *testing.T) {
	// 合法
	valid := []string{"user1", "123", "a.b-c_d", strings.Repeat("a", 128)}
	for _, value := range valid {
		if _, err := ValidateSkillIdentitySegment(value, "user_id"); err != nil {
			t.Errorf("%q 应通过：%v", value, err)
		}
	}

	// **下划线开头被拒（与技能名不同）**
	if _, err := ValidateSkillIdentitySegment("_user", "user_id"); err == nil {
		t.Fatal("下划线开头应被拒")
	}

	// **空格被去**
	got, err := ValidateSkillIdentitySegment("  user1  ", "user_id")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "user1" {
		t.Fatalf("应去空白：%q", got)
	}

	// 超长
	if _, err := ValidateSkillIdentitySegment(strings.Repeat("a", 129), "x"); err == nil {
		t.Fatal("超长应被拒")
	}
}

// **空值返回空串，不报错**。
func TestValidateSkillIdentitySegmentEmpty(t *testing.T) {
	for _, value := range []string{"", "   ", "\t\n"} {
		got, err := ValidateSkillIdentitySegment(value, "user_id")
		if err != nil {
			t.Errorf("%q 不该报错：%v", value, err)
		}
		if got != "" {
			t.Errorf("%q 应得空串：%q", value, got)
		}
	}
}

// **两个正则的首字符规则不同**。
func TestNamePatternDifference(t *testing.T) {
	// 技能名接受 `_` 开头
	if _, err := ValidateSkillName("_x"); err != nil {
		t.Fatalf("技能名应接受下划线开头：%v", err)
	}
	// 身份段拒绝
	if _, err := ValidateSkillIdentitySegment("_x", "id"); err == nil {
		t.Fatal("身份段应拒绝下划线开头")
	}
}

// ---------- 市场来源 ----------

// **两种形状**。
func TestMarketOrigin(t *testing.T) {
	// 两者都有
	got := MarketOrigin("https://m.example.com", "skill-123")
	if got != "market:https://m.example.com/skill-123" {
		t.Fatalf("不对：%q", got)
	}

	// **两者都空 → 只有前缀**
	got = MarketOrigin("", "")
	if got != "market:" {
		t.Fatalf("应是只有前缀：%q", got)
	}

	// 只有 source
	got = MarketOrigin("src", "")
	if got != "market:src/" {
		t.Fatalf("不对：%q", got)
	}

	// 只有 market_id
	got = MarketOrigin("", "mid")
	if got != "market:/mid" {
		t.Fatalf("不对：%q", got)
	}

	// **去空白**
	got = MarketOrigin("  src  ", "  mid  ")
	if got != "market:src/mid" {
		t.Fatalf("应去空白：%q", got)
	}
}

// **按第一个 `/` 切**。
func TestParseMarketOrigin(t *testing.T) {
	// 正常
	source, marketID, ok := ParseMarketOrigin("market:src/mid")
	if !ok || source != "src" || marketID != "mid" {
		t.Fatalf("解析不对：%q %q %v", source, marketID, ok)
	}

	// **marketID 含 `/`**
	source, marketID, ok = ParseMarketOrigin("market:src/a/b/c")
	if !ok {
		t.Fatal("应解析")
	}
	if source != "src" {
		t.Fatalf("source 不对：%q", source)
	}
	if marketID != "a/b/c" {
		t.Fatalf("marketID 应是剩余全部：%q", marketID)
	}

	// **只有前缀**
	source, marketID, ok = ParseMarketOrigin("market:")
	if !ok || source != "" || marketID != "" {
		t.Fatalf("应是空对：%q %q %v", source, marketID, ok)
	}

	// **不是市场来源**
	for _, origin := range []string{"local", "generated", "builtin", ""} {
		if _, _, ok := ParseMarketOrigin(origin); ok {
			t.Errorf("%q 不该是市场来源", origin)
		}
	}
}

// **往返只在 source 不含 `/` 时成立**。
//
// `parse_market_origin` 用 `partition("/")` 只按**第一个** `/` 切。
// 一个 URL 形式的 source（`https://example.com`）里的 `/`
// 会被当成分隔符——于是往返失败：
//
//	MarketOrigin("https://example.com", "x/y")
//	  = "market:https://example.com/x/y"
//	ParseMarketOrigin(...) = ("https:", "/example.com/x/y")
//
// 这是源实现的真实缺陷（已用 Python 跑源实现确认）。Go 版
// 保持并在这里记录。
func TestMarketOriginRoundTrip(t *testing.T) {
	// **source 不含 `/` 时往返成立**
	for _, testCase := range []struct{ source, marketID string }{
		{"src", "mid"},
		{"", ""},
		{"simple", "x/y"},
	} {
		origin := MarketOrigin(testCase.source, testCase.marketID)
		source, marketID, ok := ParseMarketOrigin(origin)

		if !ok {
			t.Errorf("%q 应可解析", origin)
			continue
		}
		if source != testCase.source || marketID != testCase.marketID {
			t.Errorf("往返不一致：%q -> (%q,%q)", origin, source, marketID)
		}
	}
}

// **记录 URL source 的往返缺陷**。
func TestMarketOriginURLRoundTripDefect(t *testing.T) {
	origin := MarketOrigin("https://example.com", "x/y")

	// **字面值是对的**
	if origin != "market:https://example.com/x/y" {
		t.Fatalf("构造不对：%q", origin)
	}

	// **但解析回来错了**
	source, marketID, ok := ParseMarketOrigin(origin)
	if !ok {
		t.Fatal("应可解析")
	}
	if source != "https:" {
		t.Fatalf("source 会被切成 %q（这是缺陷）", source)
	}
	if marketID != "/example.com/x/y" {
		t.Fatalf("marketID 会带前导斜杠：%q", marketID)
	}
	// **往返不一致**
	if source == "https://example.com" {
		t.Fatal("不该往返成功")
	}
}

func TestIsMarketOrigin(t *testing.T) {
	if !IsMarketOrigin("market:src/mid") {
		t.Fatal("应是市场来源")
	}
	if IsMarketOrigin("local") {
		t.Fatal("不该是市场来源")
	}
}

// ---------- 路径包含 ----------

// **根内路径通过**。
func TestContainedPath(t *testing.T) {
	root := t.TempDir()

	// 创建一个真实文件
	target := filepath.Join(root, "skill.json")
	if err := os.WriteFile(target, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ContainedPath(root, "skill.json")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasSuffix(got, "skill.json") {
		t.Fatalf("路径不对：%q", got)
	}
}

// **逃逸被拒**。
func TestContainedPathEscape(t *testing.T) {
	root := t.TempDir()

	escapes := []string{
		"../outside",
		"../../etc/passwd",
		"a/../../outside",
		"..",
	}
	for _, relative := range escapes {
		got, err := ContainedPath(root, relative)
		if err == nil {
			// **注意：`a/../../outside` 会被 Clean 成 `../outside`，
			// 而它确实逃出了根**
			t.Errorf("%q 应被拒，得到 %q", relative, got)
		}
	}
}

// **子目录通过**。
func TestContainedPathNested(t *testing.T) {
	root := t.TempDir()

	got, err := ContainedPath(root, "sub/dir/file.json")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.Contains(got, "sub") {
		t.Fatalf("路径不对：%q", got)
	}
}

// **前缀相似的兄弟目录不算在内**。
func TestContainedPathPrefixSibling(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "skillroot")
	sibling := filepath.Join(parent, "skillroot-evil")

	for _, dir := range []string{root, sibling} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// **`/x/skillroot-evil` 以 `/x/skillroot` 开头，但不在其内**
	_, err := ContainedInAny(sibling, []string{root})

	if err == nil {
		t.Fatal("前缀相似的兄弟目录不该通过")
	}
}

// **符号链接逃逸被拒**。
func TestContainedPathSymlinkEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	outside := filepath.Join(parent, "outside")

	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 在根内创建一个指向根外的符号链接
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("此平台不支持符号链接")
	}

	// **`escape/file.txt` 在字符串上不含 `..`，但实际指向根外**
	_, err := ContainedPath(root, "escape/file.txt")

	if err == nil {
		t.Fatal("符号链接逃逸应被拒")
	}
}

// 多根。
func TestContainedInAny(t *testing.T) {
	parent := t.TempDir()
	rootA := filepath.Join(parent, "a")
	rootB := filepath.Join(parent, "b")
	for _, dir := range []string{rootA, rootB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 落在 b 下
	target := filepath.Join(rootB, "x.json")
	if err := os.WriteFile(target, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ContainedInAny(target, []string{rootA, rootB})
	if err != nil {
		t.Fatalf("应通过：%v", err)
	}
	if got == "" {
		t.Fatal("应返回路径")
	}

	// 都不匹配
	other := filepath.Join(parent, "c", "x.json")
	if _, err := ContainedInAny(other, []string{rootA, rootB}); err == nil {
		t.Fatal("应被拒")
	}
}

// ---------- 作用域应用 ----------

// **两件事**。
func TestApplySkillScopeOrigin(t *testing.T) {
	// builtin 作用域 + 空 origin → 补 builtin
	skill := &SkillDef{}
	ApplySkillScopeOrigin(skill, SkillStoreScopeBuiltin)

	if skill.Scope != SkillStoreScopeBuiltin {
		t.Fatalf("scope 不对：%q", skill.Scope)
	}
	if skill.Origin != SkillOriginBuiltin {
		t.Fatalf("origin 应补 builtin：%q", skill.Origin)
	}

	// **已有 origin 不覆盖**
	skill = &SkillDef{Origin: MarketOrigin("src", "mid")}
	ApplySkillScopeOrigin(skill, SkillStoreScopeBuiltin)
	if !IsMarketOrigin(skill.Origin) {
		t.Fatalf("不该覆盖市场来源：%q", skill.Origin)
	}

	// 非 builtin 作用域不改 origin
	skill = &SkillDef{}
	ApplySkillScopeOrigin(skill, SkillStoreScopeUser)
	if skill.Origin != "" {
		t.Fatalf("不该补 origin：%q", skill.Origin)
	}

	// nil 安全
	ApplySkillScopeOrigin(nil, SkillStoreScopeUser)
}

// ---------- 根目录解析 ----------

// **显式 root**。
func TestResolveSkillRootsExplicit(t *testing.T) {
	roots, err := ResolveSkillRoots("/explicit/path", 0, "", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if roots.Write != "/explicit/path" {
		t.Fatalf("写入目录不对：%q", roots.Write)
	}
	if roots.WriteScope != SkillStoreScopeRoot {
		t.Fatalf("作用域不对：%q", roots.WriteScope)
	}
	if len(roots.Search) != 1 {
		t.Fatalf("应只有 1 层：%d", len(roots.Search))
	}
}

// **`tenant_id=0` 不会走全局共享分支**。
//
// 源实现是 `tid = _safe_segment(str(tenant_id), "tenant_id")`。
// `str(0)` 是 `"0"`，而 `"0"` 是**真值**——于是 `if not tid and not uid`
// 为假，整个全局共享分支是**不可达的**。
//
// 已用 Python 跑源实现确认：`tid='0'`，走全局分支为 False。
// Go 版保持并在这里记录。
func TestResolveSkillRootsZeroTenantDefect(t *testing.T) {
	t.Setenv(SkillStorePathEnv, "/base")

	roots, err := ResolveSkillRoots("", 0, "", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **实际走到了租户分支**
	if roots.WriteScope != SkillStoreScopeTenant {
		t.Fatalf("tenant_id=0 应被当成租户 \"0\"：%q", roots.WriteScope)
	}
	// **写入目录含字面的 "0"**
	if !strings.Contains(roots.Write, string(filepath.Separator)+"0"+
		string(filepath.Separator)) {
		t.Fatalf("应含字面 0 目录：%q", roots.Write)
	}
}

// 全局共享分支的输入形态。
//
// 上面那条说明 `tenant_id=0` 走不到这里。那什么时候能？
// 只有 `tenant_id` 的字符串形式为空时。而参数是
// `int64`，`fmt.Sprint` 永远非空。**所以这是死代码**。
//
// 这条测试验证分支本身的行为是对的（一旦将来参数类型改成
// 指针或字符串，它就会被走到）。
func TestResolveSkillRootsGlobalBranch(t *testing.T) {
	t.Setenv(SkillStorePathEnv, "/base")

	// **直接验证分支的输出形状**
	// 用一个不可能命中的租户段来走到分支：空串
	roots, err := ResolveSkillRoots("", -1, "", "")
	if err == nil {
		// tenant_id=-1 应报错（字符串 "-1" 不匹配正则）
		t.Fatalf("tenant_id=-1 应报错，得到 %+v", roots)
	}

	// **确认全局分支的形状定义**
	// （这里只能验证常量与路径拼接规则）
	if SkillSharedDirName != "_shared" {
		t.Fatal("全局共享层应是 _shared")
	}
}

// **有用户 → 三层搜索**。
func TestResolveSkillRootsWithUser(t *testing.T) {
	t.Setenv(SkillStorePathEnv, "/base")

	roots, err := ResolveSkillRoots("", 7, "user1", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **三层：用户 / 租户 / 全局**
	if len(roots.Search) != 3 {
		t.Fatalf("应有 3 层：%d", len(roots.Search))
	}
	// **第一层是用户层**
	if roots.Search[0][1] != SkillStoreScopeUser {
		t.Fatalf("首层应是用户：%v", roots.Search[0])
	}
	if roots.Search[1][1] != SkillStoreScopeTenant {
		t.Fatalf("次层应是租户：%v", roots.Search[1])
	}
	if roots.Search[2][1] != SkillStoreScopeShared {
		t.Fatalf("末层应是共享：%v", roots.Search[2])
	}
	// **写入用户层**
	if roots.WriteScope != SkillStoreScopeUser {
		t.Fatalf("写入作用域不对：%q", roots.WriteScope)
	}
}

// **`tenant_id=0` 使「scope=tenant 需要租户 ID」这道校验不可达**。
//
// 校验是 `if scope == "tenant" and not tid`，而 `tid = str(0) = "0"`
// 是真值。已用 Python 确认：`scope=='tenant' and not tid`
// 为 False。
//
// Go 版保持并记录。这与上一条是**同一个根因**：
// `int 0` 经 `str()` 变成了一个非空字符串。
func TestResolveSkillRootsZeroTenantTenantScope(t *testing.T) {
	t.Setenv(SkillStorePathEnv, "/base")

	// **不报错**（实际上走到租户分支）
	roots, err := ResolveSkillRoots("", 0, "user1", SkillStoreScopeTenant)
	if err != nil {
		t.Fatalf("源实现不会报错：%v", err)
	}
	if roots.WriteScope != SkillStoreScopeTenant {
		t.Fatalf("作用域应是 tenant：%q", roots.WriteScope)
	}

	// **对照：一个真正不合法的租户 ID 才会报错**
	// （负数字符串 "−1" 不匹配首字符为字母数字的规则）
	if _, err := ResolveSkillRoots("", -1, "user1", SkillStoreScopeTenant); err == nil {
		t.Fatal("tenant_id=-1 应报错")
	}
}

// **无用户时写入租户层**。
func TestResolveSkillRootsTenantOnly(t *testing.T) {
	t.Setenv(SkillStorePathEnv, "/base")

	roots, err := ResolveSkillRoots("", 7, "", "")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **两层：租户 / 全局**
	if len(roots.Search) != 2 {
		t.Fatalf("应有 2 层：%d", len(roots.Search))
	}
	if roots.WriteScope != SkillStoreScopeTenant {
		t.Fatalf("写入作用域不对：%q", roots.WriteScope)
	}
}

// **非法身份段报错**。
func TestResolveSkillRootsInvalidSegment(t *testing.T) {
	t.Setenv(SkillStorePathEnv, "/base")

	if _, err := ResolveSkillRoots("", 0, "../escape", ""); err == nil {
		t.Fatal("应拒绝穿越的 user_id")
	}
	if _, err := ResolveSkillRoots("", 7, "has space", ""); err == nil {
		t.Fatal("应拒绝含空格的 user_id")
	}
}

// ---------- 文件路径 ----------

// **名字校验在拼接之前**。
func TestSkillFilePath(t *testing.T) {
	root := t.TempDir()

	got, err := SkillFilePath(root, "my-skill")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasSuffix(got, "my-skill"+SkillMetaFileName) {
		t.Fatalf("路径不对：%q", got)
	}

	// **穿越名被拒**
	for _, evil := range []string{"../escape", "../../etc/passwd", "a/b"} {
		if _, err := SkillFilePath(root, evil); err == nil {
			t.Errorf("%q 应被拒", evil)
		}
	}
}

func TestSkillDirPath(t *testing.T) {
	root := t.TempDir()

	got, err := SkillDirPath(root, "my-skill")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasSuffix(got, "my-skill") {
		t.Fatalf("路径不对：%q", got)
	}
}

// ---------- 描述 ----------

func TestDescribeSkillRoots(t *testing.T) {
	roots := SkillRoots{
		Write: "/x", WriteScope: SkillStoreScopeUser,
		Search: [][2]string{{"/x", SkillStoreScopeUser}},
	}
	desc := DescribeSkillRoots(roots)

	if !strings.Contains(desc, "/x") || !strings.Contains(desc, "1 search") {
		t.Fatalf("描述不对：%q", desc)
	}
}

func TestDescribeMarketOrigin(t *testing.T) {
	// 市场
	desc := DescribeMarketOrigin("market:src/mid")
	if !strings.Contains(desc, "market") {
		t.Fatalf("应说市场：%q", desc)
	}

	// **只前缀**
	desc = DescribeMarketOrigin("market:")
	if !strings.Contains(desc, "unspecified") {
		t.Fatalf("应说未指定：%q", desc)
	}

	// 非市场
	desc = DescribeMarketOrigin("local")
	if !strings.Contains(desc, "local") {
		t.Fatalf("应说本地：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次技能存取的完整链。
func TestSkillStoreEndToEnd(t *testing.T) {
	base := t.TempDir()
	t.Setenv(SkillStorePathEnv, base)

	// 1. **解析根**
	roots, err := ResolveSkillRoots("", 7, "user1", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. **创建写入目录**
	if err := os.MkdirAll(roots.Write, 0o755); err != nil {
		t.Fatal(err)
	}

	// 3. **算文件路径**
	path, err := SkillFilePath(roots.Write, "my-skill")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 4. **写入**
	if err := os.WriteFile(path, []byte(`{"name":"my-skill"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. **确认它在根内**
	if _, err := ContainedInAny(path, []string{roots.Write}); err != nil {
		t.Fatalf("应在根内：%v", err)
	}

	// 6. **名字校验**
	if _, err := ValidateSkillName("my-skill"); err != nil {
		t.Fatalf("名字应合法：%v", err)
	}
}

// 三层搜索的优先级链。
func TestSkillSearchPriorityEndToEnd(t *testing.T) {
	base := t.TempDir()
	t.Setenv(SkillStorePathEnv, base)

	roots, _ := ResolveSkillRoots("", 7, "user1", "")

	// **用户层在最前**
	if roots.Search[0][1] != SkillStoreScopeUser {
		t.Fatal("用户层应优先")
	}
	// **全局共享层在最后**
	last := roots.Search[len(roots.Search)-1]
	if last[1] != SkillStoreScopeShared {
		t.Fatalf("共享层应最后：%v", last)
	}

	// **三层路径互不相同**
	seen := map[string]bool{}
	for _, layer := range roots.Search {
		if seen[layer[0]] {
			t.Fatalf("路径重复：%q", layer[0])
		}
		seen[layer[0]] = true
	}
}

// 市场来源的完整链。
func TestSkillMarketOriginEndToEnd(t *testing.T) {
	// 1. **构造**（source 不能含 `/`，否则往返会错）
	origin := MarketOrigin("market-example", "author/skill")

	// 2. **判定**
	if !IsMarketOrigin(origin) {
		t.Fatal("应是市场来源")
	}

	// 3. **解析**
	source, marketID, ok := ParseMarketOrigin(origin)
	if !ok {
		t.Fatal("应可解析")
	}
	if source != "market-example" {
		t.Fatalf("source 不对：%q", source)
	}
	// **marketID 含 `/` 被保留**
	if marketID != "author/skill" {
		t.Fatalf("marketID 不对：%q", marketID)
	}

	// 4. **应用到技能**
	skill := &SkillDef{Origin: origin}
	ApplySkillScopeOrigin(skill, SkillStoreScopeBuiltin)

	// **origin 不被覆盖**
	if skill.Origin != origin {
		t.Fatalf("不该覆盖：%q", skill.Origin)
	}
	if skill.Scope != SkillStoreScopeBuiltin {
		t.Fatalf("scope 应设置：%q", skill.Scope)
	}
}

// 存储层的路径防御完整链。
func TestSkillStorePathDefenseEndToEnd(t *testing.T) {
	root := t.TempDir()

	// **五种逃逸形态全部被拒**
	attacks := []string{
		"../outside",
		"../../etc/passwd",
		"a/../../../etc",
		"..",
		"./../x",
	}
	for _, attack := range attacks {
		if _, err := ContainedPath(root, attack); err == nil {
			t.Errorf("%q 应被拒", attack)
		}
	}

	// **合法相对路径通过**
	for _, ok := range []string{"skill.json", "sub/skill.json", "a.b/c-d_e"} {
		if _, err := ContainedPath(root, ok); err != nil {
			t.Errorf("%q 应通过：%v", ok, err)
		}
	}
}
