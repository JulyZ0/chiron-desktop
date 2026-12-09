package tools

import (
	"strings"
	"testing"
)

func TestToolSearchConstants(t *testing.T) {
	if ToolSearchName != "tool_search" {
		t.Fatalf("工具名不对：%q", ToolSearchName)
	}
	if ToolSearchDefaultLimit != 8 {
		t.Fatalf("默认限制应为 8，实际 %d", ToolSearchDefaultLimit)
	}
	if ToolSearchMaxLimit != 20 {
		t.Fatalf("上限应为 20，实际 %d", ToolSearchMaxLimit)
	}
	if ToolSearchDescPreviewChars != 160 {
		t.Fatalf("预览长度应为 160，实际 %d", ToolSearchDescPreviewChars)
	}

	// 三个评分权重
	if ScoreExactName != 10 || ScoreNameContains != 4 || ScoreDescContains != 1 {
		t.Fatalf("权重不对：%d %d %d", ScoreExactName, ScoreNameContains, ScoreDescContains)
	}
}

// 36 条中文别名。
func TestToolSearchAliases(t *testing.T) {
	if len(ToolSearchAliases) != 36 {
		t.Fatalf("应有 36 条别名，实际 %d", len(ToolSearchAliases))
	}

	// 抽查关键映射
	checks := map[string]string{
		"浏览器": "browser",
		"截图":  "screenshot",
		"搜索":  "web_search",
		"生成图": "image_generate",
		"工作流": "workflow",
		"子代理": "subagent",
		"知识库": "kb",
		"记忆":  "memory_search",
	}
	for alias, want := range checks {
		if got, ok := ToolSearchAliases[alias]; !ok || got != want {
			t.Errorf("%q 应映射到 %q，实际 %q", alias, want, got)
		}
	}
}

// ---------- 检索词扩展 ----------

func TestExpandSearchTerms(t *testing.T) {
	// 英文切分
	terms := ExpandSearchTerms("take a screenshot")
	if len(terms) != 3 {
		t.Fatalf("应切出 3 个：%v", terms)
	}

	// 中文标点切分
	terms = ExpandSearchTerms("浏览器，截图。语音")
	for _, want := range []string{"浏览器", "截图", "语音"} {
		if !containsStr(terms, want) {
			t.Errorf("应含 %q：%v", want, terms)
		}
	}

	// 空
	if terms := ExpandSearchTerms(""); len(terms) != 0 {
		t.Fatalf("空应返回空：%v", terms)
	}
	if terms := ExpandSearchTerms("   "); len(terms) != 0 {
		t.Fatalf("空白应返回空：%v", terms)
	}
}

// **别名扫描是中文支持的核心**。
func TestExpandSearchTermsAliases(t *testing.T) {
	// 「截图页面」切分后是一个词，别名扫描把它扩展到 screenshot
	terms := ExpandSearchTerms("截图页面")

	if !containsStr(terms, "screenshot") {
		t.Fatalf("应扩展到 screenshot：%v", terms)
	}
	// 原词也保留
	if !containsStr(terms, "截图页面") {
		t.Fatalf("原词应保留：%v", terms)
	}
}

// 多个别名同时命中。
func TestExpandSearchTermsMultipleAliases(t *testing.T) {
	terms := ExpandSearchTerms("浏览器和知识库")

	if !containsStr(terms, "browser") {
		t.Fatalf("应含 browser：%v", terms)
	}
	if !containsStr(terms, "kb") {
		t.Fatalf("应含 kb：%v", terms)
	}
}

// 已有工具名时不重复添加。
func TestExpandSearchTermsNoDuplicates(t *testing.T) {
	// 查询里已经包含 "browser" 与「浏览器」
	terms := ExpandSearchTerms("browser 浏览器")

	count := 0
	for _, term := range terms {
		if term == "browser" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("browser 应只出现一次：%v", terms)
	}
}

