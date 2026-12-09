package agent

import (
	"strings"
	"testing"
)

// ---------- 工具集变更 ----------

func TestToolChangeMaxListed(t *testing.T) {
	if ToolChangeMaxListed != 12 {
		t.Fatalf("上限应为 12，实际 %d", ToolChangeMaxListed)
	}
}

// **无变更返回空串**。
func TestRenderToolChangeNoticeNoChange(t *testing.T) {
	// 完全相同
	notice := RenderToolChangeNotice([]string{"a", "b"}, []string{"a", "b"})
	if notice != "" {
		t.Fatalf("应返回空：%q", notice)
	}

	// 顺序不同但集合相同
	notice = RenderToolChangeNotice([]string{"a", "b"}, []string{"b", "a"})
	if notice != "" {
		t.Fatalf("顺序不该算变更：%q", notice)
	}

	// 都空
	if notice := RenderToolChangeNotice(nil, nil); notice != "" {
		t.Fatalf("空对空应返回空：%q", notice)
	}
}

// 新增与移除都要列出。
func TestRenderToolChangeNoticeChanges(t *testing.T) {
	notice := RenderToolChangeNotice(
		[]string{"old_tool", "kept"},
		[]string{"kept", "new_tool"},
	)

	if notice == "" {
		t.Fatal("应有提示")
	}
	if !strings.Contains(notice, "Tool set changed") {
		t.Fatalf("应含标题：%q", notice)
	}
	if !strings.Contains(notice, "**Now available:**") {
		t.Fatalf("应列出新增：%q", notice)
	}
	if !strings.Contains(notice, "`new_tool`") {
		t.Fatalf("应含新工具名：%q", notice)
	}
	if !strings.Contains(notice, "**No longer available:**") {
		t.Fatalf("应列出移除：%q", notice)
	}
	if !strings.Contains(notice, "`old_tool`") {
		t.Fatalf("应含移除工具名：%q", notice)
	}
	// **不该把未变更的算进去**
	if strings.Contains(notice, "**Now available:** `kept`") {
		t.Fatalf("kept 不该出现：%q", notice)
	}
}

// **提示「以本次列表为准」比列举差异更重要**。
func TestRenderToolChangeNoticeTruthNote(t *testing.T) {
	notice := RenderToolChangeNotice(nil, []string{"a"})

	if !strings.Contains(notice, "The tool list in this request is the truth") {
		t.Fatalf("应声明以本次为准：%q", notice)
	}
	if !strings.Contains(notice, "do not call a tool from memory") {
		t.Fatalf("应禁止凭记忆调用：%q", notice)
	}
	if !strings.Contains(notice, "tool_search") {
		t.Fatalf("应指路 tool_search：%q", notice)
	}
}

// **超过 12 个时概括剩余数量**。
func TestRenderToolChangeNoticeTruncates(t *testing.T) {
	names := make([]string, 20)
	for i := range names {
		names[i] = "tool" + string(rune('a'+i))
	}

	notice := RenderToolChangeNotice(nil, names)

	if !strings.Contains(notice, "(+8 more)") {
		t.Fatalf("应概括剩余 8 个：%q", notice)
	}

	// 恰好 12 个不该概括
	exact := make([]string, ToolChangeMaxListed)
	for i := range exact {
		exact[i] = "t" + string(rune('a'+i))
	}
	notice = RenderToolChangeNotice(nil, exact)
	if strings.Contains(notice, "more)") {
		t.Fatalf("恰好上限不该概括：%q", notice)
	}
}

// 只增或只删时只出一个条目。
func TestRenderToolChangeNoticePartial(t *testing.T) {
	// 只增
	notice := RenderToolChangeNotice(nil, []string{"a"})
	if !strings.Contains(notice, "Now available") {
		t.Fatalf("应有新增：%q", notice)
	}
	if strings.Contains(notice, "No longer available") {
		t.Fatalf("不该有移除：%q", notice)
	}

	// 只删
	notice = RenderToolChangeNotice([]string{"a"}, nil)
	if !strings.Contains(notice, "No longer available") {
		t.Fatalf("应有移除：%q", notice)
	}
	if strings.Contains(notice, "Now available") {
		t.Fatalf("不该有新增：%q", notice)
	}
}

