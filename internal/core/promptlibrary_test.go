package core

import (
	"strings"
	"testing"
)

func TestPromptConstants(t *testing.T) {
	// **七个分类**
	if len(PromptCategories) != 7 {
		t.Fatalf("应有 7 个分类：%d", len(PromptCategories))
	}
	for _, category := range PromptCategories {
		if !IsKnownPromptCategory(category) {
			t.Errorf("%q 应合法", category)
		}
	}
	if IsKnownPromptCategory("testing") {
		t.Fatal("testing 不是合法分类")
	}

	// **五个目标工位**
	if len(TargetWorkstations) != 5 {
		t.Fatalf("应有 5 个工位：%d", len(TargetWorkstations))
	}
	// **含 workflow**
	if !IsKnownTargetWorkstation(TargetWorkstationWorkflow) {
		t.Fatal("应有 workflow")
	}
	// **不含 plugin**
	if IsKnownTargetWorkstation("plugin") {
		t.Fatal("不该有 plugin")
	}
}

// **两个工位集不同**。
func TestTargetWorkstationDiffersFromCapabilityWorkstation(t *testing.T) {
	// **workflow 只在提示模板的工位集里**
	if !IsKnownTargetWorkstation(TargetWorkstationWorkflow) {
		t.Fatal("提示模板应有 workflow")
	}
	if IsKnownWorkstation(TargetWorkstationWorkflow) {
		t.Fatal("能力工位不应有 workflow")
	}

	// **plugin 只在能力工位集里**
	if !IsKnownWorkstation(WorkstationPlugin) {
		t.Fatal("能力工位应有 plugin")
	}
	if IsKnownTargetWorkstation(WorkstationPlugin) {
		t.Fatal("提示模板不该有 plugin")
	}
}

// ---------- 构造 ----------

// **缺省值**。
func TestNewPromptTemplate(t *testing.T) {
	template := NewPromptTemplate("t1", "Name", PromptCategoryAnalysis,
		TargetWorkstationSkill)

	if template.Version != "1.0.0" {
		t.Fatalf("版本应缺省：%q", template.Version)
	}
	// **空集合不是 nil**
	if template.Tags == nil || template.Variables == nil ||
		template.DefaultParams == nil {
		t.Fatal("空集合不该是 nil")
	}
	// **统计从 0**
	if template.UsageCount != 0 || template.LastUsedAt != 0 {
		t.Fatal("统计应从 0")
	}
}

// ---------- 渲染 ----------

// **三步**。
func TestPromptTemplateRender(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.SystemPrompt = "You are {{role}}."
	template.UserPrompt = "{{question}}"
	template.Variables = []string{"role", "question"}

	system, user, err := template.Render(map[string]any{
		"role": "an assistant", "question": "What is Go?",
	})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if system != "You are an assistant." {
		t.Fatalf("系统提示不对：%q", system)
	}
	if user != "What is Go?" {
		t.Fatalf("用户提示不对：%q", user)
	}
}

// **双花括号是语法**。
func TestPromptTemplateRenderDoubleBraces(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "single {x} and double {{x}}"
	template.Variables = []string{"x"}

	_, user, _ := template.Render(map[string]any{"x": "VALUE"})

	// **只有双花括号被替换**
	if user != "single {x} and double VALUE" {
		t.Fatalf("应只替换双花括号：%q", user)
	}
}

// **default_params 被 params 覆盖**。
func TestPromptTemplateRenderMerge(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "{{x}}-{{y}}"
	template.DefaultParams = map[string]any{"x": "default-x", "y": "default-y"}

	// **y 被覆盖**
	_, user, err := template.Render(map[string]any{"y": "override"})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **x 用缺省，y 用覆盖**
	if user != "default-x-override" {
		t.Fatalf("合并不对：%q", user)
	}
}

// **缺失变量报错**。
func TestPromptTemplateRenderMissing(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.Variables = []string{"a", "b", "c"}

	_, _, err := template.Render(map[string]any{"a": 1})

	if err == nil {
		t.Fatal("应报错")
	}
	// **错误里列出缺失的两个（排序）**
	message := err.Error()
	if !strings.Contains(message, "b") || !strings.Contains(message, "c") {
		t.Fatalf("应列出缺失：%q", message)
	}
	if strings.Contains(message, "'a'") {
		t.Fatalf("不该列 a：%q", message)
	}
}

