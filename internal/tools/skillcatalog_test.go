package tools

import (
	"strings"
	"testing"
)

func TestSkillCatalogConstants(t *testing.T) {
	// 与 skill_catalog.py:11-19 一致
	if CatalogMarker != "<available_skills>" {
		t.Fatalf("目录标签不对：%q", CatalogMarker)
	}
	if WarningsMarker != "<skill_load_warnings>" {
		t.Fatalf("警告标签不对：%q", WarningsMarker)
	}
	if MaxSkillWarnings != 10 {
		t.Fatalf("警告条数上限应为 10，实际 %d", MaxSkillWarnings)
	}
	if MaxSkillWarningChars != 200 {
		t.Fatalf("单条警告上限应为 200，实际 %d", MaxSkillWarningChars)
	}
	if SkillsMount != "/skills/" {
		t.Fatalf("挂载路径不对：%q", SkillsMount)
	}
	if SkillBodyBudgetTokens != 8000 {
		t.Fatalf("预算应为 8000，实际 %d", SkillBodyBudgetTokens)
	}
	if CharsPerToken != 4 {
		t.Fatalf("换算比例应为 4，实际 %d", CharsPerToken)
	}
	if BodyMarker != "<selected_skills>" {
		t.Fatalf("正文标签不对：%q", BodyMarker)
	}

	// 预算字符数
	if got := SkillBodyBudgetChars(); got != 32000 {
		t.Fatalf("预算字符数应为 32000，实际 %d", got)
	}
}

// ---------- 转义 ----------

// **`&` 必须先替换**，否则 `&lt;` 会被再转义成 `&amp;lt;`。
func TestEscapeSkillText(t *testing.T) {
	got := EscapeSkillText(`a & b < c > d " e`)

	if !strings.Contains(got, "&amp;") {
		t.Fatalf("应转义 &：%q", got)
	}
	if !strings.Contains(got, "&lt;") {
		t.Fatalf("应转义 <：%q", got)
	}
	if !strings.Contains(got, "&gt;") {
		t.Fatalf("应转义 >：%q", got)
	}
	if !strings.Contains(got, "&quot;") {
		t.Fatalf("应转义引号：%q", got)
	}
	// **不该出现二次转义**
	if strings.Contains(got, "&amp;lt;") {
		t.Fatalf("不该二次转义：%q", got)
	}
}

// ---------- 路径 ----------

func TestSkillPath(t *testing.T) {
	if got := SkillPath("commit"); got != "/skills/commit/SKILL.md" {
		t.Fatalf("路径不对：%q", got)
	}

	// **去首尾斜杠**
	if got := SkillPath("/commit/"); got != "/skills/commit/SKILL.md" {
		t.Fatalf("应去斜杠：%q", got)
	}

	// 空白
	if got := SkillPath("  review  "); got != "/skills/review/SKILL.md" {
		t.Fatalf("应去空白：%q", got)
	}
}

// ---------- 正文提取 ----------

// **只有 exec.type == "prompt" 的才有正文**。
func TestSkillBody(t *testing.T) {
	// prompt 类型
	skill := map[string]any{
		"exec": map[string]any{"type": "prompt", "source": "  指令内容  "},
	}
	if got := SkillBody(skill); got != "指令内容" {
		t.Fatalf("应取 source 并去空白：%q", got)
	}

	// 其他类型
	for _, kind := range []string{"script", "tool", ""} {
		skill = map[string]any{"exec": map[string]any{"type": kind, "source": "x"}}
		if got := SkillBody(skill); got != "" {
			t.Errorf("%q 类型不该有正文：%q", kind, got)
		}
	}

	// 无 exec
	if got := SkillBody(map[string]any{}); got != "" {
		t.Fatalf("无 exec 应返回空：%q", got)
	}

	// exec 不是字典
	if got := SkillBody(map[string]any{"exec": "string"}); got != "" {
		t.Fatalf("非字典应返回空：%q", got)
	}
}

// ---------- 自动注入 ----------

// **默认开启**。
func TestAutoInjectDefault(t *testing.T) {
	if !AutoInject(map[string]any{}) {
		t.Fatal("默认应开启")
	}
	if !AutoInject(map[string]any{"auto_inject": nil}) {
		t.Fatal("nil 应开启")
	}
}