// 应报告当前工具数量。
func TestRenderToolChangeNoticeCount(t *testing.T) {
	notice := RenderToolChangeNotice(nil, []string{"a", "b", "c"})

	if !strings.Contains(notice, "now 3 tool(s)") {
		t.Fatalf("应含数量：%q", notice)
	}
}

// 空白名字要过滤。
func TestRenderToolChangeNoticeBlankNames(t *testing.T) {
	// 空白与空串都不算工具
	notice := RenderToolChangeNotice([]string{"", "  "}, []string{"a", ""})

	// 只应报「新增 a」
	if !strings.Contains(notice, "**Now available:** `a`") {
		t.Fatalf("应只列 a：%q", notice)
	}
	if strings.Count(notice, "``") > 0 {
		t.Fatalf("不该有空的工具名：%q", notice)
	}
}

// ---------- 目标续跑上下文 ----------

// **四种输入形态**。
func TestRenderGoalContext(t *testing.T) {
	// nil → 空
	if got := RenderGoalContext(nil); got != "" {
		t.Fatalf("nil 应是空：%q", got)
	}

	// false → 空
	if got := RenderGoalContext(false); got != "" {
		t.Fatalf("false 应是空：%q", got)
	}

	// **空对象 → 空**
	if got := RenderGoalContext(map[string]any{}); got != "" {
		t.Fatalf("空对象应是空：%q", got)
	}

	// 非 bool 非对象 → 空
	if got := RenderGoalContext("string"); got != "" {
		t.Fatalf("字符串应是空：%q", got)
	}
	if got := RenderGoalContext(42); got != "" {
		t.Fatalf("数字应是空：%q", got)
	}

	// true → 固定三段
	got := RenderGoalContext(true)
	if !strings.Contains(got, GoalContextHeader) {
		t.Fatalf("应含标题：%q", got)
	}
	if !strings.Contains(got, GoalContextIntro) {
		t.Fatalf("应含第一段：%q", got)
	}
	if !strings.Contains(got, GoalContextClosing) {
		t.Fatalf("应含收尾：%q", got)
	}
}

// **先纠正身份**。
func TestGoalContextIntro(t *testing.T) {
	got := RenderGoalContext(true)

	if !strings.Contains(got, "不是用户的新提问") {
		t.Fatalf("应纠正身份：%q", got)
	}
	if !strings.Contains(got, "不需要重新确认需求") {
		t.Fatalf("应说明不必重新确认：%q", got)
	}
}

// 三个可选段落。
func TestRenderGoalContextMeta(t *testing.T) {
	got := RenderGoalContext(map[string]any{
		"round":       3,
		"budget_axis": "tokens",
		"pending":     2,
	})

	if !strings.Contains(got, "第 3 个续跑段") {
		t.Fatalf("应含轮次：%q", got)
	}
	if !strings.Contains(got, "`tokens`") {
		t.Fatalf("应含额度轴：%q", got)
	}
	if !strings.Contains(got, "还有 2 项") {
		t.Fatalf("应含未完成数：%q", got)
	}
}

// 额度说明的三件事。
func TestGoalContextBudgetNote(t *testing.T) {
	got := RenderGoalContext(map[string]any{"budget_axis": "tokens"})

	// 1. 中止不是失败
	if !strings.Contains(got, "那不是失败") {
		t.Fatalf("应说明不是失败：%q", got)
	}
	// 2. 新一段也有上限
	if !strings.Contains(got, "同样有额度上限") {
		t.Fatalf("应说明仍有上限：%q", got)
	}
	// 3. 不要重做、不要重读仓库
	if !strings.Contains(got, "不要重做已完成的部分") {
		t.Fatalf("应禁止重做：%q", got)
	}
	if !strings.Contains(got, "重读整个仓库") {
		t.Fatalf("应禁止重读仓库：%q", got)
	}
}