// ---------- 评分 ----------

// **没有检索词时返回 1**（空查询 = 列出全部）。
func TestScoreToolMatchNoTerms(t *testing.T) {
	if got := ScoreToolMatch(nil, "any_tool", "any desc"); got != 1 {
		t.Fatalf("空检索词应返回 1，实际 %d", got)
	}
}

func TestScoreToolMatchExact(t *testing.T) {
	// 名字完全匹配 +10
	if got := ScoreToolMatch([]string{"screenshot"}, "screenshot", "desc"); got != ScoreExactName {
		t.Fatalf("完全匹配应得 %d，实际 %d", ScoreExactName, got)
	}
}

func TestScoreToolMatchNameContains(t *testing.T) {
	// 名字包含 +4
	if got := ScoreToolMatch([]string{"web"}, "web_fetch", "desc"); got != ScoreNameContains {
		t.Fatalf("名字包含应得 %d，实际 %d", ScoreNameContains, got)
	}
}

func TestScoreToolMatchDescContains(t *testing.T) {
	// 描述包含 +1
	if got := ScoreToolMatch([]string{"screenshot"}, "browser", "take a screenshot"); got != ScoreDescContains {
		t.Fatalf("描述包含应得 %d，实际 %d", ScoreDescContains, got)
	}
}

// 多个检索词累加。
func TestScoreToolMatchAccumulates(t *testing.T) {
	// "web" 命中名字（+4），"search" 也命中名字（+4）
	got := ScoreToolMatch([]string{"web", "search"}, "web_search", "")
	if got != 8 {
		t.Fatalf("应累加得 8，实际 %d", got)
	}
}

// 大小写不敏感。
func TestScoreToolMatchCaseInsensitive(t *testing.T) {
	got := ScoreToolMatch([]string{"SCREENSHOT"}, "screenshot", "")
	if got != ScoreExactName {
		t.Fatalf("应大小写不敏感：%d", got)
	}
}

// 完全匹配优先于包含。
func TestScoreToolMatchPriority(t *testing.T) {
	// 同一个词同时能完全匹配与包含时，只算完全匹配
	got := ScoreToolMatch([]string{"read"}, "read", "read a file")
	if got != ScoreExactName {
		t.Fatalf("应只算完全匹配：%d", got)
	}
}

// 空白检索词被跳过。
func TestScoreToolMatchSkipsEmptyTerms(t *testing.T) {
	if got := ScoreToolMatch([]string{"", "  "}, "any", "desc"); got != 0 {
		t.Fatalf("空词应跳过得 0，实际 %d", got)
	}
}

// ---------- 搜索 ----------

func makeVisibleTools() []SearchableTool {
	return []SearchableTool{
		{Name: "screenshot", Description: "Take a screenshot of the current page"},
		{Name: "browser", Description: "Control a browser and take screenshots"},
		{Name: "web_fetch", Description: "Fetch a URL and return its text"},
		{Name: "read_file", Description: "Read a file from disk"},
		{Name: ToolSearchName, Description: "Search for tools"},
	}
}

func TestSearchTools(t *testing.T) {
	result := SearchTools("screenshot", 8, makeVisibleTools(), nil)

	if len(result.Activated) == 0 {
		t.Fatal("应有命中")
	}
	// screenshot 应排第一（完全匹配 +10）
	if result.Activated[0] != "screenshot" {
		t.Fatalf("排第一的应是 screenshot：%v", result.Activated)
	}
	if result.TotalAvailable != 5 {
		t.Fatalf("总数不对：%d", result.TotalAvailable)
	}
}

// **排除自己**。
func TestSearchToolsExcludesSelf(t *testing.T) {
	result := SearchTools("tool", 20, makeVisibleTools(), nil)

	for _, name := range result.Activated {
		if name == ToolSearchName {
			t.Fatal("不该包含自己")
		}
	}
}

