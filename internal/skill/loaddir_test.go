package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateConstants(t *testing.T) {
	if SkillGenerateMaxTokens != 1200 {
		t.Fatalf("token 上限不对：%d", SkillGenerateMaxTokens)
	}
	if SkillGenerateMaxNameChars != 64 {
		t.Fatalf("名字上限不对：%d", SkillGenerateMaxNameChars)
	}
	// **slug 比名字上限短**
	if SkillSlugMaxChars >= SkillGenerateMaxNameChars {
		t.Fatal("slug 应更短")
	}
	if SkillSlugFallback != "generated_skill" {
		t.Fatalf("兜底名不对：%q", SkillSlugFallback)
	}
}

// ---------- slug 派生 ----------

// **基本转换**。
func TestSlugifySkillName(t *testing.T) {
	cases := map[string]string{
		"Code Review":     "code_review",
		"simple":          "simple",
		"with-dash":       "with-dash",
		"with_underscore": "with_underscore",
		"UPPER":           "upper",
		"  padded  ":      "padded",
		"multi   spaces":  "multi_spaces",
		"tab\there":       "tab_here",
		"newline\nhere":   "newline_here",
	}
	for input, want := range cases {
		if got := SlugifySkillName(input); got != want {
			t.Errorf("%q 应是 %q：%q", input, want, got)
		}
	}
}

// **非 ASCII 被丢弃，落兜底**。
func TestSlugifySkillNameNonASCII(t *testing.T) {
	// **中文全丢** → 兜底
	if got := SlugifySkillName("中文技能"); got != SkillSlugFallback {
		t.Fatalf("中文应落兜底：%q", got)
	}
	// **混合：只留 ASCII**
	if got := SlugifySkillName("code 审查 review"); got != "code_review" {
		t.Fatalf("应只留 ASCII：%q", got)
	}
	// 重音字母
	if got := SlugifySkillName("café"); got != "caf" {
		t.Fatalf("é 应丢弃：%q", got)
	}
}

// **标点被丢弃**。
func TestSlugifySkillNamePunctuation(t *testing.T) {
	// 句号、逗号、感叹号都丢弃
	if got := SlugifySkillName("hello, world!"); got != "hello_world" {
		t.Fatalf("标点应丢弃：%q", got)
	}
	// 括号
	if got := SlugifySkillName("fn(x)"); got != "fnx" {
		t.Fatalf("括号应丢弃：%q", got)
	}
	// 斜杠
	if got := SlugifySkillName("a/b"); got != "ab" {
		t.Fatalf("斜杠应丢弃：%q", got)
	}
}

// **连续下划线折叠**。
func TestSlugifySkillNameCollapse(t *testing.T) {
	// 多个空格 → 多个 `_` → 折叠成一个
	if got := SlugifySkillName("a    b"); got != "a_b" {
		t.Fatalf("应折叠：%q", got)
	}
	// 混合来源的连续 `_`
	if got := SlugifySkillName("a_ _b"); got != "a_b" {
		t.Fatalf("应折叠：%q", got)
	}
}

// **首尾下划线去掉**。
func TestSlugifySkillNameTrim(t *testing.T) {
	if got := SlugifySkillName("  leading and trailing  "); got != "leading_and_trailing" {
		t.Fatalf("应去首尾：%q", got)
	}
	// 前导标点丢弃后可能露出前导 `_`
	if got := SlugifySkillName("!a"); got != "a" {
		t.Fatalf("应去首：%q", got)
	}
}

// **截断 32 后再去一次尾部 `_`**。
func TestSlugifySkillNameTruncate(t *testing.T) {
	// 31 个 a + `_` + b
	long := strings.Repeat("a", 31) + "_b"
	got := SlugifySkillName(long)

	// **截到 32 是 31 个 a + `_`，尾部 `_` 再去掉**
	if got != strings.Repeat("a", 31) {
		t.Fatalf("应截断并去尾：%q (len=%d)", got, len(got))
	}
	if len(got) > SkillSlugMaxChars {
		t.Fatalf("不该超 32：%d", len(got))
	}
}