// 收尾段的三件事。
func TestGoalContextClosing(t *testing.T) {
	got := RenderGoalContext(true)

	if !strings.Contains(got, "如实说明做到哪一步") {
		t.Fatalf("应要求如实说明：%q", got)
	}
	if !strings.Contains(got, "不需要为中止道歉") {
		t.Fatalf("应说明不必道歉：%q", got)
	}
	if !strings.Contains(got, "不要假装任务已经完成") {
		t.Fatalf("应禁止假装完成：%q", got)
	}
}

// 可选段落缺值时省略。
func TestRenderGoalContextOmitsMissing(t *testing.T) {
	got := RenderGoalContext(map[string]any{"round": 1})

	// 无额度轴
	if strings.Contains(got, "额度用完") {
		t.Fatalf("不该有额度说明：%q", got)
	}
	// 无未完成项
	if strings.Contains(got, "还有") {
		t.Fatalf("不该有未完成说明：%q", got)
	}
	// 但有轮次
	if !strings.Contains(got, "第 1 个续跑段") {
		t.Fatalf("应有轮次：%q", got)
	}
}

// **asGoalInt 排除 bool，非整数浮点返回 0**。
func TestAsGoalInt(t *testing.T) {
	// **bool 是 int 的子类陷阱**
	if got := asGoalInt(true); got != 0 {
		t.Fatalf("true 应是 0：%d", got)
	}
	if got := asGoalInt(false); got != 0 {
		t.Fatalf("false 应是 0：%d", got)
	}

	// 正整数
	if got := asGoalInt(5); got != 5 {
		t.Fatalf("应是 5：%d", got)
	}
	// 非正
	if got := asGoalInt(0); got != 0 {
		t.Fatalf("0 应是 0：%d", got)
	}
	if got := asGoalInt(-3); got != 0 {
		t.Fatalf("负数应是 0：%d", got)
	}

	// **整数浮点可用**
	if got := asGoalInt(4.0); got != 4 {
		t.Fatalf("4.0 应是 4：%d", got)
	}
	// **非整数浮点返回 0**
	if got := asGoalInt(1.5); got != 0 {
		t.Fatalf("1.5 应是 0：%d", got)
	}

	// 其他类型
	if got := asGoalInt("3"); got != 0 {
		t.Fatalf("字符串应是 0：%d", got)
	}
	if got := asGoalInt(nil); got != 0 {
		t.Fatalf("nil 应是 0：%d", got)
	}
}

// ---------- 工具结果状态 ----------

func TestToolOutcomeConstants(t *testing.T) {
	if len(ToolOutcomes) != 5 {
		t.Fatalf("应有 5 个状态：%d", len(ToolOutcomes))
	}
	if ToolOutcomeTagPrefix != "[tool-outcome:" {
		t.Fatalf("前缀不对：%q", ToolOutcomeTagPrefix)
	}
	if ToolOutcomeTagSuffix != "]" {
		t.Fatalf("后缀不对：%q", ToolOutcomeTagSuffix)
	}
}

func TestToolOutcomeTag(t *testing.T) {
	marker, err := ToolOutcomeTag(ToolOutcomeOK)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if marker != "[tool-outcome:ok]" {
		t.Fatalf("标记不对：%q", marker)
	}

	// **非法状态报错**
	_, err = ToolOutcomeTag("bogus")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "未知的工具结果状态") {
		t.Fatalf("应说明：%v", err)
	}
}

// **先剥旧标记再加新的**。
func TestWithToolOutcomeTag(t *testing.T) {
	// 无旧标记
	tagged, err := WithToolOutcomeTag("输出内容", ToolOutcomeOK)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if tagged != "[tool-outcome:ok] 输出内容" {
		t.Fatalf("格式不对：%q", tagged)
	}

	// **有旧标记时替换而不是叠加**
	retagged, err := WithToolOutcomeTag(tagged, ToolOutcomeError)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if retagged != "[tool-outcome:error] 输出内容" {
		t.Fatalf("应替换：%q", retagged)
	}
	// **不该有两个标记**
	if strings.Count(retagged, ToolOutcomeTagPrefix) != 1 {
		t.Fatalf("只该有一个标记：%q", retagged)
	}
}

