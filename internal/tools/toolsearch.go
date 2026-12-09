package tools

import (
	"fmt"
	"sort"
	"strings"
)

// ToolSearchName 是搜索工具自己的名字。
const ToolSearchName = "tool_search"

// 搜索的数量限制。对应 tool_search 里的 `max(1, min(..., 20))`。
const (
	// ToolSearchDefaultLimit 是默认返回数。
	ToolSearchDefaultLimit = 8
	// ToolSearchMaxLimit 是返回数上限。
	//
	// 20：再多的话激活列表会挤爆下一轮的上下文。
	ToolSearchMaxLimit = 20
	// ToolSearchDescPreviewChars 是命中项描述的预览长度。
	ToolSearchDescPreviewChars = 160
)

// 评分权重。对应 _score 里的三个常数。
const (
	// ScoreExactName 是名字完全匹配的得分。
	ScoreExactName = 10
	// ScoreNameContains 是名字包含关键词的得分。
	ScoreNameContains = 4
	// ScoreDescContains 是描述包含关键词的得分。
	ScoreDescContains = 1
)

// ToolSearchAliases 是中文关键词到工具名的别名表。
//
// **这张表是中文用户的可用性关键**：他们不会输入 "screenshot"，
// 而是输入「截图」。源文件的中文标签被编码破坏过，这里按语义恢复。
var ToolSearchAliases = map[string]string{
	"浏览器":    "browser",
	"打开网站":   "browser",
	"截图":     "screenshot",
	"网页":     "web_fetch",
	"抓取":     "web_fetch",
	"联网":     "web_search",
	"上网":     "web_search",
	"搜索":     "web_search",
	"查资料":    "web_search",
	"图像":     "image",
	"画图":     "image",
	"生成图":    "image_generate",
	"看图":     "vision",
	"识图":     "vision",
	"语音":     "speech",
	"听写":     "speech_to_text",
	"转写":     "speech_to_text",
	"朗读":     "text_to_speech",
	"配音":     "text_to_speech",
	"工作流":    "workflow",
	"编排":     "workflow",
	"流程图":    "graph",
	"子agent": "subagent",
	"子代理":    "subagent",
	"委派":     "subagent",
	"后台":     "run_in_background",
	"定时":     "job",
	"任务状态":   "job_output",
	"知识库":    "kb",
	"检索":     "rag_query",
	"文档":     "file_analyzer",
	"分析文件":   "file_analyzer",
	"需求":     "prd_generate",
	"技术方案":   "tech_design",
	"拆解":     "task_decompose",
	"记忆":     "memory_search",
}

// ExpandSearchTerms 把查询串拆成检索词。
//
// 对应 _expand_terms。**两段**：
//
//  1. 按空白与标点切分（中英文标点都算）
//  2. 扫描别名表：查询里出现的中文关键词额外追加对应的工具名
//
// 第 2 段是中文支持的核心：「截图页面」切出来是一个词，
// 别名扫描把它扩展到 `screenshot`。
func ExpandSearchTerms(query string) []string {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil
	}

	// 切分：空白与常见中英文标点
	terms := strings.FieldsFunc(trimmed, func(char rune) bool {
		switch char {
		case ' ', '\t', '\n', '\r', ',', '，', '。', '|', ':', '：', '、', '；', ';':
			return true
		}
		return false
	})

	expanded := make([]string, 0, len(terms)+len(ToolSearchAliases))
	expanded = append(expanded, terms...)

	lowered := strings.ToLower(trimmed)
	for alias, tool := range ToolSearchAliases {
		if !strings.Contains(lowered, alias) && !strings.Contains(trimmed, alias) {
			continue
		}
		if !containsStr(expanded, tool) {
			expanded = append(expanded, tool)
		}
	}

	return expanded
}