// **兜底**。
func TestSlugifySkillNameEmpty(t *testing.T) {
	for _, input := range []string{"", "   ", "中文", "!!!", "___"} {
		if got := SlugifySkillName(input); got != SkillSlugFallback {
			t.Errorf("%q 应落兜底：%q", input, got)
		}
	}
}

// 派生结果总能当技能名。
func TestSlugifySkillNameAlwaysValid(t *testing.T) {
	inputs := []string{
		"Code Review", "中文", "", "!!!", "a b c",
		"UPPER CASE", strings.Repeat("x", 100),
	}
	for _, input := range inputs {
		slug := SlugifySkillName(input)
		if !IsSafeGeneratedSkillName(slug) {
			t.Errorf("%q 派生的 %q 不是合法技能名", input, slug)
		}
	}
}

// ---------- markdown 提取 ----------

// **四步**。
func TestExtractSkillMarkdown(t *testing.T) {
	// **无围栏 → 原样**
	if got := ExtractSkillMarkdown("just text"); got != "just text" {
		t.Fatalf("不对：%q", got)
	}

	// **有围栏**
	got := ExtractSkillMarkdown("```markdown\n# Title\nBody\n```")
	if got != "# Title\nBody" {
		t.Fatalf("应去围栏：%q", got)
	}

	// **无语言标记**
	got = ExtractSkillMarkdown("```\n# Title\n```")
	if got != "# Title" {
		t.Fatalf("不对：%q", got)
	}
}

// **没有收尾围栏时不报错**。
func TestExtractSkillMarkdownUnclosed(t *testing.T) {
	got := ExtractSkillMarkdown("```markdown\n# Title\nBody")

	if got != "# Title\nBody" {
		t.Fatalf("不对：%q", got)
	}
}

// **收尾行用 startswith**。
func TestExtractSkillMarkdownTrailingVariant(t *testing.T) {
	// 结尾是 ``` 带额外文字
	got := ExtractSkillMarkdown("```\nBody\n```end")

	if got != "Body" {
		t.Fatalf("应识别变体收尾：%q", got)
	}
}

// **首尾空白去掉**。
func TestExtractSkillMarkdownTrim(t *testing.T) {
	got := ExtractSkillMarkdown("  \n```\nBody\n```\n  ")

	if got != "Body" {
		t.Fatalf("应去空白：%q", got)
	}
}