func TestStripToolOutcomeTag(t *testing.T) {
	// 有标记
	if got := StripToolOutcomeTag("[tool-outcome:ok] 内容"); got != "内容" {
		t.Fatalf("应剥掉：%q", got)
	}

	// 无标记原样
	if got := StripToolOutcomeTag("内容"); got != "内容" {
		t.Fatalf("不该改：%q", got)
	}

	// **未闭合的标记原样返回**
	if got := StripToolOutcomeTag("[tool-outcome:ok"); got != "[tool-outcome:ok" {
		t.Fatalf("未闭合应原样：%q", got)
	}

	// **标记在中间不剥**
	if got := StripToolOutcomeTag("前缀 [tool-outcome:ok] 内容"); got != "前缀 [tool-outcome:ok] 内容" {
		t.Fatalf("中间标记不该剥：%q", got)
	}
}

// **读不出时返回 unknown 而不是 ok**。
func TestClassifyToolOutcome(t *testing.T) {
	if got := ClassifyToolOutcome("[tool-outcome:error] 出错了"); got != ToolOutcomeError {
		t.Fatalf("应读出 error：%q", got)
	}
	if got := ClassifyToolOutcome("[tool-outcome:cancelled]"); got != ToolOutcomeCancelled {
		t.Fatalf("应读出 cancelled：%q", got)
	}

	// **无标记 → unknown**
	if got := ClassifyToolOutcome("普通内容"); got != ToolOutcomeUnknown {
		t.Fatalf("无标记应是 unknown：%q", got)
	}

	// **非法状态 → unknown**
	if got := ClassifyToolOutcome("[tool-outcome:bogus] x"); got != ToolOutcomeUnknown {
		t.Fatalf("非法应是 unknown：%q", got)
	}

	// 未闭合
	if got := ClassifyToolOutcome("[tool-outcome:ok"); got != ToolOutcomeUnknown {
		t.Fatalf("未闭合应是 unknown：%q", got)
	}
}

// **五级优先**。
func TestClassifyToolResult(t *testing.T) {
	// 1. 显式 outcome 优先
	if got := ClassifyToolResult(map[string]any{
		"outcome": "cancelled", "error": "也出错了",
	}); got != ToolOutcomeCancelled {
		t.Fatalf("显式应优先：%q", got)
	}

	// **非法的显式值被忽略**
	if got := ClassifyToolResult(map[string]any{
		"outcome": "bogus", "output": "x",
	}); got != ToolOutcomeOK {
		t.Fatalf("非法显式应忽略：%q", got)
	}

	// 2. **cancelled 优先于 error**
	if got := ClassifyToolResult(map[string]any{
		"cancelled": true, "error": "x",
	}); got != ToolOutcomeCancelled {
		t.Fatalf("cancelled 应优先：%q", got)
	}

	// 3. error
	if got := ClassifyToolResult(map[string]any{"error": "出错了"}); got != ToolOutcomeError {
		t.Fatalf("应是 error：%q", got)
	}

	// 4. output / content
	if got := ClassifyToolResult(map[string]any{"output": "x"}); got != ToolOutcomeOK {
		t.Fatalf("output 应是 ok：%q", got)
	}
	if got := ClassifyToolResult(map[string]any{"content": "x"}); got != ToolOutcomeOK {
		t.Fatalf("content 应是 ok：%q", got)
	}

	// 5. 退回内容标记
	if got := ClassifyToolResult("[tool-outcome:error] x"); got != ToolOutcomeError {
		t.Fatalf("应退回标记：%q", got)
	}

	// 空对象 → unknown
	if got := ClassifyToolResult(map[string]any{}); got != ToolOutcomeUnknown {
		t.Fatalf("空对象应是 unknown：%q", got)
	}
}

// **只有取消与未开始值得重试**。
func TestToolOutcomeRetryable(t *testing.T) {
	if !ToolOutcomeRetryable(ToolOutcomeCancelled) {
		t.Fatal("cancelled 应可重试")
	}
	if !ToolOutcomeRetryable(ToolOutcomeNotStarted) {
		t.Fatal("not_started 应可重试")
	}

	for _, outcome := range []string{ToolOutcomeOK, ToolOutcomeError, ToolOutcomeUnknown} {
		if ToolOutcomeRetryable(outcome) {
			t.Errorf("%q 不该可重试", outcome)
		}
	}
}

