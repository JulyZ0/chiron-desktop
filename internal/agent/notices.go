package agent

import (
	"fmt"
	"sort"
	"strings"
)

// ---------- 工具集变更提示 ----------

// ToolChangeMaxListed 是变更提示里单侧最多列出的工具数。
//
// 12：再多的话提示本身会挤占上下文。超出部分用「+N more」
// 概括——数量信息比逐个名字更有用。
const ToolChangeMaxListed = 12

// formatToolNames 格式化工具名列表。
//
// 对应 _fmt。**超过上限时保留前 12 个并给出剩余数量**。
func formatToolNames(names []string) string {
	if len(names) <= ToolChangeMaxListed {
		quoted := make([]string, 0, len(names))
		for _, name := range names {
			quoted = append(quoted, "`"+name+"`")
		}
		return strings.Join(quoted, ", ")
	}

	head := make([]string, 0, ToolChangeMaxListed)
	for _, name := range names[:ToolChangeMaxListed] {
		head = append(head, "`"+name+"`")
	}
	return strings.Join(head, ", ") +
		fmt.Sprintf(" … (+%d more)", len(names)-ToolChangeMaxListed)
}

// RenderToolChangeNotice 渲染工具集变更提示。
//
// 对应 render_tool_change_notice。**无变更返回空串**：
// 每轮都发一次「没变化」会污染上下文。
//
// **提示里最关键的一句**：
//
//	The tool list in this request is the truth.
//	... do not call a tool from memory.
//
// 模型对「上一轮有什么工具」有记忆，而那份记忆可能是陈旧的。
// 明确告诉它「以本次请求的列表为准」比列举差异更重要——
// 差异只是辅助线索。
func RenderToolChangeNotice(previous, current []string) string {
	prevSet := make(map[string]struct{}, len(previous))
	for _, name := range previous {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			prevSet[trimmed] = struct{}{}
		}
	}

	curSet := make(map[string]struct{}, len(current))
	for _, name := range current {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			curSet[trimmed] = struct{}{}
		}
	}

	added := make([]string, 0)
	for name := range curSet {
		if _, exists := prevSet[name]; !exists {
			added = append(added, name)
		}
	}
	sort.Strings(added)

	removed := make([]string, 0)
	for name := range prevSet {
		if _, exists := curSet[name]; !exists {
			removed = append(removed, name)
		}
	}
	sort.Strings(removed)

	if len(added) == 0 && len(removed) == 0 {
		return ""
	}

	lines := []string{
		"## Tool set changed",
		"",
		"The set of tools available in this conversation changed since your previous " +
			fmt.Sprintf("turn (now %d tool(s)). ", len(curSet)) +
			"Anything you remember about the previous set may be stale:",
	}
	if len(added) > 0 {
		lines = append(lines, "- **Now available:** "+formatToolNames(added))
	}
	if len(removed) > 0 {
		lines = append(lines, "- **No longer available:** "+formatToolNames(removed))
	}
	lines = append(lines, "",
		"The tool list in this request is the truth. For something you cannot see but "+
			"suspect exists, call `tool_search`; do not call a tool from memory.")

	return strings.Join(lines, "\n")
}

// ---------- 目标续跑上下文 ----------

// GoalContextHeader 是续跑上下文的标题。
const GoalContextHeader = "## 本轮是宿主自动续跑"

// GoalContextIntro 是续跑上下文的第一段。
//
// **先纠正身份**：这不是用户的新问题。模型如果不先弄明白
// 这一点，会把续跑当成新话题，重新确认需求、重新读仓库。
const GoalContextIntro = "这不是用户的新提问，而是宿主在你上一段没做完之后自动接上的下一段。" +
	"用户那句话仍然是这一整条任务的目标，你不需要重新确认需求，也不要把它当成新话题。"

// GoalContextBudgetNote 是额度耗尽后的说明模板。
//
// **三件事要说清**：
//  1. 中止不是失败——已完成的工作都保存着
//  2. 新的一段同样有额度上限 → 所以要优先收尾
//  3. 不要重做已完成的部分，也不要重读整个仓库
//
// 第 3 条最容易违反：模型会为了「确认状态」重新扫描仓库，
// 把新一段的额度又烧掉一大半。
const GoalContextBudgetNote = "上一段是因为 `%s` 这一档额度用完而中止的 —— 那不是失败，" +
	"已完成的改动与工具结果都已保存。新的一段同样有额度上限，所以请优先收尾，" +
	"不要重做已完成的部分，也不要为了确认状态而重读整个仓库。"