// 只有围栏。
func TestExtractSkillMarkdownEmptyBody(t *testing.T) {
	got := ExtractSkillMarkdown("```\n```")

	if got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// ---------- 名字校验 ----------

func TestValidateGeneratedSkillName(t *testing.T) {
	// 合法
	if _, err := ValidateGeneratedSkillName("my-skill"); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// **超长**
	long := strings.Repeat("a", SkillGenerateMaxNameChars+1)
	if _, err := ValidateGeneratedSkillName(long); err == nil {
		t.Fatal("应报超长")
	}

	// 格式错误
	if _, err := ValidateGeneratedSkillName("has space"); err == nil {
		t.Fatal("应报格式")
	}
}

// ---------- 附件收集 ----------

// **四步**。
func TestCollectSkillAttachments(t *testing.T) {
	dir := t.TempDir()

	// 定义文件（应排除）
	if err := os.WriteFile(filepath.Join(dir, SkillMdFileName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SkillMetaFileName), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 普通附件
	if err := os.WriteFile(filepath.Join(dir, "script.py"), []byte("print(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 子目录里的附件
	sub := filepath.Join(dir, "docs")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "readme.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	attachments, err := CollectSkillAttachments(dir)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **只收两个普通附件**
	if len(attachments) != 2 {
		t.Fatalf("应有 2 个：%v", attachments)
	}
	// **排除定义文件**
	for _, item := range attachments {
		if strings.Contains(item, SkillMdFileName) || strings.Contains(item, SkillMetaFileName) {
			t.Errorf("不该含定义文件：%q", item)
		}
	}
	// **路径用正斜杠**
	for _, item := range attachments {
		if strings.Contains(item, "\\") {
			t.Errorf("不该含反斜杠：%q", item)
		}
	}
	// **排序**
	if attachments[0] > attachments[1] {
		t.Fatalf("应排序：%v", attachments)
	}
}

// **超限报错**。
func TestCollectSkillAttachmentsTooLarge(t *testing.T) {
	dir := t.TempDir()

	// 创建一个超过上限的文件（用 Truncate 避免真写 10 MiB）
	path := filepath.Join(dir, "huge.bin")
	handle, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Truncate(SkillMdMaxFileBytes + 1); err != nil {
		_ = handle.Close()
		t.Skip("此平台不支持 Truncate")
	}
	_ = handle.Close()

	_, err = CollectSkillAttachments(dir)
	if err == nil {
		t.Fatal("应报超限")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("消息不对：%v", err)
	}
}

// 空目录。
func TestCollectSkillAttachmentsEmpty(t *testing.T) {
	dir := t.TempDir()

	attachments, err := CollectSkillAttachments(dir)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(attachments) != 0 {
		t.Fatalf("应是空：%v", attachments)
	}
}

// ---------- 目录遍历 ----------

// **三道**。
func TestIterSkillDirs(t *testing.T) {
	root := t.TempDir()

	// 一个真技能
	realSkill := filepath.Join(root, "skill-a")
	if err := os.MkdirAll(realSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realSkill, SkillMdFileName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 一个没有 SKILL.md 的目录
	empty := filepath.Join(root, "not-a-skill")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	// 一个文件
	if err := os.WriteFile(filepath.Join(root, "loose.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	dirs := IterSkillDirs(root)

	// **只收有 SKILL.md 的目录**
	if len(dirs) != 1 {
		t.Fatalf("应只有 1 个：%v", dirs)
	}
	if !strings.HasSuffix(dirs[0], "skill-a") {
		t.Fatalf("不对：%q", dirs[0])
	}
}

// **根不存在 → 空列表，不报错**。
func TestIterSkillDirsMissingRoot(t *testing.T) {
	dirs := IterSkillDirs(filepath.Join(t.TempDir(), "nonexistent"))

	if len(dirs) != 0 {
		t.Fatalf("应是空：%v", dirs)
	}
}

// ---------- sidecar ----------

// **三处条件覆盖**。
func TestReadSkillSidecar(t *testing.T) {
	dir := t.TempDir()

	write := func(content string) {
		if err := os.WriteFile(filepath.Join(dir, SkillMetaFileName),
			[]byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 全部三项
	write(`{"auto_inject": false, "origin": "market:x/y", "version": "2.0.0"}`)
	overrides := ReadSkillSidecar(dir)
	if !overrides.HasAutoInject || overrides.AutoInject {
		t.Fatalf("auto_inject 应是 false：%+v", overrides)
	}
	if overrides.Origin != "market:x/y" {
		t.Fatalf("origin 不对：%q", overrides.Origin)
	}
	if overrides.Version != "2.0.0" {
		t.Fatalf("version 不对：%q", overrides.Version)
	}
}

// **`false` 是有效值**。
func TestReadSkillSidecarFalseValue(t *testing.T) {
	dir := t.TempDir()
	content := `{"auto_inject": false}`
	if err := os.WriteFile(filepath.Join(dir, SkillMetaFileName),
		[]byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	overrides := ReadSkillSidecar(dir)

	// **有该键**
	if !overrides.HasAutoInject {
		t.Fatal("应检出该键存在")
	}
	// **值是 false**
	if overrides.AutoInject {
		t.Fatal("值应是 false")
	}
}

// **缺键与 false 不同**。
func TestReadSkillSidecarMissingKey(t *testing.T) {
	dir := t.TempDir()
	content := `{"origin": "local"}`
	if err := os.WriteFile(filepath.Join(dir, SkillMetaFileName),
		[]byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	overrides := ReadSkillSidecar(dir)

	// **没有该键**
	if overrides.HasAutoInject {
		t.Fatal("不该检出该键")
	}
}

// **空 version 不覆盖**。
func TestReadSkillSidecarEmptyVersion(t *testing.T) {
	dir := t.TempDir()
	content := `{"version": "   "}`
	if err := os.WriteFile(filepath.Join(dir, SkillMetaFileName),
		[]byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	overrides := ReadSkillSidecar(dir)

	if overrides.Version != "" {
		t.Fatalf("空 version 不该覆盖：%q", overrides.Version)
	}
}

// **坏 JSON 不报错**。
func TestReadSkillSidecarBadJSON(t *testing.T) {
	dir := t.TempDir()

	for _, content := range []string{"{broken", "not json", "", `[1,2]`} {
		if err := os.WriteFile(filepath.Join(dir, SkillMetaFileName),
			[]byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		overrides := ReadSkillSidecar(dir)
		if overrides.HasAutoInject || overrides.Origin != "" || overrides.Version != "" {
			t.Errorf("%q 应得空覆盖：%+v", content, overrides)
		}
	}
}

// ---------- 加载目录 ----------

// helper：造一个技能目录。
func makeSkillDir(t *testing.T, dirName, content string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SkillMdFileName),
		[]byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// **九道校验通过的情形**。
func TestLoadSkillDir(t *testing.T) {
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\ndescription: Does things\nversion: 1.2.3\n---\n# Body")

	skill, err := LoadSkillDir(dir)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if skill.Name != "my-skill" {
		t.Fatalf("name 不对：%q", skill.Name)
	}
	if skill.Description != "Does things" {
		t.Fatalf("描述不对：%q", skill.Description)
	}
	if skill.Version != "1.2.3" {
		t.Fatalf("版本不对：%q", skill.Version)
	}
	// **exec 缺省 prompt**
	if skill.ExecType != SkillTypePrompt {
		t.Fatalf("exec_type 不对：%q", skill.ExecType)
	}
	// **正文来自 body**
	if !strings.Contains(skill.Source, "# Body") {
		t.Fatalf("正文不对：%q", skill.Source)
	}
	// **source_dir 被设置**
	if skill.SourceDir != dir {
		t.Fatalf("source_dir 不对：%q", skill.SourceDir)
	}
	// **auto_inject 缺省 true**
	if !skill.AutoInject {
		t.Fatal("auto_inject 应缺省 true")
	}
}

// **缺 SKILL.md**。
func TestLoadSkillDirMissingMd(t *testing.T) {
	dir := t.TempDir()

	_, err := LoadSkillDir(dir)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "SKILL.md not found") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **name 必须等于目录名**。
func TestLoadSkillDirNameMismatch(t *testing.T) {
	dir := makeSkillDir(t, "actual-dir",
		"---\nname: different-name\ndescription: x\n---\n")

	_, err := LoadSkillDir(dir)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "must equal directory name") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **name 缺失**。
func TestLoadSkillDirMissingName(t *testing.T) {
	dir := makeSkillDir(t, "my-skill",
		"---\ndescription: x\n---\n")

	_, err := LoadSkillDir(dir)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "'name' is required") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **description 缺失**。
func TestLoadSkillDirMissingDescription(t *testing.T) {
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\n---\n")

	_, err := LoadSkillDir(dir)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "'description' is required") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **description 超长**。
func TestLoadSkillDirDescriptionTooLong(t *testing.T) {
	long := strings.Repeat("x", SkillMdMaxDescriptionChars+1)
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\ndescription: "+long+"\n---\n")

	_, err := LoadSkillDir(dir)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **compatibility 超长**。
func TestLoadSkillDirCompatibilityTooLong(t *testing.T) {
	long := strings.Repeat("x", SkillMdMaxCompatibilityChars+1)
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\ndescription: d\ncompatibility: "+long+"\n---\n")

	_, err := LoadSkillDir(dir)

	if err == nil {
		t.Fatal("应报错")
	}
}

// **metadata 非映射则包装**。
func TestLoadSkillDirMetadataWrapped(t *testing.T) {
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\ndescription: d\nmetadata: plain string\n---\n")

	skill, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **包成 {"value": ...}**
	if _, exists := skill.Metadata["value"]; !exists {
		t.Fatalf("应包成 value：%v", skill.Metadata)
	}
}

// **sidecar 覆盖**。
func TestLoadSkillDirSidecarOverride(t *testing.T) {
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\ndescription: d\nversion: 1.0.0\n---\n")

	// 写 sidecar
	sidecar := `{"auto_inject": false, "origin": "market:m/x", "version": "9.9.9"}`
	if err := os.WriteFile(filepath.Join(dir, SkillMetaFileName),
		[]byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}

	skill, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **三处都被覆盖**
	if skill.AutoInject {
		t.Fatal("auto_inject 应被覆盖成 false")
	}
	if skill.Origin != "market:m/x" {
		t.Fatalf("origin 不对：%q", skill.Origin)
	}
	if skill.Version != "9.9.9" {
		t.Fatalf("version 应被覆盖：%q", skill.Version)
	}
}

// **allowed-tools 从 frontmatter 读**。
func TestLoadSkillDirAllowedTools(t *testing.T) {
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\ndescription: d\nallowed-tools: Read, Write, Bash\n---\n")

	skill, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if len(skill.AllowedTools) != 3 {
		t.Fatalf("应有 3 个工具：%v", skill.AllowedTools)
	}
}

// **附件被收集**。
func TestLoadSkillDirAttachments(t *testing.T) {
	dir := makeSkillDir(t, "my-skill",
		"---\nname: my-skill\ndescription: d\n---\n")

	if err := os.WriteFile(filepath.Join(dir, "helper.py"),
		[]byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	skill, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if len(skill.Attachments) != 1 {
		t.Fatalf("应有 1 个附件：%v", skill.Attachments)
	}
}

// ---------- 内置根 ----------

func TestBuiltinSkillsRootEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(SkillMdBuiltinEnv, dir)

	root, exists, isExplicit := BuiltinSkillsRoot()

	if !exists {
		t.Fatal("应存在")
	}
	if !isExplicit {
		t.Fatal("应是显式")
	}
	if root != dir {
		t.Fatalf("路径不对：%q", root)
	}
}

// **显式指定但不存在**。
func TestBuiltinSkillsRootEnvMissing(t *testing.T) {
	t.Setenv(SkillMdBuiltinEnv, filepath.Join(t.TempDir(), "nonexistent"))

	_, exists, isExplicit := BuiltinSkillsRoot()

	if exists {
		t.Fatal("不该存在")
	}
	// **仍标记为显式**（好让调用方记警告）
	if !isExplicit {
		t.Fatal("应标记为显式")
	}
}

// 去重。
func TestDedupeSkillRoots(t *testing.T) {
	dir := t.TempDir()
	dup := filepath.Join(dir, "a")
	if err := os.MkdirAll(dup, 0o755); err != nil {
		t.Fatal(err)
	}

	roots := DedupeSkillRoots([]string{dup, dup, filepath.Join(dir, "b")})

	// **重复被去掉**
	if len(roots) != 2 {
		t.Fatalf("应剩 2 个：%v", roots)
	}
	// **顺序保留**
	if roots[0] != dup {
		t.Fatalf("顺序不对：%v", roots)
	}
}

// **按解析后的路径判重**。
func TestDedupeSkillRootsResolved(t *testing.T) {
	dir := t.TempDir()

	roots := DedupeSkillRoots([]string{dir, dir + string(filepath.Separator)})

	// **规范化后是同一个**
	if len(roots) != 1 {
		t.Fatalf("应剩 1 个：%v", roots)
	}
}

// ---------- 描述 ----------

func TestDescribeSkillDirLoad(t *testing.T) {
	// nil
	if got := DescribeSkillDirLoad(nil); !strings.Contains(got, "not loaded") {
		t.Fatalf("应说未加载：%q", got)
	}

	skill := &SkillDef{
		Name: "x", Version: "1.0",
		Attachments: []string{"a"}, AllowedTools: []string{"Read"},
	}
	desc := DescribeSkillDirLoad(skill)
	for _, expected := range []string{"x", "1.0"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeAttachments(t *testing.T) {
	if got := DescribeAttachments([]string{"a", "b"}); !strings.Contains(got, "2 file") {
		t.Fatalf("描述不对：%q", got)
	}
}

// ---------- 端到端 ----------

// 一次从目录加载技能的完整链。
func TestSkillDirLoadEndToEnd(t *testing.T) {
	dir := makeSkillDir(t, "code-review", `---
name: code-review
description: Reviews code
version: 2.1.0
metadata:
  author: someone
allowed-tools: Read, Grep
---

# Code Review

Instructions here.
`)

	// 加一个附件
	if err := os.WriteFile(filepath.Join(dir, "checklist.md"),
		[]byte("- item"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. **加载**
	skill, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. **校验各字段**
	if skill.Name != "code-review" {
		t.Fatalf("name 不对：%q", skill.Name)
	}
	if skill.Version != "2.1.0" {
		t.Fatalf("version 不对：%q", skill.Version)
	}
	if len(skill.AllowedTools) != 2 {
		t.Fatalf("工具不对：%v", skill.AllowedTools)
	}
	if len(skill.Attachments) != 1 {
		t.Fatalf("附件不对：%v", skill.Attachments)
	}
	if skill.Metadata["author"] != "someone" {
		t.Fatalf("metadata 不对：%v", skill.Metadata)
	}

	// 3. **序列化后形状正确**
	dict := SkillDict(*skill)
	exec, ok := dict["exec"].(map[string]any)
	if !ok {
		t.Fatalf("exec 应是对象：%T", dict["exec"])
	}
	if exec["type"] != SkillTypePrompt {
		t.Fatalf("exec.type 不对：%v", exec["type"])
	}

	// 4. **目录遍历能找到它**
	dirs := IterSkillDirs(filepath.Dir(dir))
	if len(dirs) != 1 {
		t.Fatalf("应找到 1 个：%v", dirs)
	}
}

// 一次生成名字的完整链。
func TestSkillGenerateEndToEnd(t *testing.T) {
	// 1. **从描述派生**
	//
	// 完整形式是 `automatically_review_pull_requests`（34 字符），
	// **截断到 32 字符后尾部 `ts` 被丢掉**。
	slug := SlugifySkillName("Automatically Review Pull Requests")
	if slug != "automatically_review_pull_reques" {
		t.Fatalf("slug 不对：%q (len=%d)", slug, len(slug))
	}

	// 2. **截断到 32**
	if len(slug) > SkillSlugMaxChars {
		t.Fatalf("不该超 32：%d", len(slug))
	}
	// **对照：短描述不被截断**
	short := SlugifySkillName("Code Review")
	if short != "code_review" {
		t.Fatalf("短描述不该变：%q", short)
	}

	// 3. **校验名字合法**
	if !IsSafeGeneratedSkillName(slug) {
		t.Fatalf("派生的名字应合法：%q", slug)
	}

	// 4. **从模型输出提取 markdown**
	raw := "```markdown\n---\nname: " + slug + "\ndescription: x\n---\n# Body\n```"
	extracted := ExtractSkillMarkdown(raw)
	if !strings.HasPrefix(extracted, "---") {
		t.Fatalf("提取不对：%q", extracted)
	}

	// 5. **提取的文本能被解析**
	mapping, _, err := ParseFrontmatter(extracted)
	if err != nil {
		t.Fatalf("应能解析：%v", err)
	}
	if mapping["name"] != slug {
		t.Fatalf("name 不对：%v", mapping["name"])
	}
}
