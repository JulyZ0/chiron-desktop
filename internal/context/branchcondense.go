package context

import (
	"fmt"
	"sort"
	"strings"
)

// 分支压缩的常量。对应 branch_condense.py:9-13。
const (
	// MinCompressibleMessages 是可压缩的消息数下限。
	//
	// **3**：少于 3 条时压缩没有意义——一条摘要比原文还长。
	MinCompressibleMessages = 3
	// DefaultKeepTail 是默认保留的尾部消息数。
	//
	// **4**：最近几轮原文单独保留，压缩只作用于更早的部分。
	// 保留原文让模型看到「最近说了什么」的确切措辞。
	DefaultKeepTail = 4
	// SummaryMaxChars 是摘要的字符上限。
	SummaryMaxChars = 4000
	// PromptMaxChars 是提示词的字符上限。
	//
	// **24000**：比摘要上限大得多——提示里要装下待压缩的原文。
	PromptMaxChars = 24000
	// CondenseLLMMaxTokens 是压缩调用的输出上限。
	CondenseLLMMaxTokens = 1500
)

// BranchSummaryPrompt 是压缩用的系统提示。
//
// **四段固定结构**（目标 / 已完成 / 关键事实 / 待办），加三条保留规则：
//
//	必须逐字保留：标识符（路径、函数名、命令、错误码、URL、配置项）
//	必须保留：已达成的事实与结论
//	可以丢弃：寒暄、重复确认、中间叙述、工具原始输出
//
// 「逐字保留标识符」是这条提示的核心：一次重构后的文件路径被改写
// 成同义词，模型下一轮就会找错文件。
const BranchSummaryPrompt = `你是"会话裁剪压缩器"。下面给出一段对话历史（时间上更早的部分；
紧接着的最近几轮原文会被单独保留，不在你这里）。

请把它压缩成一份**能让人与模型无缝继续工作的核心上下文**：

必须逐字保留（不得改写、不得翻译）：
- 关键标识符：文件路径、函数/类名、命令、参数、错误码、ID、URL、配置项名
- 用户明确的目标、约束、禁忌与验收标准

必须保留（可用简短句）：
- 已经达成的事实与结论（改了什么、跑通了什么、指标是多少、有什么证据）
- 当前未解决的问题、失败尝试及其原因、下一步

可以丢弃：
- 寒暄与重复确认、探索过程的中间叙述、工具调用的原始输出（只留结论）

输出 Markdown，四段，某段为空则省略：

## 目标
## 已完成
## 关键事实
## 待办

只输出这份摘要本身，不要解释你在做什么。`

// FuturePromptSuffix 是「还有后续对话」时追加的提示。
//
// 它要求模型**额外补一段**而不是把后续走向混进四段里：那四段描述的
// 是被压缩的历史，而后续走向是另一个时间维度的信息。混在一起会让
// 「已完成」里出现「后来」的事。
const FuturePromptSuffix = "\n\n另外：这段历史**之后**还发生过一些对话" +
	"（附在末尾，用 <后续> 包起来）。\n" +
	"请只额外补一句\"后续走向\"（≤80 字），用 `## 后续走向` 起一段 —— " +
	"不要把它混进上面四段。"

// CondenseResult 是一次压缩的结果。
type CondenseResult struct {
	Summary string
	// Condensed 表示这条分支确实需要压缩（与 LLM 是否成功无关）。
	Condensed bool
	// Degraded 表示 LLM 失败，用了提取式降级摘要。
	Degraded bool
	// Reason 是「没有压缩」的原因。
	Reason string
	// SourceMessages 是被压缩的消息条数。
	SourceMessages int
	// Usage 是 token 用量（可能为空）。
	Usage map[string]any
}

// Dict 转成对外字典。
func (r CondenseResult) Dict() map[string]any {
	usage := r.Usage
	if usage == nil {
		usage = map[string]any{}
	}
	return map[string]any{
		"summary":         r.Summary,
		"condensed":       r.Condensed,
		"degraded":        r.Degraded,
		"reason":          r.Reason,
		"source_messages": r.SourceMessages,
		"usage":           usage,
	}
}

// CondenseMessage 是一条待压缩的对话消息。
type CondenseMessage struct {
	Role    string
	Content string
}

// ---------- 头尾切分 ----------