// 空查询列出全部（排除自己）。
func TestSearchToolsEmptyQuery(t *testing.T) {
	result := SearchTools("", 20, makeVisibleTools(), nil)

	// 5 个工具减掉自己 = 4
	if len(result.Activated) != 4 {
		t.Fatalf("应激活 4 个：%v", result.Activated)
	}
}

// **分数相同时按名字排**：保证同样的查询得到同样的顺序。
func TestSearchToolsDeterministicOrder(t *testing.T) {
	tools := []SearchableTool{
		{Name: "zebra_tool", Description: "shared keyword"},
		{Name: "alpha_tool", Description: "shared keyword"},
		{Name: "middle_tool", Description: "shared keyword"},
	}

	first := SearchTools("shared", 10, tools, nil).Activated
	second := SearchTools("shared", 10, tools, nil).Activated

	if strings.Join(first, ",") != strings.Join(second, ",") {
		t.Fatalf("顺序应确定：%v vs %v", first, second)
	}
	// 同分应按名字升序
	for i := 1; i < len(first); i++ {
		if first[i-1] > first[i] {
			t.Fatalf("应按名字升序：%v", first)
		}
	}
}

// 分数降序优先于名字。
func TestSearchToolsScoreOrder(t *testing.T) {
	tools := []SearchableTool{
		{Name: "aaa", Description: "mentions screenshot"},
		{Name: "screenshot", Description: "the real one"},
	}

	result := SearchTools("screenshot", 10, tools, nil)

	// screenshot 完全匹配（+10），aaa 只描述匹配（+1）
	if result.Activated[0] != "screenshot" {
		t.Fatalf("高分应在前：%v", result.Activated)
	}
}

func TestSearchToolsLimit(t *testing.T) {
	tools := make([]SearchableTool, 30)
	for i := range tools {
		tools[i] = SearchableTool{Name: "tool_" + string(rune('a'+i%26)), Description: "x"}
	}

	// 默认 8
	result := SearchTools("", 0, tools, nil)
	if len(result.Activated) != ToolSearchDefaultLimit {
		t.Fatalf("应用默认 8：%d", len(result.Activated))
	}

	// 上限 20
	result = SearchTools("", 100, tools, nil)
	if len(result.Activated) != ToolSearchMaxLimit {
		t.Fatalf("应夹到 20：%d", len(result.Activated))
	}

	// 自定义
	result = SearchTools("", 3, tools, nil)
	if len(result.Activated) != 3 {
		t.Fatalf("应是 3：%d", len(result.Activated))
	}
}

// 描述超长要截断。
func TestSearchToolsDescTruncated(t *testing.T) {
	long := strings.Repeat("x", 500)
	tools := []SearchableTool{{Name: "tool", Description: long}}

	result := SearchTools("tool", 8, tools, nil)

	if len(result.Matches) != 1 {
		t.Fatalf("应有 1 个命中：%v", result.Matches)
	}
	if len([]rune(result.Matches[0].Description)) != ToolSearchDescPreviewChars {
		t.Fatalf("应截到 %d，实际 %d",
			ToolSearchDescPreviewChars, len([]rune(result.Matches[0].Description)))
	}
}

// already_active 要排序。
func TestSearchToolsAlreadyActive(t *testing.T) {
	result := SearchTools("", 8, makeVisibleTools(), []string{"zebra", "alpha", "middle"})

	already := result.AlreadyActive
	for i := 1; i < len(already); i++ {
		if already[i-1] > already[i] {
			t.Fatalf("应排序：%v", already)
		}
	}
}

// ---------- 两种提示 ----------

// **没有命中时给关键词示例**。
func TestToolSearchNoMatchNote(t *testing.T) {
	if !strings.Contains(ToolSearchNoMatchNote, "没有匹配") {
		t.Fatalf("应说明没有匹配：%q", ToolSearchNoMatchNote)
	}
	// 应给出示例
	for _, example := range []string{"浏览器", "图像", "语音", "工作流", "知识库", "记忆"} {
		if !strings.Contains(ToolSearchNoMatchNote, example) {
			t.Errorf("示例应含 %q", example)
		}
	}
}