// **default_params 能满足 variables**。
func TestPromptTemplateRenderDefaultsSatisfyVariables(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "{{x}}"
	template.Variables = []string{"x"}
	template.DefaultParams = map[string]any{"x": "from-default"}

	_, user, err := template.Render(nil)

	if err != nil {
		t.Fatalf("缺省应满足：%v", err)
	}
	if user != "from-default" {
		t.Fatalf("渲染不对：%q", user)
	}
}

// **不在 variables 里的参数也被替换**。
func TestPromptTemplateRenderExtraParams(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "{{extra}}"
	// **variables 是空的**

	_, user, err := template.Render(map[string]any{"extra": "value"})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **仍被替换**
	if user != "value" {
		t.Fatalf("额外参数应被替换：%q", user)
	}
}

// **无占位符时不改文本**。
func TestPromptTemplateRenderNoPlaceholders(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "plain text"

	_, user, err := template.Render(map[string]any{"x": "y"})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if user != "plain text" {
		t.Fatalf("不该改：%q", user)
	}
}

// **非字符串值被转成字符串**。
func TestPromptTemplateRenderCoerce(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "{{num}}/{{flag}}"

	_, user, _ := template.Render(map[string]any{"num": 42, "flag": true})

	if !strings.Contains(user, "42") {
		t.Fatalf("数字应转字符串：%q", user)
	}
	if !strings.Contains(user, "true") {
		t.Fatalf("布尔应转字符串：%q", user)
	}
}

// **nil 值有固定表示**。
func TestPromptTemplateRenderNilValue(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "{{x}}"

	_, user, _ := template.Render(map[string]any{"x": nil})

	// **`<nil>` 而不是空串**
	if user != "<nil>" {
		t.Fatalf("nil 应是 <nil>：%q", user)
	}
}

// 空模板。
func TestPromptTemplateRenderEmpty(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)

	system, user, err := template.Render(nil)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if system != "" || user != "" {
		t.Fatalf("应是空：%q %q", system, user)
	}
}

// ---------- 使用计数 ----------

func TestRecordPromptUsage(t *testing.T) {
	template := NewPromptTemplate("t1", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)

	RecordPromptUsage(&template, 1000.0)

	if template.UsageCount != 1 {
		t.Fatalf("计数不对：%d", template.UsageCount)
	}
	if template.LastUsedAt != 1000.0 {
		t.Fatalf("时间戳不对：%v", template.LastUsedAt)
	}

	// **累加**
	RecordPromptUsage(&template, 2000.0)
	if template.UsageCount != 2 {
		t.Fatalf("应累加：%d", template.UsageCount)
	}
	if template.LastUsedAt != 2000.0 {
		t.Fatalf("时间戳应更新：%v", template.LastUsedAt)
	}
}

// nil 安全。
func TestRecordPromptUsageNil(t *testing.T) {
	RecordPromptUsage(nil, 1.0) // 不该 panic
}

// ---------- 检索 ----------

// helper：造一个模板。
func makePromptTemplate(id, name, description, category, workstation string,
	usageCount int64, tags ...string) PromptTemplate {
	template := NewPromptTemplate(id, name, category, workstation)
	template.Description = description
	template.UsageCount = usageCount
	template.Tags = tags
	return template
}

// helper：造一组模板。
func makePromptSet() []PromptTemplate {
	return []PromptTemplate{
		makePromptTemplate("t1", "Code Review", "reviews code",
			PromptCategoryCodeGen, TargetWorkstationSkill, 10, "review"),
		makePromptTemplate("t2", "Data Analysis", "analyzes data",
			PromptCategoryAnalysis, TargetWorkstationKnowledge, 5, "data"),
		makePromptTemplate("t3", "Debug Helper", "helps debug",
			PromptCategoryDebug, TargetWorkstationSkill, 20, "debug"),
	}
}