// GoalContextPendingNote 是未完成项的说明模板。
const GoalContextPendingNote = "任务清单上还有 %d 项没有完成。宿主已把具体欠项写在用户消息里：" +
	"照着那份清单推进，每完成一项就把它的 status 改成 completed。"

// GoalContextClosing 是续跑上下文的收尾。
const GoalContextClosing = "如果这一段的额度再次用完，宿主还会接下一段 —— 你只要如实说明做到哪一步、" +
	"还差什么，不需要为中止道歉，也不要假装任务已经完成。"

// GoalMeta 是续跑元数据。
type GoalMeta struct {
	// Round 是同一条任务的第几个续跑段。
	Round int
	// BudgetAxis 是耗尽的那一档额度名。
	BudgetAxis string
	// Pending 是未完成项数量。
	Pending int
}

// asGoalInt 把值转成正整数，否则 0。
//
// 对应 _as_int。**bool 被排除**：Python 的 `True` 是 `int` 的
// 子类，`isinstance(True, int)` 为真。不先排除 bool 的话
// `round=True` 会变成 `1`。
//
// 非整数浮点（1.5）也返回 0——「第 1.5 段」没有意义。
func asGoalInt(value any) int {
	switch typed := value.(type) {
	case bool:
		return 0
	case int:
		if typed > 0 {
			return typed
		}
		return 0
	case int64:
		if typed > 0 {
			return int(typed)
		}
		return 0
	case float64:
		if typed > 0 && typed == float64(int64(typed)) {
			return int(typed)
		}
		return 0
	default:
		return 0
	}
}

// RenderGoalContext 渲染续跑上下文。
//
// 对应 render_goal_context。**四种输入形态**：
//
//	nil / false        → 空串（不是续跑）
//	true               → 只有固定三段
//	非空对象            → 固定三段 + 可选三段
//	空对象 / 其他      → 空串
//
// 「空对象等同于不是续跑」这个判断反直觉但重要：
// `{}` 表示「有元数据但什么都没填」，那就不该注入任何东西。
func RenderGoalContext(raw any) string {
	var meta GoalMeta
	switch typed := raw.(type) {
	case nil:
		return ""
	case bool:
		if !typed {
			return ""
		}
		// true：无元数据
	case map[string]any:
		if len(typed) == 0 {
			return ""
		}
		meta = GoalMeta{
			Round:      asGoalInt(typed["round"]),
			BudgetAxis: stringValue(typed["budget_axis"]),
			Pending:    asGoalInt(typed["pending"]),
		}
	default:
		return ""
	}

	lines := []string{GoalContextHeader, GoalContextIntro}

	if meta.Round > 0 {
		lines = append(lines, fmt.Sprintf("这是同一条任务的第 %d 个续跑段。", meta.Round))
	}
	if axis := strings.TrimSpace(meta.BudgetAxis); axis != "" {
		lines = append(lines, fmt.Sprintf(GoalContextBudgetNote, axis))
	}
	if meta.Pending > 0 {
		lines = append(lines, fmt.Sprintf(GoalContextPendingNote, meta.Pending))
	}

	lines = append(lines, GoalContextClosing)
	return strings.Join(lines, "\n")
}

// ---------- 工具结果状态 ----------

// 五种工具结果状态。
const (
	// ToolOutcomeOK 表示正常完成。
	ToolOutcomeOK = "ok"
	// ToolOutcomeError 表示执行出错。
	ToolOutcomeError = "error"
	// ToolOutcomeCancelled 表示被取消。
	ToolOutcomeCancelled = "cancelled"
	// ToolOutcomeUnknown 表示无法判断。
	ToolOutcomeUnknown = "unknown"
	// ToolOutcomeNotStarted 表示根本没开始。
	ToolOutcomeNotStarted = "not_started"
)

// ToolOutcomeTagPrefix 是状态标记的前缀。
const ToolOutcomeTagPrefix = "[tool-outcome:"

// ToolOutcomeTagSuffix 是状态标记的后缀。
const ToolOutcomeTagSuffix = "]"

// ToolOutcomes 是合法状态集合。
var ToolOutcomes = map[string]struct{}{
	ToolOutcomeOK:         {},
	ToolOutcomeError:      {},
	ToolOutcomeCancelled:  {},
	ToolOutcomeUnknown:    {},
	ToolOutcomeNotStarted: {},
}

