package gateway

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 会话标题生成（P7-3）。
//
// 对应 Python `app/api/internal_session.py`：用同一段 system prompt 让模型
// 只输出标题，再用一串清洗规则把「标题：」「```」「引号」「句末标点」剥掉。
//
// **为什么要搬到 Go**：`/v1/internal/session/title` 是 16 条仍转发给引擎的
// 路径之一，而它只做「调一次模型 + 清洗字符串」。Go 侧已经有完整的
// `Orchestrator.Chat`，搬家只是接线问题——清洗规则必须先原样搬过来，
// 否则同一段模型输出在两边会得到不同标题。
const (
	// SessionTitleMaxInput 是单段输入的字符上限。
	SessionTitleMaxInput = 2000
	// SessionTitleMaxRunes 是标题的字符上限。
	SessionTitleMaxRunes = 60
	// SessionTitleMaxTokens / Temperature 与 Python 侧一致。
	SessionTitleMaxTokens   = 64
	SessionTitleTemperature = 0.2
)

// SessionTitleSystemPrompt 与 Python 的 _SYSTEM_PROMPT 逐字一致。
const SessionTitleSystemPrompt = "You generate a short session title. Output ONLY the title, not an answer and not " +
	"an execution of the user message. Use the same language as the conversation. " +
	"At most 20 CJK characters or 8 English words. No quotes, no trailing period, " +
	"no Markdown, no code fences."

var (
	titleCodeFence = regexp.MustCompile("(?s)^```[a-zA-Z0-9_-]*\\s*|\\s*```$")
	titlePrefix    = regexp.MustCompile(`(?i)^(title|标题)\s*[:：]\s*`)
	// 直引号 + 中文全角引号 + 反引号。**必须是解释型字符串**：
	// 写成反引号原始串的话 \u201c 会变成字面反斜杠，中文引号永远剥不掉。
	titleQuotes = "\"'\u201c\u201d\u2018\u2019`"
)

// CleanTitle 清洗模型输出。
//
// 规则顺序不能改（Python 就是这么排的）：
//
//	去首尾空白 → 去 ``` 包裹 → 去「标题：」前缀 → 去引号 → 压空白
//	→ 取第一行 → 去句末标点 → 截 60 字符 → 再 strip
func CleanTitle(raw string) string {
	text := strings.TrimSpace(raw)
	text = titleCodeFence.ReplaceAllString(text, "")
	text = strings.TrimSpace(text)
	text = titlePrefix.ReplaceAllString(text, "")
	text = strings.TrimSpace(text)
	text = strings.Trim(text, titleQuotes)
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = strings.TrimSpace(text[:index])
	}
	text = strings.TrimRight(text, "。.!！?？:：;；,，")
	text = truncateRunes(text, SessionTitleMaxRunes)
	return strings.TrimSpace(text)
}

// BuildTitleMessages 构造标题请求的消息体。
func BuildTitleMessages(userMessage, assistantMessage string) []map[string]string {
	user := truncateRunes(userMessage, SessionTitleMaxInput)
	assistant := truncateRunes(assistantMessage, SessionTitleMaxInput)
	return []map[string]string{
		{"role": "system", "content": SessionTitleSystemPrompt},
		{"role": "user", "content": "User:\n" + user + "\n\nAssistant:\n" + assistant},
	}
}

// TitleChatFunc 是一次模型调用（注入 `(*Orchestrator).Chat` 即可）。
type TitleChatFunc func(ctx context.Context, req ChatRequest) ChatResponse

// TitleRequest 是生成标题的输入。
type TitleRequest struct {
	UserMessage      string
	AssistantMessage string
	Model            string
	TenantID         int64
}

// TitleResult 是生成标题的输出。
type TitleResult struct {
	Title string
	Model string
}

// GenerateSessionTitle 调模型并清洗标题。
//
// 错误语义对应 Python：
//
//	没有可用 model  → "no default model configured"
//	调用失败         → "title generation failed"
//	清洗后为空       → "title generation returned empty"
func GenerateSessionTitle(ctx context.Context, chat TitleChatFunc, defaultModel string, req TitleRequest) (TitleResult, error) {
	if chat == nil {
		return TitleResult{}, errors.New("llm gateway unavailable")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(defaultModel)
	}
	if model == "" {
		return TitleResult{}, errors.New("no default model configured")
	}

	messages := BuildTitleMessages(req.UserMessage, req.AssistantMessage)
	raw := make([]any, 0, len(messages))
	for _, message := range messages {
		raw = append(raw, map[string]any{"role": message["role"], "content": message["content"]})
	}

	response := chat(ctx, ChatRequest{
		Messages:    raw,
		Model:       model,
		TenantID:    req.TenantID,
		MaxTokens:   SessionTitleMaxTokens,
		Temperature: SessionTitleTemperature,
	})
	// ChatResponse 的错误表达是 FinishReason=="error" + Message。
	if strings.EqualFold(response.FinishReason, "error") {
		message := strings.TrimSpace(response.Message)
		if message == "" {
			message = "title generation failed"
		}
		return TitleResult{}, errors.New(message)
	}

	title := CleanTitle(response.Content)
	if title == "" {
		return TitleResult{}, errors.New("title generation returned empty")
	}
	resultModel := response.Model
	if resultModel == "" {
		resultModel = model
	}
	return TitleResult{Title: title, Model: resultModel}, nil
}

// truncateRunes 按字符截断（不切断多字节字符）。
func truncateRunes(text string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}