// **三步**。
func TestSearchPromptTemplates(t *testing.T) {
	templates := makePromptSet()

	results := SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "code", Limit: 10,
	})

	// **只命中 t1**
	if len(results) != 1 {
		t.Fatalf("应有 1 条：%v", results)
	}
	if results[0].TemplateID != "t1" {
		t.Fatalf("不对：%q", results[0].TemplateID)
	}
}

// **三处子串匹配**。
func TestSearchPromptTemplatesThreeFields(t *testing.T) {
	templates := makePromptSet()

	// **名称**
	if len(SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "review", Limit: 10,
	})) == 0 {
		t.Fatal("名称应匹配")
	}

	// **描述**
	if len(SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "analyzes", Limit: 10,
	})) == 0 {
		t.Fatal("描述应匹配")
	}

	// **标签**
	if len(SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "data", Limit: 10,
	})) == 0 {
		t.Fatal("标签应匹配")
	}
}

// **分类过滤**。
func TestSearchPromptTemplatesCategory(t *testing.T) {
	templates := makePromptSet()

	results := SearchPromptTemplates(templates, PromptSearchRequest{
		Category: PromptCategoryCodeGen, Limit: 10,
	})
	if len(results) != 1 {
		t.Fatalf("应有 1 条：%v", results)
	}
	if results[0].TemplateID != "t1" {
		t.Fatalf("不对：%q", results[0].TemplateID)
	}

	// **空分类不过滤**
	results = SearchPromptTemplates(templates, PromptSearchRequest{Limit: 10})
	if len(results) != 3 {
		t.Fatalf("空分类应返回全部：%d", len(results))
	}
}

// **工位过滤**。
func TestSearchPromptTemplatesWorkstation(t *testing.T) {
	templates := makePromptSet()

	results := SearchPromptTemplates(templates, PromptSearchRequest{
		Workstation: TargetWorkstationSkill, Limit: 10,
	})

	if len(results) != 2 {
		t.Fatalf("应有 2 条：%v", results)
	}
	for _, result := range results {
		if result.TargetWorkstation != TargetWorkstationSkill {
			t.Fatal("工位不对")
		}
	}
}

// **按使用次数降序**。
func TestSearchPromptTemplatesOrder(t *testing.T) {
	templates := makePromptSet()

	results := SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "", Limit: 10, // **空 query 匹配全部**
	})

	if len(results) != 3 {
		t.Fatalf("应有 3 条：%v", results)
	}
	// **t3(20) > t1(10) > t2(5)**
	want := []string{"t3", "t1", "t2"}
	for index, expected := range want {
		if results[index].TemplateID != expected {
			t.Fatalf("第 %d 个应是 %q：%v", index, expected, results)
		}
	}
}

// **空 query 匹配全部**。
func TestSearchPromptTemplatesEmptyQuery(t *testing.T) {
	templates := makePromptSet()

	results := SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "", Limit: 10,
	})

	if len(results) != 3 {
		t.Fatalf("空 query 应匹配全部：%d", len(results))
	}
}

// **limit 截断**。
func TestSearchPromptTemplatesLimit(t *testing.T) {
	templates := makePromptSet()

	results := SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "", Limit: 2,
	})
	if len(results) != 2 {
		t.Fatalf("应截到 2：%d", len(results))
	}

	// **limit 0 → 空**
	results = SearchPromptTemplates(templates, PromptSearchRequest{
		Query: "", Limit: 0,
	})
	if len(results) != 0 {
		t.Fatalf("limit=0 应是空：%v", results)
	}
}

// **大小写不敏感**。
func TestSearchPromptTemplatesCase(t *testing.T) {
	templates := makePromptSet()

	for _, query := range []string{"CODE", "Code", "code"} {
		results := SearchPromptTemplates(templates, PromptSearchRequest{
			Query: query, Limit: 10,
		})
		if len(results) != 1 {
			t.Errorf("%q 应命中 1 条：%v", query, results)
		}
	}
}

// 无命中。
func TestSearchPromptTemplatesNoMatch(t *testing.T) {
	results := SearchPromptTemplates(makePromptSet(), PromptSearchRequest{
		Query: "zzzznothing", Limit: 10,
	})

	if len(results) != 0 {
		t.Fatalf("应是空：%v", results)
	}
}

