package memory

import (
	"context"
	"fmt"
	"strings"
)

// 摘要生成的默认限制。对应 summariser.py:12-13。
const (
	// DefaultMaxTokens 是摘要的输出 token 上限。
	DefaultMaxTokens = 700
	// DefaultMaxInputChars 是喂给模型的转录字符上限。
	DefaultMaxInputChars = 12000
)

// SummarySystemPrompt 是摘要生成的核心提示词。
// 对应 _SYSTEM_PROMPT，逐句对照：
//
//	保留：实际做出的决策、关于用户或工作确立的事实、
//	     文件/URL/标识符字符串原文、未解决的问题
//	丢弃：问候、闲聊、复述的指令、工具调用的流水账
//	格式：用户自己的语言的平实散文，2-6 行，无前言、无 markdown、无标题
//	无内容：恰好回复 NONE
//
// 用英文写提示词是源实现的选择，这里保持一致——
// 同一份提示词换语言会改变模型的行为，而行为需要可复现。
const SummarySystemPrompt = "You consolidate a window of a conversation into durable session memory. " +
	"Write a short summary that a different assistant will rely on weeks later. " +
	"Keep: decisions actually taken, facts established about the user or the work, " +
	"file/URL/identifier strings verbatim, unresolved questions. " +
	"Drop: greetings, small talk, restated instructions, and the play-by-play of " +
	"tool calls. " +
	"Reply with plain prose in the user's own language, 2-6 lines, no preamble, " +
	"no markdown fences, no headings. " +
	"If the window contains nothing worth remembering, reply with exactly NONE."

// emptyAnswers 是模型表示「没有内容」的各种说法。
//
// 模型不一定恰好回 NONE——有时回 N/A 或 "(no content)"。
// 不认这些变体的话，它们会被当成有效摘要存进去。
var emptyAnswers = map[string]struct{}{
	"none":         {},
	"n/a":          {},
	"no content":   {},
	"(no content)": {},
}

// ErrNothingWorthRemembering 表示这段对话没有值得长期记忆的内容。
//
// 对应 NothingWorthRememberingError。是一个**正常的结果**而不是故障：
// 调用方据此跳过写入，而不是记下一条空摘要。
var ErrNothingWorthRemembering = fmt.Errorf("memory: 该巩固窗口没有值得长期记忆的内容")

// IsEmptyAnswer 判断模型回答是否表示「没有内容」。
//
// 对应 _is_empty_answer。归一化三步：去空白、转小写、去掉尾部的点号
// （中英文都要去——模型可能回 "NONE。" 或 "NONE."）。
func IsEmptyAnswer(text string) bool {
	normalized := strings.ToLower(strings.TrimSpace(text))
	normalized = strings.TrimRight(normalized, ".。")
	_, empty := emptyAnswers[normalized]
	return empty
}

// RenderConversation 把消息列表渲染成转录文本。
//
// 对应 render_conversation。三处过滤：
//   - 只取 user 与 assistant（system 提示词、工具结果都不算对话内容）
//   - 跳过空内容
//   - 截断到 maxChars
//
// **按 rune 截断**：源实现用 `text[:max_chars]` 切的是字符，
// Go 的切片切字节，中文会被切碎。
func RenderConversation(messages []map[string]any, maxChars int) string {
	if maxChars <= 0 {
		maxChars = DefaultMaxInputChars
	}

	lines := make([]string, 0, len(messages))
	for _, message := range messages {
		role, _ := message["role"].(string)
		if role != "user" && role != "assistant" {
			continue
		}
		content := strings.TrimSpace(fmt.Sprint(message["content"]))
		if content == "" || content == "<nil>" {
			continue
		}
		lines = append(lines, "["+role+"] "+content)
	}

	text := strings.Join(lines, "\n")
	runes := []rune(text)
	if len(runes) > maxChars {
		return string(runes[:maxChars])
	}
	return text
}

// ChatRequest 是一次 LLM 调用的请求。
type ChatRequest struct {
	Messages    []map[string]string
	Model       string
	TenantID    int64
	MaxTokens   int
	Temperature float64
}

