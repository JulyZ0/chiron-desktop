package core

import (
	"fmt"
	"sort"
	"strings"
)

// 提示模板的分类。对应 prompt_library.py:13-21。
const (
	// PromptCategoryAnalysis 是分析类。
	PromptCategoryAnalysis = "analysis"
	// PromptCategoryCodeGen 是代码生成类。
	PromptCategoryCodeGen = "code_gen"
	// PromptCategoryDataProc 是数据处理类。
	PromptCategoryDataProc = "data_proc"
	// PromptCategorySummary 是文档摘要类。
	PromptCategorySummary = "summary"
	// PromptCategoryDebug 是调试类。
	PromptCategoryDebug = "debug"
	// PromptCategoryOptimization 是优化类。
	PromptCategoryOptimization = "optimization"
	// PromptCategoryGeneral 是通用类。
	PromptCategoryGeneral = "general"
)

// PromptCategories 是全部分类。
var PromptCategories = []string{
	PromptCategoryAnalysis, PromptCategoryCodeGen, PromptCategoryDataProc,
	PromptCategorySummary, PromptCategoryDebug, PromptCategoryOptimization,
	PromptCategoryGeneral,
}

// 提示模板的目标工位。对应 prompt_library.py:24-30。
//
// **注意这套工位与 `Workstations` 不同**：这里有 `workflow`，
// 而 `capabilities.py` 的工位有 `plugin`。两个枚举**不是同一个**
// — 名字相似但取值集不同。
const (
	// TargetWorkstationDialogue 是对话工位。
	TargetWorkstationDialogue = "dialogue"
	// TargetWorkstationAgent 是智能体工位。
	TargetWorkstationAgent = "agent"
	// TargetWorkstationWorkflow 是工作流工位。
	//
	// **只有这套枚举有它**。
	TargetWorkstationWorkflow = "workflow"
	// TargetWorkstationSkill 是技能工位。
	TargetWorkstationSkill = "skill"
	// TargetWorkstationKnowledge 是知识工位。
	TargetWorkstationKnowledge = "knowledge"
)

// TargetWorkstations 是全部目标工位。
var TargetWorkstations = []string{
	TargetWorkstationDialogue, TargetWorkstationAgent, TargetWorkstationWorkflow,
	TargetWorkstationSkill, TargetWorkstationKnowledge,
}

// IsKnownPromptCategory 判断分类是否合法。
func IsKnownPromptCategory(category string) bool {
	for _, known := range PromptCategories {
		if category == known {
			return true
		}
	}
	return false
}

// IsKnownTargetWorkstation 判断目标工位是否合法。
//
// **不要用 `IsKnownWorkstation` 代替**：两个工位集不同
// （`workflow` vs `plugin`）。
func IsKnownTargetWorkstation(workstation string) bool {
	for _, known := range TargetWorkstations {
		if workstation == known {
			return true
		}
	}
	return false
}

// PromptTemplate 是一条提示模板。
type PromptTemplate struct {
	TemplateID        string
	Name              string
	Category          string
	TargetWorkstation string
	Version           string

	SystemPrompt string
	UserPrompt   string

	Description   string
	Tags          []string
	Variables     []string
	DefaultParams map[string]any

	UsageCount int64
	LastUsedAt float64
}

// NewPromptTemplate 构造一条提示模板。
//
// **Version 缺省 `1.0.0`**，空集合初始化成空而不是 nil。
func NewPromptTemplate(templateID, name, category, workstation string) PromptTemplate {
	return PromptTemplate{
		TemplateID:        templateID,
		Name:              name,
		Category:          category,
		TargetWorkstation: workstation,
		Version:           "1.0.0",
		Tags:              []string{},
		Variables:         []string{},
		DefaultParams:     map[string]any{},
	}
}

// ---------- 渲染 ----------

// PromptRenderError 是一次渲染失败的原因。
type PromptRenderError struct {
	// Missing 是缺失的变量名（已排序）。
	Missing []string
}

// Error 实现 error。
func (e PromptRenderError) Error() string {
	return fmt.Sprintf("missing required variables: %s",
		strings.Join(e.Missing, ", "))
}