// containsStr 判断切片是否含该值。
func containsStr(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// ScoreToolMatch 计算一个工具与检索词的匹配分。
//
// 对应 _score。**没有检索词时返回 1**（而不是 0）：
// 空查询的语义是「列出全部」，每个工具都该出现。
func ScoreToolMatch(terms []string, name, description string) int {
	if len(terms) == 0 {
		return 1
	}

	lowerName := strings.ToLower(name)
	lowerDesc := strings.ToLower(description)
	score := 0

	for _, raw := range terms {
		term := strings.ToLower(strings.TrimSpace(raw))
		if term == "" {
			continue
		}
		switch {
		case term == lowerName:
			score += ScoreExactName
		case strings.Contains(lowerName, term):
			score += ScoreNameContains
		case strings.Contains(lowerDesc, term):
			score += ScoreDescContains
		}
	}
	return score
}

// SearchableTool 是一个可搜索的工具。
//
// 对应 registry.to_openai_tools() 里的 `{"function": {"name", "description"}}`。
type SearchableTool struct {
	Name        string
	Description string
}

// ToolSearchHit 是一个命中项。
type ToolSearchHit struct {
	Name        string
	Description string
}

// ToolSearchResult 是搜索结果。
type ToolSearchResult struct {
	Activated      []string
	Matches        []ToolSearchHit
	AlreadyActive  []string
	TotalAvailable int
	Note           string
}

// Dict 转成对外字典。
func (r ToolSearchResult) Dict() map[string]any {
	activated := r.Activated
	if activated == nil {
		activated = []string{}
	}
	already := r.AlreadyActive
	if already == nil {
		already = []string{}
	}
	matches := make([]map[string]any, 0, len(r.Matches))
	for _, hit := range r.Matches {
		matches = append(matches, map[string]any{
			"name":        hit.Name,
			"description": hit.Description,
		})
	}
	return map[string]any{
		"activated":       activated,
		"matches":         matches,
		"already_active":  already,
		"total_available": r.TotalAvailable,
		"note":            r.Note,
	}
}

// 两种提示文案。对应 tool_search 里的 note。
const (
	// ToolSearchNoMatchNote 是没有命中时的提示。
	//
	// **给出可用的关键词示例**：只说「没找到」会让人反复试同样的词。
	ToolSearchNoMatchNote = "没有匹配的工具。可以只写关键词再试一次，" +
		"例如：浏览器 / 图像 / 语音 / 工作流 / 子agent / 知识库 / 记忆。"

	// ToolSearchActivatedNote 是有命中时的提示。
	//
	// **关键约束**：OpenAI function-calling 只允许调用**本轮已声明**的工具，
	// 所以刚激活的工具本轮调不了。不写清楚的话模型会立刻调用然后失败。
	ToolSearchActivatedNote = "以下工具已加入本会话的激活列表，**从下一轮开始可调用**。" +
		"OpenAI function-calling 只允许调用本轮已声明的工具，" +
		"所以**本轮不要直接调用它们** —— 请先把发现告知用户，下一轮再发起调用。"
)

// SearchTools 搜索并激活工具。
//
// 对应 tool_search。四处逻辑：
//
//  1. limit 夹到 1..20（默认 8）
//  2. **排除自己**（搜索工具不该出现在结果里）
//  3. 只保留 score > 0 的
//  4. 按 (-score, name) 排序后截取
//
// 排序的次序很关键：**分数相同时按名字排**，保证同样的查询
// 得到同样的顺序。不加这个次级排序，同分项的次序会随机。
func SearchTools(query string, limit int, visible []SearchableTool, alreadyActive []string) ToolSearchResult {
	if limit <= 0 {
		limit = ToolSearchDefaultLimit
	}
	if limit > ToolSearchMaxLimit {
		limit = ToolSearchMaxLimit
	}

	terms := ExpandSearchTerms(query)

	type scoredEntry struct {
		score       int
		name        string
		description string
	}
	scored := make([]scoredEntry, 0, len(visible))

	for _, tool := range visible {
		if tool.Name == "" || tool.Name == ToolSearchName {
			continue
		}
		score := ScoreToolMatch(terms, tool.Name, tool.Description)
		if score > 0 {
			scored = append(scored, scoredEntry{
				score:       score,
				name:        tool.Name,
				description: tool.Description,
			})
		}
	}

	// 按分数降序，同分按名字升序
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].name < scored[j].name
	})

	if len(scored) > limit {
		scored = scored[:limit]
	}

	activated := make([]string, 0, len(scored))
	matches := make([]ToolSearchHit, 0, len(scored))
	for _, entry := range scored {
		activated = append(activated, entry.name)
		description := entry.description
		runes := []rune(description)
		if len(runes) > ToolSearchDescPreviewChars {
			description = string(runes[:ToolSearchDescPreviewChars])
		}
		matches = append(matches, ToolSearchHit{Name: entry.name, Description: description})
	}

	note := ToolSearchNoMatchNote
	if len(activated) > 0 {
		note = ToolSearchActivatedNote
	}

	// already_active 排序后返回，保证确定性
	sortedAlready := make([]string, len(alreadyActive))
	copy(sortedAlready, alreadyActive)
	sort.Strings(sortedAlready)

	return ToolSearchResult{
		Activated:      activated,
		Matches:        matches,
		AlreadyActive:  sortedAlready,
		TotalAvailable: len(visible),
		Note:           note,
	}
}

// DescribeToolSearch 返回搜索结果的一行描述。
func DescribeToolSearch(result ToolSearchResult) string {
	return fmt.Sprintf("tool_search: activated %d of %d available",
		len(result.Activated), result.TotalAvailable)
}