// ---------- 统计 ----------

// **四部分**。
func TestBuildPromptLibraryStats(t *testing.T) {
	templates := makePromptSet()

	stats := BuildPromptLibraryStats(templates)

	if stats.TotalTemplates != 3 {
		t.Fatalf("总数不对：%d", stats.TotalTemplates)
	}
	// **按分类**
	if stats.ByCategory[PromptCategoryCodeGen] != 1 {
		t.Fatalf("分类计数不对：%v", stats.ByCategory)
	}
	// **按工位（skill 有两个）**
	if stats.ByWorkstation[TargetWorkstationSkill] != 2 {
		t.Fatalf("工位计数不对：%v", stats.ByWorkstation)
	}
	// **most_used 降序**
	if len(stats.MostUsed) != 3 {
		t.Fatalf("应有 3 条：%d", len(stats.MostUsed))
	}
	if stats.MostUsed[0].TemplateID != "t3" {
		t.Fatalf("首个应是 t3：%v", stats.MostUsed)
	}
}

// **只含出现过的键**。
func TestBuildPromptLibraryStatsOnlyPresentKeys(t *testing.T) {
	// 只有 code_gen
	templates := []PromptTemplate{
		makePromptTemplate("t1", "N", "d", PromptCategoryCodeGen,
			TargetWorkstationSkill, 0),
	}

	stats := BuildPromptLibraryStats(templates)

	// **没有 debug 键**
	if _, exists := stats.ByCategory[PromptCategoryDebug]; exists {
		t.Fatalf("不该有 debug：%v", stats.ByCategory)
	}
	if len(stats.ByCategory) != 1 {
		t.Fatalf("应只有 1 个键：%v", stats.ByCategory)
	}
}

// **most_used 最多 5 条**。
func TestBuildPromptLibraryStatsTopFive(t *testing.T) {
	templates := make([]PromptTemplate, 10)
	for index := range templates {
		templates[index] = makePromptTemplate(
			"t"+string(rune('a'+index)), "N", "d",
			PromptCategoryGeneral, TargetWorkstationDialogue, int64(index))
	}

	stats := BuildPromptLibraryStats(templates)

	if len(stats.MostUsed) != 5 {
		t.Fatalf("应只取 5 条：%d", len(stats.MostUsed))
	}
	// **最高的在前**
	if stats.MostUsed[0].UsageCount != 9 {
		t.Fatalf("首个应是最高的：%d", stats.MostUsed[0].UsageCount)
	}
}

// **全部未使用时仍返回 5 条**。
func TestBuildPromptLibraryStatsAllZero(t *testing.T) {
	templates := make([]PromptTemplate, 8)
	for index := range templates {
		templates[index] = makePromptTemplate(
			"t"+string(rune('a'+index)), "N", "d",
			PromptCategoryGeneral, TargetWorkstationDialogue, 0)
	}

	stats := BuildPromptLibraryStats(templates)

	// **仍是 5 条（全是 0 次）**
	if len(stats.MostUsed) != 5 {
		t.Fatalf("应返回 5 条：%d", len(stats.MostUsed))
	}
}

// 空库。
func TestBuildPromptLibraryStatsEmpty(t *testing.T) {
	stats := BuildPromptLibraryStats(nil)

	if stats.TotalTemplates != 0 {
		t.Fatalf("应是 0：%d", stats.TotalTemplates)
	}
	if len(stats.MostUsed) != 0 {
		t.Fatalf("应是空：%v", stats.MostUsed)
	}
}

// Dict 形状。
func TestPromptLibraryStatsDict(t *testing.T) {
	stats := BuildPromptLibraryStats(makePromptSet())
	dict := stats.Dict()

	if len(dict) != 4 {
		t.Fatalf("应有 4 个字段：%d", len(dict))
	}
	// **most_used 是对象数组**
	mostUsed, ok := dict["most_used"].([]any)
	if !ok || len(mostUsed) != 3 {
		t.Fatalf("most_used 不对：%v", dict["most_used"])
	}
	entry, ok := mostUsed[0].(map[string]any)
	if !ok {
		t.Fatalf("条目应是对象：%T", mostUsed[0])
	}
	// **三个字段**
	if len(entry) != 3 {
		t.Fatalf("条目应有 3 个字段：%v", entry)
	}
}