// Render 渲染一条提示模板。
//
// 对应 `PromptTemplate.render`。**三步**：
//
//  1. **合并**：`DefaultParams` 被 `params` 覆盖（同名时 params 赢）
//  2. **检查缺失**：`Variables` 里的每个名字都必须在合并结果里
//  3. **替换 `{{name}}`**，对**全部** params 的键都做
//
// 第 3 步的语法是**双花括号** `{{name}}`——这是本项目里的**第三种**
// 占位符语法：
//
//	`$name` / `${name}`   Python string.Template（skill 提示模板）
//	`{name}`               Python str.format（skill 命令模板）
//	`{{name}}`            **本模板库**
//
// 双花括号在 str.format 里是「转义的字面花括号」——所以这个库的
// 模板不能直接喂给 format。
//
// 第 3 步替换**全部** params 而不只是 `Variables`：一个不在
// `Variables` 里的参数，只要模板里有它的占位符，也会被替换。这让
// 「临时补一个变量」不必先改 `Variables`。
//
// 替换是**逐键顺序**的，所以一个参数值里含 `{{other}}` 时会被
// 后续键继续替换——与 `skill` 的提示模板同一个特征。
func (t PromptTemplate) Render(params map[string]any) (string, string, error) {
	// **1. 合并**
	merged := make(map[string]any, len(t.DefaultParams)+len(params))
	for key, value := range t.DefaultParams {
		merged[key] = value
	}
	for key, value := range params {
		merged[key] = value
	}

	// **2. 检查缺失**
	missing := make([]string, 0, len(t.Variables))
	for _, name := range t.Variables {
		if _, exists := merged[name]; !exists {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return "", "", PromptRenderError{Missing: missing}
	}

	// **3. 替换**
	systemPrompt := t.SystemPrompt
	userPrompt := t.UserPrompt

	// **按键排序替换**，让「参数值里含另一个占位符」的结果可复现
	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		placeholder := "{{" + key + "}}"
		text := promptValueText(merged[key])
		systemPrompt = strings.ReplaceAll(systemPrompt, placeholder, text)
		userPrompt = strings.ReplaceAll(userPrompt, placeholder, text)
	}
	return systemPrompt, userPrompt, nil
}

// promptValueText 把参数值转成字符串。
func promptValueText(value any) string {
	if value == nil {
		return "<nil>"
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// ---------- 检索 ----------

// PromptSearchRequest 是一次模板检索的请求。
type PromptSearchRequest struct {
	Query       string
	Category    string
	Workstation string
	Limit       int
}

// SearchPromptTemplates 检索提示模板。
//
// 对应 `search`。**三步**：
//
//  1. **两处过滤**：分类、目标工位
//  2. **子串匹配**：query 出现在 name / description / 任一 tag 里
//  3. 按 `UsageCount` 降序，截 limit
//
// 第 2 步是**整体子串**而不是分词打分——与 `capabilities` 的
// 四档打分完全不同。一个空 query（`""`）是任何字符串的子串，
// 所以**空 query 匹配全部**（在过滤之后）。
//
// 同 `UsageCount` 时保持传入顺序（源实现的 `sort` 是稳定的）。
func SearchPromptTemplates(templates []PromptTemplate,
	request PromptSearchRequest) []PromptTemplate {

	queryLower := strings.ToLower(request.Query)
	results := make([]PromptTemplate, 0, len(templates))

	for _, template := range templates {
		// **1. 过滤**
		if request.Category != "" && template.Category != request.Category {
			continue
		}
		if request.Workstation != "" &&
			template.TargetWorkstation != request.Workstation {
			continue
		}

		// **2. 子串匹配三处**
		matched := strings.Contains(strings.ToLower(template.Name), queryLower) ||
			strings.Contains(strings.ToLower(template.Description), queryLower)
		if !matched {
			for _, tag := range template.Tags {
				if strings.Contains(strings.ToLower(tag), queryLower) {
					matched = true
					break
				}
			}
		}
		if matched {
			results = append(results, template)
		}
	}

	// **3. 按使用次数降序（稳定）**
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].UsageCount > results[j].UsageCount
	})

	limit := request.Limit
	if limit <= 0 {
		return []PromptTemplate{}
	}
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}

// ---------- 统计 ----------

