package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	ctxcondense "github.com/JulyZ0/chiron-desktop/internal/context"
)

// 把 `internal/context` 的历史压缩包成 `agent.Compactor`。
//
// 分工：`internal/context` 负责"怎么压"（渲染、摘要、退化到抽取式），
// 本适配器负责**消息形状**：按「消息单元」切分、保留工具调用链、token 驱动触发。
//
// 为什么必须按单元切：OpenAI 的协议里 `assistant.tool_calls` 与随后的
// `tool` 消息是一组不可拆的结构。旧实现按单条消息切分并只重建
// `{role, content}`，压缩后要么把调用和结果拆散，要么丢掉 `tool_call_id`，
// 下一次请求直接被 400 拒绝。
//
// 为什么按 token 而不是条数触发：三条长工具输出就可能超过上下文，
// 三十条寒暄却没有价值可压。条数只能当兜底硬上限。

const (
	// ContextCompactorDefaultMaxTokens 是触发压缩的估算 token 上限。
	//
	// **24000**：约等于 96KB ASCII 或 24K 汉字。低于多数模型的上下文窗口，
	// 但足以让压缩只在真正变长时发生，避免每轮都花钱调一次摘要。
	ContextCompactorDefaultMaxTokens = 24000
	// ContextCompactorHardMaxMessages 是消息条数兜底上限。
	//
	// token 估算永远有误差（结构化内容、图片占位都没算），条数是硬保险。
	ContextCompactorHardMaxMessages = 60
	// messageOverheadTokens 是每条消息的角色/分隔符开销。
	messageOverheadTokens = 4
)

// ContextCompactorOptions 是适配器的固定参数。
type ContextCompactorOptions struct {
	// KeepTail 是保留的尾部消息数下限（<=0 用 context 包的默认值）。
	KeepTail int
	// MinMessages 是触发压缩的消息数下限（<=0 用 context.MinCompressibleMessages）。
	//
	// 为什么要有这个门槛：历史只有两三条时压缩没有收益——摘要可能比原文还长，
	// 而且会白白花一次模型调用。
	MinMessages int
	// MaxTokens 是触发压缩的估算 token 上限（<=0 用 ContextCompactorDefaultMaxTokens）。
	MaxTokens int
}

// ContextCompactor 构造压缩器。
//
// summarize 为空时只用**抽取式**（不调模型）：这仍然有用——它把长历史压成
// 头尾取样，至少不会无限膨胀。
func ContextCompactor(summarize ctxcondense.CondenseSummaryFunc,
	opts ContextCompactorOptions) agent.Compactor {

	return &contextCompactor{summarize: summarize, opts: opts}
}

type contextCompactor struct {
	summarize ctxcondense.CondenseSummaryFunc
	opts      ContextCompactorOptions
}

func (c *contextCompactor) Compact(ctx context.Context,
	messages []map[string]any) agent.HistoryCompact {
	return c.compactWith(ctx, messages, 0, false)
}

// CompactForce 忽略触发阈值，强制压缩（`compact_conversation` 工具用）。
//
// keepRecent > 0 时覆盖默认尾部保留数；<=0 用适配器配置。
func (c *contextCompactor) CompactForce(ctx context.Context,
	messages []map[string]any, keepRecent int) agent.HistoryCompact {
	return c.compactWith(ctx, messages, keepRecent, true)
}