// ---------- 描述 ----------

func TestDescribePromptTemplate(t *testing.T) {
	template := makePromptTemplate("t1", "Name", "desc",
		PromptCategoryCodeGen, TargetWorkstationSkill, 5)

	desc := DescribePromptTemplate(template)

	for _, expected := range []string{"t1", "code_gen", "skill", "used 5"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribePromptSearch(t *testing.T) {
	if got := DescribePromptSearch(nil); !strings.Contains(got, "no match") {
		t.Fatalf("应说无匹配：%q", got)
	}

	got := DescribePromptSearch(makePromptSet())
	if !strings.Contains(got, "3 result") {
		t.Fatalf("应报数量：%q", got)
	}
}

// **不含模板名**。
func TestDescribePromptLibraryStats(t *testing.T) {
	stats := BuildPromptLibraryStats(makePromptSet())

	desc := DescribePromptLibraryStats(stats)

	if !strings.Contains(desc, "3 template") {
		t.Fatalf("应报数量：%q", desc)
	}
	// **不含具体模板名**
	if strings.Contains(desc, "Code Review") {
		t.Fatalf("不该含模板名：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次模板渲染的完整链。
func TestPromptLibraryEndToEnd(t *testing.T) {
	// 1. **构造模板**
	template := NewPromptTemplate("review-1", "Code Review",
		PromptCategoryCodeGen, TargetWorkstationSkill)
	template.SystemPrompt = "You are a {{language}} reviewer."
	template.UserPrompt = "Review this code:\n{{code}}"
	template.Variables = []string{"language", "code"}
	template.DefaultParams = map[string]any{"language": "Go"}
	template.Tags = []string{"review", "code"}

	// 2. **记录使用**
	RecordPromptUsage(&template, 1000.0)

	// 3. **渲染（只给 code，language 用缺省）**
	system, user, err := template.Render(map[string]any{
		"code": "func main() {}",
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if system != "You are a Go reviewer." {
		t.Fatalf("系统提示不对：%q", system)
	}
	if !strings.Contains(user, "func main()") {
		t.Fatalf("用户提示不对：%q", user)
	}

	// 4. **检索**
	results := SearchPromptTemplates([]PromptTemplate{template},
		PromptSearchRequest{Query: "code", Limit: 10})
	if len(results) != 1 {
		t.Fatalf("应命中：%v", results)
	}

	// 5. **统计**
	stats := BuildPromptLibraryStats([]PromptTemplate{template})
	if stats.TotalTemplates != 1 {
		t.Fatalf("统计不对：%d", stats.TotalTemplates)
	}
	if stats.MostUsed[0].UsageCount != 1 {
		t.Fatalf("使用次数不对：%d", stats.MostUsed[0].UsageCount)
	}
}

// **双花括号是本包的语法，不认其他三种**。
//
// 本项目有三种占位符语法：
//
//	`$name` / `${name}`   Python string.Template（skill 提示模板）
//	`{name}`              Python str.format（skill 命令模板）
//	`{{name}}`            **本模板库**
//
// 双花括号在 str.format 里是「转义的字面花括号」——所以这个库的
// 模板不能直接喂给 format。
func TestPromptPlaceholderSyntaxesDiffer(t *testing.T) {
	template := NewPromptTemplate("t", "N", PromptCategoryGeneral,
		TargetWorkstationDialogue)
	template.UserPrompt = "{{a}} / {b} / $c / ${d}"
	template.Variables = []string{"a"}

	_, user, _ := template.Render(map[string]any{
		"a": "A", "b": "B", "c": "C", "d": "D",
	})

	// **只有 {{a}} 被替换**
	const want = "A / {b} / $c / ${d}"
	if user != want {
		t.Fatalf("应只替换双花括号：%q", user)
	}
}