// PromptLibraryStats 是模板库的统计。
type PromptLibraryStats struct {
	TotalTemplates int
	ByCategory     map[string]int
	ByWorkstation  map[string]int
	// MostUsed 是使用次数最多的模板（最多 5 条）。
	MostUsed []PromptTemplate
}

// BuildPromptLibraryStats 生成模板库统计。
//
// 对应 `get_stats`。**四部分**：
//
//	total_templates  模板总数
//	by_category      按分类计数
//	by_workstation   按工位计数
//	most_used        **按使用次数降序的前 5 条**
//
// `by_category` / `by_workstation` 只包含**实际出现过**的键——
// 一个没有 `debug` 类模板的库不会得到 `"debug": 0`。那让调用方
// 可以只判键存在。
//
// `most_used` 是全量的前 5 条，不是「次数 > 0 的前 5 条」——
// 一个所有模板都未被使用过的库仍会返回 5 条（全是 0 次）。
func BuildPromptLibraryStats(templates []PromptTemplate) PromptLibraryStats {
	stats := PromptLibraryStats{
		TotalTemplates: len(templates),
		ByCategory:     make(map[string]int, len(PromptCategories)),
		ByWorkstation:  make(map[string]int, len(TargetWorkstations)),
	}

	for _, template := range templates {
		stats.ByCategory[template.Category]++
		stats.ByWorkstation[template.TargetWorkstation]++
	}

	sorted := make([]PromptTemplate, len(templates))
	copy(sorted, templates)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].UsageCount > sorted[j].UsageCount
	})
	if len(sorted) > 5 {
		sorted = sorted[:5]
	}
	stats.MostUsed = sorted

	return stats
}

// Dict 转成对外字典。
func (s PromptLibraryStats) Dict() map[string]any {
	byCategory := make(map[string]any, len(s.ByCategory))
	for key, value := range s.ByCategory {
		byCategory[key] = value
	}
	byWorkstation := make(map[string]any, len(s.ByWorkstation))
	for key, value := range s.ByWorkstation {
		byWorkstation[key] = value
	}
	mostUsed := make([]any, 0, len(s.MostUsed))
	for _, template := range s.MostUsed {
		mostUsed = append(mostUsed, map[string]any{
			"template_id": template.TemplateID,
			"name":        template.Name,
			"usage_count": template.UsageCount,
		})
	}
	return map[string]any{
		"total_templates": s.TotalTemplates,
		"by_category":     byCategory,
		"by_workstation":  byWorkstation,
		"most_used":       mostUsed,
	}
}

// ---------- 使用计数 ----------

// RecordPromptUsage 记录一次使用。
//
// 对应 `render_prompt` 里的：
//
//	`template.usage_count += 1; template.last_used_at = time.time()`
//
// **在渲染之前**递增——即使渲染失败（缺变量），这次尝试也算一次
// 使用。源实现如此（它先递增再调 render）。
func RecordPromptUsage(template *PromptTemplate, now float64) {
	if template == nil {
		return
	}
	template.UsageCount++
	template.LastUsedAt = now
}

// ---------- 描述 ----------

// DescribePromptTemplate 返回模板的一行描述。
func DescribePromptTemplate(template PromptTemplate) string {
	return fmt.Sprintf("prompt template: %s (%s/%s) v%s, %d variable(s), used %d",
		template.TemplateID, template.Category, template.TargetWorkstation,
		template.Version, len(template.Variables), template.UsageCount)
}

// DescribePromptSearch 返回检索结果的一行描述。
func DescribePromptSearch(results []PromptTemplate) string {
	if len(results) == 0 {
		return "prompt search: no match"
	}
	ids := make([]string, 0, 3)
	for index, template := range results {
		if index >= 3 {
			break
		}
		ids = append(ids, template.TemplateID)
	}
	return fmt.Sprintf("prompt search: %d result(s) (top: %s)",
		len(results), strings.Join(ids, ", "))
}

// DescribePromptLibraryStats 返回统计的一行描述。
//
// **不含模板名**：只报数量与分布。
func DescribePromptLibraryStats(stats PromptLibraryStats) string {
	return fmt.Sprintf("prompt library: %d template(s) across %d categor(ies)",
		stats.TotalTemplates, len(stats.ByCategory))
}