func (c *contextCompactor) compactWith(ctx context.Context,
	messages []map[string]any, keepRecent int, force bool) agent.HistoryCompact {

	minMessages := c.opts.MinMessages
	if minMessages <= 0 {
		minMessages = ctxcondense.MinCompressibleMessages
	}
	if !force && len(messages) < minMessages {
		return agent.HistoryCompact{}
	}
	beforeTokens := EstimateHistoryTokens(messages)
	if !force {
		maxTokens := c.opts.MaxTokens
		if maxTokens <= 0 {
			maxTokens = ContextCompactorDefaultMaxTokens
		}
		if beforeTokens <= maxTokens && len(messages) <= ContextCompactorHardMaxMessages {
			return agent.HistoryCompact{}
		}
	}
	// 压缩会调模型；上层已经取消时不要再发请求。
	if err := ctx.Err(); err != nil {
		return agent.HistoryCompact{}
	}

	// 开头的 system 消息**永远保留**：它承载本轮的行为约束，压缩掉
	// 等于把模型的规则抽走，而摘要不会复述这些规则。
	prefixEnd := 0
	for prefixEnd < len(messages) && messageRole(messages[prefixEnd]) == "system" {
		prefixEnd++
	}
	prefix := messages[:prefixEnd]
	body := messages[prefixEnd:]

	units, dropped := splitHistoryUnits(body)
	keepTail := c.opts.KeepTail
	if keepRecent > 0 {
		keepTail = keepRecent
	}
	if keepTail <= 0 {
		keepTail = ctxcondense.DefaultKeepTail
	}
	headUnits, tailUnits := splitTailUnits(units, keepTail)
	head := renderUnits(headUnits)
	if (force && len(head) == 0) || (!force && len(head) < minMessages) {
		return agent.HistoryCompact{}
	}

	summary := ""
	degraded := false
	usage := map[string]any{}
	if c.summarize != nil {
		text, used, err := c.summarize(
			ctxcondense.BranchSummaryPrompt,
			ctxcondense.RenderCondenseMessages(head, ctxcondense.PromptMaxChars),
		)
		if err == nil {
			summary = strings.TrimSpace(text)
			usage = used.Dict()
		}
		// **错误静默降级**：压缩是辅助功能，失败不该让本轮不可用。
	}
	if summary == "" {
		summary = ctxcondense.ExtractiveSummary(head, ctxcondense.SummaryMaxChars)
		degraded = true
	}
	summary = truncateRunes(summary, ctxcondense.SummaryMaxChars)

	result := ctxcondense.CondenseResult{
		Summary:        summary,
		Condensed:      true,
		Degraded:       degraded,
		SourceMessages: len(head),
		Usage:          usage,
	}

	// 重建：保留的 system 前缀 → 摘要（system）→ 尾部原消息。
	// 尾部的 map **原样拷贝**，`tool_calls` / `tool_call_id` / `name`
	// 必须逐个保留——只写 role+content 就是旧实现的 bug。
	rebuilt := make([]map[string]any, 0, len(prefix)+len(tailUnits)+1)
	for _, message := range prefix {
		rebuilt = append(rebuilt, cloneMessage(message))
	}
	rebuilt = append(rebuilt, map[string]any{
		"role":    "system",
		"content": "以下是被压缩的更早对话摘要：\n\n" + summary,
	})
	for _, unit := range tailUnits {
		for _, message := range unit.messages {
			rebuilt = append(rebuilt, cloneMessage(message))
		}
	}

	detail := fmt.Sprintf("condense: %d→%d msgs, ~%d→~%d tokens, %s",
		len(messages), len(rebuilt), beforeTokens, EstimateHistoryTokens(rebuilt),
		ctxcondense.DescribeCondenseResult(result))
	if dropped > 0 {
		detail += fmt.Sprintf(", dropped_orphan_tool=%d", dropped)
	}

	return agent.HistoryCompact{
		Messages: rebuilt,
		Changed:  true,
		Detail:   detail,
	}
}

// ---------- 消息单元 ----------

// historyUnit 是一条消息或一组不可拆分的消息（assistant.tool_calls + tool 结果）。
type historyUnit struct {
	messages []map[string]any
}

// splitHistoryUnits 把消息切成单元。
//
// 返回的 dropped 是**没有对应 tool_calls 的 tool 消息**数量。
// 这类消息在 OpenAI 协议里非法（tool 必须紧跟对应调用），历史截断时
// 可能出现；压缩是修掉它的机会，而不是把它原样带进下一次请求。
func splitHistoryUnits(messages []map[string]any) (units []historyUnit, dropped int) {
	for i := 0; i < len(messages); {
		message := messages[i]
		role := messageRole(message)
		if role == "tool" {
			dropped++
			i++
			continue
		}
		unit := historyUnit{messages: []map[string]any{message}}
		i++
		if role == "assistant" && hasToolCalls(message) {
			ids := toolCallIDs(message)
			for i < len(messages) && messageRole(messages[i]) == "tool" {
				if id := toolCallID(messages[i]); id != "" && !ids[id] {
					// 不属于这个调用的结果：让它成为孤立 tool，下面再丢。
					break
				}
				unit.messages = append(unit.messages, messages[i])
				i++
			}
			if len(unit.messages)-1 < len(ids) {
				// 调用没有全部拿到结果：整个单元不能进请求。
				dropped += len(unit.messages)
				continue
			}
		}
		units = append(units, unit)
	}
	return units, dropped
}