// SplitHeadTail 把消息切成「待压缩的头」与「保留的尾」。
//
// 对应 `split_head_tail`。**三支**：
//
//	keepTail <= 0        → (全部, 空)
//	keepTail >= len      → (空, 全部)
//	否则                 → (前面部分, 最后 keepTail 条)
//
// 第 2 支让「保留尾巴比总数还多」时得到空的头——那不是错误，只是
// 这条分支太短不需要压缩。调用方会用 `MinCompressibleMessages`
// 再判一次。
func SplitHeadTail(messages []CondenseMessage, keepTail int) ([]CondenseMessage,
	[]CondenseMessage) {

	items := messages
	if items == nil {
		items = []CondenseMessage{}
	}
	if keepTail <= 0 {
		return items, []CondenseMessage{}
	}
	if keepTail >= len(items) {
		return []CondenseMessage{}, items
	}
	return items[:len(items)-keepTail], items[len(items)-keepTail:]
}

// ---------- 渲染 ----------

// RenderCondenseMessages 把消息渲染成提示词里的一段文本。
//
// 对应 `render_messages`。**三步**：
//
//  1. 每条渲染成 `[role] content`
//  2. **content 非字符串或纯空白 → 跳过**
//  3. 超限时保留**头尾各一半**，中间插入省略标记
//
// 第 3 步的依据是「首尾最重要」：对话的开头是目标与约束，结尾是
// 当前状态。中间的过程叙述是最先可以丢的，而这一步连丢都不用——
// 它只是不展示给压缩器，压缩器照样能从头尾推出结论。
func RenderCondenseMessages(messages []CondenseMessage, limitChars int) string {
	lines := make([]string, 0, len(messages))
	for _, message := range messages {
		content := strings.TrimSpace(message.Content)
		if content == "" {
			continue
		}
		role := message.Role
		if role == "" {
			role = "user"
		}
		lines = append(lines, "["+role+"] "+content)
	}
	text := strings.Join(lines, "\n")

	if len(text) <= limitChars {
		return text
	}

	half := limitChars / 2
	if half < 1 {
		half = 1
	}
	// **按字符而不是字节切**，避免切断多字节字符
	runes := []rune(text)
	if len(runes) <= half*2 {
		// 字节超限但字符数不多（中文）——按字符截
		if len(runes) <= limitChars {
			return text
		}
	}
	head := truncateRunes(text, half)
	tail := tailRunes(text, half)
	return head + "\n…（中段省略）…\n" + tail
}

// truncateRunes 按字符截取前缀。
func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// tailRunes 按字符截取后缀。
func tailRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[len(runes)-limit:])
}

// ---------- 提取式摘要 ----------

// ExtractiveSummary 生成一份降级用的提取式摘要。
//
// 对应 `extractive_summary`。**三步**：
//
//  1. 跳过 content 非字符串或为空的条目
//  2. **取每条的首行，再截到 200 字符**
//  3. 拼成 `- [role] first_line`
//
// 第 2 步的顺序不能反：先取首行再截。反过来会得到「前 200 字符里
// 的第一行」——那是一段被切断的话，末尾还带着省略。
//
// 没有可提取内容时用 `- （无可提取内容）` 而不是空串：空摘要会让
// 调用方以为压缩失败，而实际上只是没有内容。
//
// 标题里写明了「模型不可用，按原话首行保留」——**让读者知道这份
// 摘要的来源与局限**。
func ExtractiveSummary(messages []CondenseMessage, maxChars int) string {
	parts := make([]string, 0, len(messages))
	for _, message := range messages {
		content := strings.TrimSpace(message.Content)
		if content == "" {
			continue
		}
		// **先取首行，再截 200**
		firstLine := content
		if newline := strings.Index(content, "\n"); newline >= 0 {
			firstLine = content[:newline]
		}
		firstLine = truncateRunes(strings.TrimSpace(firstLine), 200)

		role := message.Role
		if role == "" {
			role = "user"
		}
		parts = append(parts, "- ["+role+"] "+firstLine)
	}

	body := "- （无可提取内容）"
	if len(parts) > 0 {
		body = strings.Join(parts, "\n")
	}

	summary := "## 已完成（提取式降级摘要：模型不可用，按原话首行保留）\n" + body
	return truncateRunes(summary, maxChars)
}

// ---------- 用量 ----------

// CondenseUsage 是压缩调用返回的用量。
type CondenseUsage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// Dict 转成对外字典。
//
// 对应 `_usage_of`：**只收非零或显式给出的字段**。
//
// 源实现的判据是 `isinstance(value, int)`，所以一个字段「存在且是
// int」就收。缺失的字段不出现。Go 版用指针表达「缺失」。
func (u CondenseUsage) Dict() map[string]any {
	out := make(map[string]any, 3)
	if u.PromptTokens != 0 {
		out["prompt_tokens"] = u.PromptTokens
	}
	if u.CompletionTokens != 0 {
		out["completion_tokens"] = u.CompletionTokens
	}
	if u.TotalTokens != 0 {
		out["total_tokens"] = u.TotalTokens
	}
	return out
}

