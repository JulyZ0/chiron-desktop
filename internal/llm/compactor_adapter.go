package llm

import (
	"context"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	ctxcondense "github.com/JulyZ0/chiron-desktop/internal/context"
)

// 把 `internal/context` 的历史压缩包成 `agent.Compactor`。
//
// 分工：`internal/context` 负责"怎么压"（切尾、渲染、摘要、退化到抽取式），
// 本适配器只负责**形状转换**（消息 ↔ CondenseMessage）与**失败语义**。

// ContextCompactorOptions 是适配器的固定参数。
type ContextCompactorOptions struct {
	// KeepTail 是保留的尾部消息数（<=0 用 context 包的默认值）。
	KeepTail int
	// MinMessages 是触发压缩的消息数下限（<=0 用 context.MinCompressibleMessages）。
	//
	// 为什么要有这个门槛：历史只有两三条时压缩没有收益——摘要可能比原文还长，
	// 而且会白白花一次模型调用。
	MinMessages int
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

	minMessages := c.opts.MinMessages
	if minMessages <= 0 {
		minMessages = ctxcondense.MinCompressibleMessages
	}
	if len(messages) < minMessages {
		return agent.HistoryCompact{}
	}
	// 压缩会调模型；上层已经取消时不要再发请求。
	if err := ctx.Err(); err != nil {
		return agent.HistoryCompact{}
	}

	condensed := make([]ctxcondense.CondenseMessage, 0, len(messages))
	for _, message := range messages {
		role, _ := message["role"].(string)
		content := messageContent(message)
		if content == "" {
			continue
		}
		condensed = append(condensed, ctxcondense.CondenseMessage{Role: role, Content: content})
	}

	result := ctxcondense.CondenseMessages(ctxcondense.CondenseRequest{
		Messages: condensed,
		KeepTail: c.opts.KeepTail,
	}, c.summarize)
	if !result.Condensed {
		return agent.HistoryCompact{}
	}

	keepTail := c.opts.KeepTail
	if keepTail <= 0 {
		keepTail = ctxcondense.DefaultKeepTail
	}
	_, tail := ctxcondense.SplitHeadTail(condensed, keepTail)

	// 重建消息：**摘要作为一条 system 消息放在最前**，后面接保留的尾部原文。
	// 摘要用 system 而不是 user：它不是用户说的话，塞进 user 轮会让模型
	// 误以为用户又提了一遍需求。
	rebuilt := make([]map[string]any, 0, len(tail)+1)
	if strings.TrimSpace(result.Summary) != "" {
		rebuilt = append(rebuilt, map[string]any{
			"role":    "system",
			"content": "以下是被压缩的更早对话摘要：\n\n" + result.Summary,
		})
	}
	for _, message := range tail {
		rebuilt = append(rebuilt, map[string]any{
			"role":    message.Role,
			"content": message.Content,
		})
	}
	if len(rebuilt) == 0 {
		return agent.HistoryCompact{}
	}

	return agent.HistoryCompact{
		Messages: rebuilt,
		Changed:  true,
		Detail:   ctxcondense.DescribeCondenseResult(result),
	}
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