// **有命中时强调本轮不能调用**：function-calling 只允许本轮已声明的工具。
func TestToolSearchActivatedNote(t *testing.T) {
	note := ToolSearchActivatedNote

	if !strings.Contains(note, "下一轮") {
		t.Fatalf("应说明下一轮：%q", note)
	}
	if !strings.Contains(note, "本轮不要直接调用") {
		t.Fatalf("应说明本轮不能调用：%q", note)
	}
	if !strings.Contains(note, "function-calling") {
		t.Fatalf("应说明原因：%q", note)
	}
}

// 两种提示的切换。
func TestSearchToolsNoteSelection(t *testing.T) {
	// 有命中
	result := SearchTools("screenshot", 8, makeVisibleTools(), nil)
	if result.Note != ToolSearchActivatedNote {
		t.Fatalf("有命中应用激活提示：%q", result.Note)
	}

	// 无命中
	result = SearchTools("完全不存在的工具名zzz", 8, makeVisibleTools(), nil)
	if result.Note != ToolSearchNoMatchNote {
		t.Fatalf("无命中应用未匹配提示：%q", result.Note)
	}
}

// ---------- 字典与描述 ----------

func TestToolSearchResultDict(t *testing.T) {
	result := ToolSearchResult{
		Activated:      []string{"a"},
		Matches:        []ToolSearchHit{{Name: "a", Description: "d"}},
		AlreadyActive:  []string{"b"},
		TotalAvailable: 10,
		Note:           "note",
	}

	dict := result.Dict()
	if dict["total_available"] != 10 {
		t.Fatalf("总数不对：%v", dict)
	}

	matches := dict["matches"].([]map[string]any)
	if len(matches) != 1 || matches[0]["name"] != "a" {
		t.Fatalf("matches 不对：%v", matches)
	}

	// nil 切片应变空数组
	emptyResult := ToolSearchResult{}
	emptyDict := emptyResult.Dict()
	if emptyDict["activated"] == nil {
		t.Fatal("activated 不该是 nil")
	}
	if emptyDict["already_active"] == nil {
		t.Fatal("already_active 不该是 nil")
	}
}

func TestDescribeToolSearch(t *testing.T) {
	result := ToolSearchResult{
		Activated:      []string{"a", "b"},
		TotalAvailable: 10,
	}

	desc := DescribeToolSearch(result)
	if !strings.Contains(desc, "2") || !strings.Contains(desc, "10") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// ---------- 端到端 ----------

// 中文查询的完整链路。
func TestToolSearchEndToEnd(t *testing.T) {
	tools := []SearchableTool{
		{Name: "screenshot", Description: "Take a screenshot"},
		{Name: "browser", Description: "Control a browser"},
		{Name: "web_search", Description: "Search the web"},
		{Name: "kb_search", Description: "Search the knowledge base"},
		{Name: "memory_search", Description: "Search memory"},
	}

	// 用户输入中文
	result := SearchTools("截图", 8, tools, nil)

	// 应扩展到 screenshot
	if !containsStr(result.Activated, "screenshot") {
		t.Fatalf("应命中 screenshot：%v", result.Activated)
	}

	// 应有激活提示
	if result.Note != ToolSearchActivatedNote {
		t.Fatalf("应用激活提示：%q", result.Note)
	}

	// 再搜一次时应能看到已激活的
	second := SearchTools("知识库", 8, tools, result.Activated)
	if !containsStr(second.Activated, "kb_search") {
		t.Fatalf("应命中 kb_search：%v", second.Activated)
	}
	if len(second.AlreadyActive) == 0 {
		t.Fatal("应记录已激活的")
	}
}