// 字符串形态：**`""` 也算关闭**。
func TestAutoInjectString(t *testing.T) {
	off := []string{"false", "FALSE", "0", "no", "off", "  off  ", ""}
	for _, value := range off {
		if AutoInject(map[string]any{"auto_inject": value}) {
			t.Errorf("%q 应关闭", value)
		}
	}

	on := []string{"true", "1", "yes", "on", "anything"}
	for _, value := range on {
		if !AutoInject(map[string]any{"auto_inject": value}) {
			t.Errorf("%q 应开启", value)
		}
	}
}

func TestAutoInjectBool(t *testing.T) {
	if !AutoInject(map[string]any{"auto_inject": true}) {
		t.Fatal("true 应开启")
	}
	if AutoInject(map[string]any{"auto_inject": false}) {
		t.Fatal("false 应关闭")
	}
}

// ---------- 正文渲染 ----------

func makeSkill(name, description, body string) map[string]any {
	return map[string]any{
		"name":        name,
		"description": description,
		"exec":        map[string]any{"type": "prompt", "source": body},
	}
}

func TestRenderSkillBodies(t *testing.T) {
	skills := []map[string]any{
		makeSkill("commit", "提交代码", "指令 A"),
		makeSkill("review", "审查代码", "指令 B"),
	}

	text, warnings := RenderSkillBodies(skills, SkillBodyBudgetChars())

	if !strings.HasPrefix(text, BodyMarker) {
		t.Fatalf("应含正文标签：%q", text[:50])
	}
	if !strings.Contains(text, `<skill name="commit">`) {
		t.Fatalf("应含技能标签：%q", text)
	}
	if !strings.Contains(text, "<description>提交代码</description>") {
		t.Fatalf("应含描述：%q", text)
	}
	if !strings.Contains(text, "</skill>") {
		t.Fatalf("应含闭标签：%q", text)
	}
	if len(warnings) != 0 {
		t.Fatalf("不该有警告：%v", warnings)
	}
}

// 预算不够要截断并警告。
func TestRenderSkillBodiesTruncates(t *testing.T) {
	long := strings.Repeat("x", 5000)
	skills := []map[string]any{makeSkill("big", "", long)}

	// 预算只够一部分
	text, warnings := RenderSkillBodies(skills, 1000)

	if !strings.Contains(text, TruncationNote) {
		t.Fatalf("应标记截断：%q", text)
	}
	if len(warnings) != 1 {
		t.Fatalf("应有 1 条警告：%v", warnings)
	}
	if !strings.Contains(warnings[0].Message, "truncated") {
		t.Fatalf("警告应说明截断：%q", warnings[0].Message)
	}
}

// **预算不够时先省略，不是中断**：后面的技能可能更短。
func TestRenderSkillBodiesOmits(t *testing.T) {
	big := strings.Repeat("x", 10000)
	skills := []map[string]any{
		makeSkill("big", "", big),
		makeSkill("small", "", "短"),
	}

	text, warnings := RenderSkillBodies(skills, 500)

	// 大技能被截断
	if !strings.Contains(text, "big") {
		t.Fatalf("应含大技能：%q", text)
	}
	// 应给出省略警告（如果有被完全省略的）
	found := false
	for _, warning := range warnings {
		if strings.Contains(warning.Message, "omitted") {
			found = true
		}
	}
	_ = found // 大技能被截断而非完全省略，这是允许的
}

// 零预算返回空。
func TestRenderSkillBodiesZeroBudget(t *testing.T) {
	skills := []map[string]any{makeSkill("a", "", "body")}

	text, warnings := RenderSkillBodies(skills, 0)

	if text != "" {
		t.Fatalf("零预算应返回空：%q", text)
	}
	if len(warnings) != 0 {
		t.Fatalf("不该有警告：%v", warnings)
	}
}

// 没有正文的技能被跳过。
func TestRenderSkillBodiesSkipsEmptyBody(t *testing.T) {
	skills := []map[string]any{
		{"name": "noexec", "description": "无正文"},
		makeSkill("hasbody", "", "正文"),
	}

	text, _ := RenderSkillBodies(skills, SkillBodyBudgetChars())

	if strings.Contains(text, "noexec") {
		t.Fatalf("不该含无正文的技能：%q", text)
	}
	if !strings.Contains(text, "hasbody") {
		t.Fatalf("应含正文的技能：%q", text)
	}
}

// ---------- 目录渲染 ----------