// ---------- 压缩编排 ----------

// CondenseSummaryFunc 是一次 LLM 压缩调用。
//
// 返回 `(摘要, 用量, 错误)`。错误非 nil 时调用方降级。
type CondenseSummaryFunc func(systemPrompt, userPrompt string) (string,
	CondenseUsage, error)

// CondenseRequest 是一次压缩请求。
type CondenseRequest struct {
	Messages []CondenseMessage
	// KeepTail <= 0 时用 DefaultKeepTail。
	KeepTail int
	// IncludeFuture 表示要额外生成「后续走向」。
	IncludeFuture  bool
	FutureMessages []CondenseMessage
}

// CondenseMessages 压缩一段对话历史。
//
// 对应 `condense_messages`。**五步**：
//
//  1. 切分头尾
//  2. **头不足 3 条 → 不压缩**，reason 为 `compressible_too_small`
//  3. `Condensed` 置 true（**这一步在 LLM 之前**）
//  4. 有 summarizer 则调用；**任何错误都降级**
//  5. 摘要为空 → 用提取式，`Degraded` 置 true
//
// 第 3 步的顺序值得注意：`Condensed=true` 表达的是「这条分支确实
// 需要压缩」，与 LLM 是否成功无关。`Degraded` 才表示 LLM 失败。
// 两者分开让调用方能区分「不需要压缩」与「压缩了但降级」。
//
// 第 4 步**吞掉所有错误**：压缩是分支的辅助功能，它失败不该让整个
// 分支不可用。降级摘要照样能提供上下文。
func CondenseMessages(request CondenseRequest,
	summarize CondenseSummaryFunc) CondenseResult {

	keepTail := request.KeepTail
	if keepTail <= 0 {
		keepTail = DefaultKeepTail
	}

	head, _ := SplitHeadTail(request.Messages, keepTail)
	result := CondenseResult{SourceMessages: len(head)}

	// **头太小，不压缩**
	if len(head) < MinCompressibleMessages {
		result.Reason = "compressible_too_small"
		return result
	}
	result.Condensed = true

	summary := ""
	useFuture := request.IncludeFuture && len(request.FutureMessages) > 0

	if summarize != nil {
		systemPrompt := BranchSummaryPrompt
		if useFuture {
			systemPrompt += FuturePromptSuffix
		}
		userPrompt := RenderCondenseMessages(head, PromptMaxChars)
		if useFuture {
			userPrompt += "\n\n<后续>\n" +
				RenderCondenseMessages(request.FutureMessages, PromptMaxChars) +
				"\n</后续>"
		}

		if text, usage, err := summarize(systemPrompt, userPrompt); err == nil {
			summary = strings.TrimSpace(text)
			result.Usage = usage.Dict()
		}
		// **错误静默降级**
	}

	// **摘要为空 → 提取式**
	if summary == "" {
		summary = ExtractiveSummary(head, SummaryMaxChars)
		result.Degraded = true
	}

	result.Summary = truncateRunes(summary, SummaryMaxChars)
	return result
}

// ---------- 描述 ----------

// DescribeCondenseResult 返回压缩结果的一行描述。
//
// **不含摘要内容**：那是对话历史的浓缩。
func DescribeCondenseResult(result CondenseResult) string {
	switch {
	case !result.Condensed:
		return "condense: skipped (" + result.Reason + ")"
	case result.Degraded:
		return fmt.Sprintf("condense: degraded to extractive, %d message(s), %d chars",
			result.SourceMessages, len([]rune(result.Summary)))
	default:
		return fmt.Sprintf("condense: %d message(s) -> %d chars",
			result.SourceMessages, len([]rune(result.Summary)))
	}
}

// DescribeCondenseSplit 返回切分结果的一行描述。
func DescribeCondenseSplit(head, tail []CondenseMessage) string {
	return fmt.Sprintf("condense split: head=%d tail=%d", len(head), len(tail))
}

// SortedCondenseRoles 返回消息里出现的角色及其计数。
//
// 用 `sort.Strings` 保证输出稳定——Go 的 map 迭代无序。
func SortedCondenseRoles(messages []CondenseMessage) []string {
	counts := make(map[string]int, 4)
	for _, message := range messages {
		role := message.Role
		if role == "" {
			role = "user"
		}
		counts[role]++
	}
	roles := make([]string, 0, len(counts))
	for role, count := range counts {
		roles = append(roles, fmt.Sprintf("%s=%d", role, count))
	}
	sort.Strings(roles)
	return roles
}