// ToolOutcomesList 返回排序后的状态列表（错误消息用）。
func ToolOutcomesList() []string {
	out := make([]string, 0, len(ToolOutcomes))
	for name := range ToolOutcomes {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ToolOutcomeTag 构造状态标记。
//
// 对应 tag。**非法状态报错**：静默接受未知值会让
// `classify` 永远读不出状态，两端的口径就分叉了。
func ToolOutcomeTag(outcome string) (string, error) {
	if _, ok := ToolOutcomes[outcome]; !ok {
		return "", fmt.Errorf("未知的工具结果状态：%q（合法值 %v）", outcome, ToolOutcomesList())
	}
	return ToolOutcomeTagPrefix + outcome + ToolOutcomeTagSuffix, nil
}

// WithToolOutcomeTag 给内容加上状态标记。
//
// 对应 with_tag。**先剥旧标记再加新的**：重复加标记会让
// 内容越来越长，而且 `classify` 只会读第一个。
func WithToolOutcomeTag(content, outcome string) (string, error) {
	marker, err := ToolOutcomeTag(outcome)
	if err != nil {
		return "", err
	}
	body := StripToolOutcomeTag(content)
	return strings.TrimSpace(marker + " " + body), nil
}

// StripToolOutcomeTag 去掉内容开头的状态标记。
//
// 对应 strip_tag。**只处理开头**：标记在中间的是正文内容，
// 不该被剥掉。
func StripToolOutcomeTag(content string) string {
	if !strings.HasPrefix(content, ToolOutcomeTagPrefix) {
		return content
	}
	end := strings.Index(content, ToolOutcomeTagSuffix)
	if end < 0 {
		return content
	}
	return strings.TrimLeft(content[end+len(ToolOutcomeTagSuffix):], " \t\n\r")
}

// ClassifyToolOutcome 从内容里读状态标记。
//
// 对应 classify。**读不出时返回 `unknown` 而不是 `ok`**：
// 假装成功会让失败被静默吞掉。
func ClassifyToolOutcome(content any) string {
	text := stringValue(content)
	if !strings.HasPrefix(text, ToolOutcomeTagPrefix) {
		return ToolOutcomeUnknown
	}
	end := strings.Index(text, ToolOutcomeTagSuffix)
	if end < 0 {
		return ToolOutcomeUnknown
	}
	value := text[len(ToolOutcomeTagPrefix):end]
	if _, ok := ToolOutcomes[value]; ok {
		return value
	}
	return ToolOutcomeUnknown
}

// ClassifyToolResult 从工具结果推断状态。
//
// 对应 classify_result。**五级优先**：
//
//  1. 显式 `outcome` 字段（合法时）
//  2. `cancelled` 为真
//  3. `error` 非空
//  4. 有 `output` 或 `content` 字段
//  5. 退回内容标记
//
// 顺序不能换：显式的 `outcome` 覆盖一切推断；
// 而 `cancelled` 优先于 `error`，因为取消时也可能附带错误信息。
func ClassifyToolResult(result any) string {
	object, isObject := result.(map[string]any)
	if isObject {
		if explicit := stringValue(object["outcome"]); explicit != "" {
			if _, ok := ToolOutcomes[explicit]; ok {
				return explicit
			}
		}
		if cancelledFlag, ok := object["cancelled"].(bool); ok && cancelledFlag {
			return ToolOutcomeCancelled
		}
		if errText := stringValue(object["error"]); errText != "" {
			return ToolOutcomeError
		}
		if _, hasOutput := object["output"]; hasOutput {
			return ToolOutcomeOK
		}
		if _, hasContent := object["content"]; hasContent {
			return ToolOutcomeOK
		}
	}
	return ClassifyToolOutcome(result)
}

// ToolOutcomeRetryable 判断该状态是否值得重试。
//
// 对应 retryable。**只有取消与未开始值得重试**：
// 已出错的重试大概率还出错，未知状态重试只会产生噪音。
func ToolOutcomeRetryable(outcome string) bool {
	return outcome == ToolOutcomeCancelled || outcome == ToolOutcomeNotStarted
}

// ToolOutcomeNeedsHumanReview 判断是否需要人工复核。
//
// **只有 `unknown`**：其他状态都有明确的下一步，
// 未知状态需要人来判断发生了什么。
func ToolOutcomeNeedsHumanReview(outcome string) bool {
	return outcome == ToolOutcomeUnknown
}