// **只有 unknown 需要人工复核**。
func TestToolOutcomeNeedsHumanReview(t *testing.T) {
	if !ToolOutcomeNeedsHumanReview(ToolOutcomeUnknown) {
		t.Fatal("unknown 应需复核")
	}

	for _, outcome := range []string{
		ToolOutcomeOK, ToolOutcomeError, ToolOutcomeCancelled, ToolOutcomeNotStarted,
	} {
		if ToolOutcomeNeedsHumanReview(outcome) {
			t.Errorf("%q 不该需复核", outcome)
		}
	}
}

// ---------- 端到端 ----------

// 工具集变更的完整链路。
func TestToolChangeEndToEnd(t *testing.T) {
	previous := []string{"read_file", "write_file", "old_git"}
	current := []string{"read_file", "write_file", "browser_navigate"}

	notice := RenderToolChangeNotice(previous, current)

	// 1. 有提示
	if notice == "" {
		t.Fatal("应有提示")
	}

	// 2. 只列 change，不列 kept
	if strings.Contains(notice, "`read_file`") {
		t.Fatal("不该列未变更的")
	}

	// 3. 新增与移除各一
	if !strings.Contains(notice, "`browser_navigate`") {
		t.Fatalf("应含新增：%q", notice)
	}
	if !strings.Contains(notice, "`old_git`") {
		t.Fatalf("应含移除：%q", notice)
	}

	// 4. 以本次为准
	if !strings.Contains(notice, "is the truth") {
		t.Fatalf("应声明权威：%q", notice)
	}
}

// 工具结果标记的完整链路。
func TestToolOutcomeEndToEnd(t *testing.T) {
	// 1. 给结果打标记
	tagged, err := WithToolOutcomeTag("文件内容", ToolOutcomeOK)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. 从内容读回
	if got := ClassifyToolOutcome(tagged); got != ToolOutcomeOK {
		t.Fatalf("应读出 ok：%q", got)
	}

	// 3. 剥掉标记得到原文
	if got := StripToolOutcomeTag(tagged); got != "文件内容" {
		t.Fatalf("应剥回原文：%q", got)
	}

	// 4. 改判为失败
	retagged, _ := WithToolOutcomeTag(tagged, ToolOutcomeError)
	if got := ClassifyToolOutcome(retagged); got != ToolOutcomeError {
		t.Fatalf("应读出 error：%q", got)
	}
	// 原文保持不变
	if got := StripToolOutcomeTag(retagged); got != "文件内容" {
		t.Fatalf("原文应保持：%q", got)
	}

	// 5. 判定后续动作
	if ToolOutcomeRetryable(ToolOutcomeError) {
		t.Fatal("error 不该重试")
	}
	if ToolOutcomeNeedsHumanReview(ToolOutcomeError) {
		t.Fatal("error 有明确下一步，不需复核")
	}

	// 6. 结构化结果的分类
	if got := ClassifyToolResult(map[string]any{"cancelled": true}); got != ToolOutcomeCancelled {
		t.Fatalf("应判为 cancelled：%q", got)
	}
	if !ToolOutcomeRetryable(ToolOutcomeCancelled) {
		t.Fatal("cancelled 应可重试")
	}
}

// 续跑上下文与工具状态的组合。
func TestNoticesCombined(t *testing.T) {
	// 续跑段
	goal := RenderGoalContext(map[string]any{
		"round":       2,
		"budget_axis": "tokens",
		"pending":     1,
	})

	// 工具集也变了
	change := RenderToolChangeNotice([]string{"a"}, []string{"b"})

	// 两段都有内容且互不干扰
	if goal == "" || change == "" {
		t.Fatal("两段都应有内容")
	}
	if strings.Contains(goal, "Tool set changed") {
		t.Fatal("续跑段不该含工具变更")
	}
	if strings.Contains(change, GoalContextHeader) {
		t.Fatal("工具变更不该含续跑标题")
	}
}