// splitTailUnits 保留最后 keepMessages 条消息（以完整单元为界）。
//
// 单元不会被切开：尾部可以从 assistant.tool_calls 开始，但绝不会从
// 半截的 tool 结果开始。
func splitTailUnits(units []historyUnit, keepMessages int) (head, tail []historyUnit) {
	if keepMessages <= 0 {
		keepMessages = ctxcondense.DefaultKeepTail
	}
	split := len(units)
	remaining := keepMessages
	for split > 0 {
		size := len(units[split-1].messages)
		if remaining <= 0 {
			break
		}
		remaining -= size
		split--
	}
	return units[:split], units[split:]
}

// renderUnits 把单元渲染成摘要输入。
//
// 工具调用要显式写成文本，否则摘要模型只看到 assistant 的空白 content，
// 会以为那一轮什么都没发生。
func renderUnits(units []historyUnit) []ctxcondense.CondenseMessage {
	out := make([]ctxcondense.CondenseMessage, 0, len(units))
	for _, unit := range units {
		for _, message := range unit.messages {
			role := messageRole(message)
			content := messageContent(message)
			if role == "assistant" && hasToolCalls(message) {
				call := describeToolCalls(message)
				if content == "" {
					content = call
				} else {
					content += "\n" + call
				}
			}
			if role == "tool" && content != "" {
				content = "[工具结果] " + content
			}
			if strings.TrimSpace(content) == "" {
				continue
			}
			out = append(out, ctxcondense.CondenseMessage{Role: role, Content: content})
		}
	}
	return out
}

// ---------- 形状辅助 ----------

func messageRole(message map[string]any) string {
	role, _ := message["role"].(string)
	return role
}

// hasToolCalls 判断 assistant 消息是否带工具调用。
func hasToolCalls(message map[string]any) bool {
	calls, ok := message["tool_calls"].([]any)
	return ok && len(calls) > 0
}

// toolCallIDs 收集一条 assistant 消息里的全部调用 id。
func toolCallIDs(message map[string]any) map[string]bool {
	ids := map[string]bool{}
	calls, _ := message["tool_calls"].([]any)
	for _, raw := range calls {
		call, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if id, ok := call["id"].(string); ok && id != "" {
			ids[id] = true
		}
	}
	return ids
}

func toolCallID(message map[string]any) string {
	id, _ := message["tool_call_id"].(string)
	return id
}

// describeToolCalls 把调用渲染成一行（名字 + 参数）。
func describeToolCalls(message map[string]any) string {
	calls, _ := message["tool_calls"].([]any)
	parts := make([]string, 0, len(calls))
	for _, raw := range calls {
		call, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		function, _ := call["function"].(map[string]any)
		name, _ := function["name"].(string)
		args, _ := function["arguments"].(string)
		if args == "" {
			parts = append(parts, "调用工具 "+name)
			continue
		}
		parts = append(parts, "调用工具 "+name+"("+args+")")
	}
	return strings.Join(parts, "; ")
}

// cloneMessage 浅拷贝一条消息（保留 tool_calls / tool_call_id 等全部键）。
func cloneMessage(message map[string]any) map[string]any {
	out := make(map[string]any, len(message))
	for key, value := range message {
		out[key] = value
	}
	return out
}

// ---------- token 估算 ----------

// EstimateHistoryTokens 估算消息列表的 token 数。
//
// 不引入 tokenizer：这里只需要一个**单调、量级正确**的判据。
// ASCII 约 4 字符/token，非 ASCII（中文等）约 1 字符/token；
// 每条消息再加固定开销。误差由条数硬上限兜底。
func EstimateHistoryTokens(messages []map[string]any) int {
	total := 0
	for _, message := range messages {
		total += messageOverheadTokens
		total += estimateTextTokens(messageContent(message))
		if calls, ok := message["tool_calls"]; ok {
			if raw, err := json.Marshal(calls); err == nil {
				total += estimateTextTokens(string(raw))
			}
		}
	}
	return total
}

func estimateTextTokens(text string) int {
	ascii, wide := 0, 0
	for _, r := range text {
		if r < 128 {
			ascii++
		} else {
			wide++
		}
	}
	tokens := ascii / 4
	if ascii%4 != 0 {
		tokens++
	}
	return tokens + wide
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if limit <= 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// messageContent 取消息正文。
//
// 工具轮（`tool`）与 assistant 轮的 content 都是字符串；但历史里可能混入
// 结构化内容（多段 content 数组），这里把它们拼成纯文本——压缩器只认文本。
func messageContent(message map[string]any) string {
	switch typed := message["content"].(type) {
	case string:
		return strings.TrimSpace(typed)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, part := range typed {
			switch item := part.(type) {
			case string:
				parts = append(parts, item)
			case map[string]any:
				if text, ok := item["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return ""
}