// ChatResponse 是一次 LLM 调用的响应。
type ChatResponse struct {
	Content      string
	FinishReason string
	Message      string
	InputTokens  int64
	OutputTokens int64
}

// ChatFunc 是 LLM 调用的抽象。
//
// 用函数而不是接口：摘要模块只需要「发一次对话」这一个能力，
// 定义接口会强迫调用方为它实现一个类型。
type ChatFunc func(ctx context.Context, request ChatRequest) (ChatResponse, error)

// SummariseOptions 是摘要生成的参数。
type SummariseOptions struct {
	Chat          ChatFunc
	Model         string
	TenantID      int64
	MaxInputChars int
	MaxTokens     int
}

// SummariseMessages 用 LLM 生成一段对话的摘要。
//
// 对应 summarise_messages。**所有失败路径都返回空串而不是错误**，
// 除了「模型判定无内容」：
//   - Chat 未配置 → ""
//   - 转录为空 → ""
//   - 调用失败 → ""（退回抽取式摘要，不影响写入）
//   - finish_reason 是 error → ""
//   - 内容为空 → ""
//   - 判定无内容 → ErrNothingWorthRemembering
//
// 前五种是「这次没生成出来」，调用方应该继续用抽取式摘要；
// 最后一种是「确实没有值得记的」，调用方应该跳过写入。
// 两者混在一起会让「模型挂掉」表现为「这段对话没价值」。
func SummariseMessages(ctx context.Context, messages []map[string]any, opts SummariseOptions) (string, error) {
	if opts.Chat == nil {
		return "", nil
	}

	maxInput := opts.MaxInputChars
	if maxInput <= 0 {
		maxInput = DefaultMaxInputChars
	}
	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultMaxTokens
	}

	transcript := RenderConversation(messages, maxInput)
	if strings.TrimSpace(transcript) == "" {
		return "", nil
	}

	response, err := opts.Chat(ctx, ChatRequest{
		Messages: []map[string]string{
			{"role": "system", "content": SummarySystemPrompt},
			{"role": "user", "content": transcript},
		},
		Model:     opts.Model,
		TenantID:  opts.TenantID,
		MaxTokens: maxTokens,
		// 温度 0.1：摘要要稳定可复现，不需要创造性
		Temperature: 0.1,
	})
	if err != nil {
		return "", nil
	}

	if response.FinishReason == "error" {
		return "", nil
	}

	content := strings.TrimSpace(response.Content)
	if content == "" {
		return "", nil
	}
	if IsEmptyAnswer(content) {
		return "", ErrNothingWorthRemembering
	}
	return content, nil
}

// SummariserConfig 是构造摘要器的配置。
type SummariserConfig struct {
	Chat          ChatFunc
	Model         string
	TenantID      int64
	MaxInputChars int
	MaxTokens     int
	// Enabled 为 false 时摘要器直接返回空串。
	Enabled bool
	// FallbackModel 在 Model 为空时使用。
	FallbackModel string
}

// BuildSummariser 返回一个可直接调用的摘要函数。
//
// 对应 build_summariser。模型选择的优先级：显式传入 > 摘要器专用 > 默认。
//
// Enabled 的检查放在这里而不是 SummariseMessages 里：
// 那是「这个部署开不开摘要」的策略，属于装配层。
func BuildSummariser(config SummariserConfig) func(ctx context.Context, messages []map[string]any, tenantID int64) (string, error) {
	model := strings.TrimSpace(config.Model)
	if model == "" {
		model = strings.TrimSpace(config.FallbackModel)
	}

	maxInput := config.MaxInputChars
	if maxInput <= 0 {
		maxInput = DefaultMaxInputChars
	}
	maxTokens := config.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultMaxTokens
	}

	return func(ctx context.Context, messages []map[string]any, tenantID int64) (string, error) {
		if !config.Enabled {
			return "", nil
		}
		useTenant := tenantID
		if useTenant == 0 {
			useTenant = config.TenantID
		}
		return SummariseMessages(ctx, messages, SummariseOptions{
			Chat:          config.Chat,
			Model:         model,
			TenantID:      useTenant,
			MaxInputChars: maxInput,
			MaxTokens:     maxTokens,
		})
	}
}