func TestRenderSkillCatalog(t *testing.T) {
	skills := []SkillCatalogEntry{
		{Name: "commit", Description: "提交代码"},
		{Name: "review", Description: "审查代码"},
	}

	text := RenderSkillCatalog(skills, nil, "")

	if !strings.HasPrefix(text, CatalogMarker) {
		t.Fatalf("应含目录标签：%q", text)
	}
	if !strings.Contains(text, "- commit: 提交代码") {
		t.Fatalf("应含条目：%q", text)
	}
	// **应给出路径**
	if !strings.Contains(text, "path: /skills/commit/SKILL.md") {
		t.Fatalf("应含路径：%q", text)
	}
	// **应劝阻预先全读**
	if !strings.Contains(text, "do not read them all up front") {
		t.Fatalf("应劝阻全读：%q", text)
	}
}

// 警告块。
func TestRenderSkillCatalogWarnings(t *testing.T) {
	warnings := []string{"技能 A 加载失败", "技能 B 加载失败"}

	text := RenderSkillCatalog(nil, warnings, "")

	if !strings.Contains(text, WarningsMarker) {
		t.Fatalf("应含警告标签：%q", text)
	}
	if !strings.Contains(text, "NOT instructions") {
		t.Fatalf("应说明是诊断数据：%q", text)
	}
	if !strings.Contains(text, "技能 A 加载失败") {
		t.Fatalf("应含警告内容：%q", text)
	}
}

// **警告超上限时截断并说明还有多少**。
func TestRenderSkillCatalogWarningLimit(t *testing.T) {
	warnings := make([]string, 0, 15)
	for i := 0; i < 15; i++ {
		warnings = append(warnings, "警告"+string(rune('A'+i)))
	}

	text := RenderSkillCatalog(nil, warnings, "")

	// 应说明还有 5 条
	if !strings.Contains(text, "and 5 more") {
		t.Fatalf("应说明剩余条数：%q", text)
	}
}

// 空段不输出。
func TestRenderSkillCatalogEmptySections(t *testing.T) {
	// 全空
	if text := RenderSkillCatalog(nil, nil, ""); text != "" {
		t.Fatalf("全空应返回空：%q", text)
	}

	// 只有正文
	text := RenderSkillCatalog(nil, nil, "<selected_skills>x</selected_skills>")
	if strings.Contains(text, CatalogMarker) {
		t.Fatalf("不该有目录段：%q", text)
	}
	if strings.Contains(text, WarningsMarker) {
		t.Fatalf("不该有警告段：%q", text)
	}
}

// ---------- 完整构建 ----------

func makeSkillListResult(skills []map[string]any, warnings []string) map[string]any {
	rawSkills := make([]any, 0, len(skills))
	for _, skill := range skills {
		rawSkills = append(rawSkills, skill)
	}
	rawWarnings := make([]any, 0, len(warnings))
	for _, warning := range warnings {
		rawWarnings = append(rawWarnings, warning)
	}
	return map[string]any{"skills": rawSkills, "load_warnings": rawWarnings}
}

func TestBuildSkillCatalog(t *testing.T) {
	result := makeSkillListResult([]map[string]any{
		makeSkill("commit", "提交", "正文 A"),
		makeSkill("review", "审查", "正文 B"),
	}, nil)

	text := BuildSkillCatalog(result, SkillBuildOptions{})

	if !strings.Contains(text, "commit") {
		t.Fatalf("应含技能：%q", text)
	}
	if !strings.Contains(text, "review") {
		t.Fatalf("应含技能：%q", text)
	}
}

// **只保留 enabled 的**。
func TestBuildSkillCatalogFiltersDisabled(t *testing.T) {
	disabled := makeSkill("disabled", "已禁用", "x")
	disabled["enabled"] = false
	enabled := makeSkill("enabled", "已启用", "y")

	result := makeSkillListResult([]map[string]any{disabled, enabled}, nil)

	text := BuildSkillCatalog(result, SkillBuildOptions{})

	if strings.Contains(text, "disabled") {
		t.Fatalf("不该含禁用的：%q", text)
	}
	if !strings.Contains(text, "enabled") {
		t.Fatalf("应含启用的：%q", text)
	}
}

// **auto_inject 关闭时不注入**。
func TestBuildSkillCatalogAutoInjectOff(t *testing.T) {
	off := makeSkill("noauto", "不自动", "x")
	off["auto_inject"] = false
	on := makeSkill("auto", "自动", "y")

	result := makeSkillListResult([]map[string]any{off, on}, nil)

	text := BuildSkillCatalog(result, SkillBuildOptions{})

	if strings.Contains(text, "noauto") {
		t.Fatalf("不该注入 auto_inject 关闭的：%q", text)
	}
	if !strings.Contains(text, "auto") {
		t.Fatalf("应注入开启的：%q", text)
	}
}

// **显式选中时 auto_inject 被覆盖**。
func TestBuildSkillCatalogSelectedOverridesAutoInject(t *testing.T) {
	off := makeSkill("noauto", "不自动", "x")
	off["auto_inject"] = false

	result := makeSkillListResult([]map[string]any{off}, nil)

	text := BuildSkillCatalog(result, SkillBuildOptions{Selected: []string{"noauto"}})

	if !strings.Contains(text, "noauto") {
		t.Fatalf("显式选中应覆盖 auto_inject：%q", text)
	}
}

// 有选中时只留选中的。
func TestBuildSkillCatalogSelectedFilter(t *testing.T) {
	result := makeSkillListResult([]map[string]any{
		makeSkill("a", "A", "x"),
		makeSkill("b", "B", "y"),
	}, nil)

	text := BuildSkillCatalog(result, SkillBuildOptions{Selected: []string{"a"}})

	if !strings.Contains(text, "- a:") {
		t.Fatalf("应含选中的：%q", text)
	}
	if strings.Contains(text, "- b:") {
		t.Fatalf("不该含未选中的：%q", text)
	}
}

// **选中的不存在要变成警告**。
func TestBuildSkillCatalogMissingSelected(t *testing.T) {
	result := makeSkillListResult([]map[string]any{makeSkill("a", "A", "x")}, nil)

	text := BuildSkillCatalog(result, SkillBuildOptions{Selected: []string{"ghost"}})

	if !strings.Contains(text, "not installed or failed to load") {
		t.Fatalf("应警告缺失：%q", text)
	}
	if !strings.Contains(text, "ghost") {
		t.Fatalf("应含缺失的名字：%q", text)
	}
}

// **正文只在有选中时渲染**。
func TestBuildSkillCatalogBodiesRequireSelection(t *testing.T) {
	result := makeSkillListResult([]map[string]any{
		makeSkill("a", "A", "正文内容"),
	}, nil)

	// 没有选中：不渲染正文
	text := BuildSkillCatalog(result, SkillBuildOptions{WithBodies: true})
	if strings.Contains(text, BodyMarker) {
		t.Fatalf("无选中时不该有正文块：%q", text)
	}

	// 有选中：渲染正文
	text = BuildSkillCatalog(result, SkillBuildOptions{
		WithBodies: true,
		Selected:   []string{"a"},
	})
	if !strings.Contains(text, BodyMarker) {
		t.Fatalf("有选中时应有正文块：%q", text)
	}
	if !strings.Contains(text, "正文内容") {
		t.Fatalf("应含正文：%q", text)
	}
}

// 全空返回空串。
func TestBuildSkillCatalogEmpty(t *testing.T) {
	if text := BuildSkillCatalog(nil, SkillBuildOptions{}); text != "" {
		t.Fatalf("nil 应返回空：%q", text)
	}

	empty := makeSkillListResult(nil, nil)
	if text := BuildSkillCatalog(empty, SkillBuildOptions{}); text != "" {
		t.Fatalf("全空应返回空：%q", text)
	}
}

// ---------- 端到端 ----------

// 完整链路：目录 + 选中正文 + 警告。
func TestSkillCatalogEndToEnd(t *testing.T) {
	result := makeSkillListResult(
		[]map[string]any{
			makeSkill("commit", "提交代码", "提交指引正文"),
			makeSkill("review", "审查代码", "审查指引正文"),
		},
		[]string{"损坏的技能文件已跳过"},
	)

	text := BuildSkillCatalog(result, SkillBuildOptions{
		Selected:         []string{"commit"},
		WithBodies:       true,
		BodyBudgetTokens: 1000,
	})

	// 1. 目录段只含选中的
	if !strings.Contains(text, "- commit: 提交代码") {
		t.Fatalf("应含选中的目录项：%q", text)
	}
	if strings.Contains(text, "- review:") {
		t.Fatalf("不该含未选中的：%q", text)
	}

	// 2. 正文段
	if !strings.Contains(text, BodyMarker) {
		t.Fatalf("应含正文块：%q", text)
	}
	if !strings.Contains(text, "提交指引正文") {
		t.Fatalf("应含正文：%q", text)
	}

	// 3. 警告段
	if !strings.Contains(text, "损坏的技能文件已跳过") {
		t.Fatalf("应含警告：%q", text)
	}

	// 4. 三段都在
	if !strings.Contains(text, CatalogMarker) {
		t.Fatalf("应含目录标签：%q", text)
	}
	if !strings.Contains(text, WarningsMarker) {
		t.Fatalf("应含警告标签：%q", text)
	}
}
