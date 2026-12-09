package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
)

// 提炼的默认限制。对应 distill.py:15-17。
const (
	// DistillMaxTokens 是提炼调用的输出上限。
	DistillMaxTokens = 400
	// DistillMaxItems 是单次提炼的候选数上限。
	//
	// 3 个：一轮对话里值得长期记住的事实通常就那么几条，
	// 多出来的基本是牵强附会。
	DistillMaxItems = 3
	// MaxCandidateConfidence 是候选置信度的上限。
	//
	// 30：深挖出来的候选只是**候选**，最终要不要记由冲突机制与用户确认决定。
	// 给它高置信度会让自动写入的阈值形同虚设。
	MaxCandidateConfidence = 30
)

// DistillSystemPrompt 是提炼候选的核心提示词。对应 _SYSTEM_PROMPT。
//
// 关键约束：
//   - 只回 JSON 数组，不要解释与代码围栏
//   - 四项：slot / key / value / confidence
//   - **只记跨会话有价值的东西**：稳定偏好、身份、决策、长期事实
//   - **绝不记**：临时闲聊、密钥凭据、关于助手自身的信息
//   - 没有可记的回复 `[]`
const DistillSystemPrompt = `You extract durable user facts from a conversation turn. ` +
	`Reply with a JSON array ONLY (no commentary, no code fences). ` +
	`Each item: {"slot": one of identity|preference|decision|fact, ` +
	`"key": short snake_case key, "value": the fact in the user's language, ` +
	`"confidence": integer 0-100}. ` +
	`Only include facts worth remembering across sessions (stable preferences, ` +
	`identities, decisions, long-term facts). Never include transient chatter, ` +
	`secrets, credentials, or anything about the assistant itself. ` +
	`If there is nothing worth remembering, reply with [].`

// 候选字段的长度上限。对应 parse_candidates 里的截断。
const (
	maxCandidateKeyLength   = 255
	maxCandidateValueLength = 2000
	// DistillTranscriptMaxChars 是喂给模型的转录字符上限。
	DistillTranscriptMaxChars = 4000
	// distillChatTranscriptMaxChars 是实际传给 chat 的字符上限。
	distillChatTranscriptMaxChars = 6000
)

// Candidate 是一条提炼出来的候选记忆。对应 Candidate。
type Candidate struct {
	Slot       string
	Key        string
	Value      string
	Confidence int
}

// Dict 转成对外字典。
func (c Candidate) Dict() map[string]any {
	return map[string]any{
		"slot":       c.Slot,
		"key":        c.Key,
		"value":      c.Value,
		"confidence": c.Confidence,
	}
}

// stripFences 去掉 markdown 代码围栏。
//
// 对应 _strip_fences。**即使提示词明确说了「不要代码围栏」也要处理**：
// 模型的服从性不稳定，去掉总比解析失败好。
func stripFences(raw string) string {
	text := strings.TrimSpace(raw)
	if !strings.HasPrefix(text, "```") {
		return text
	}

	// 去掉开头的 ```lang
	if index := strings.Index(text, "\n"); index >= 0 {
		firstLine := text[:index]
		if strings.HasPrefix(firstLine, "```") {
			text = text[index+1:]
		}
	} else {
		// 单行 ```json[...]``` 形式
		if index := strings.Index(text[3:], " "); index >= 0 {
			text = text[3+index+1:]
		}
	}

	// 去掉结尾的 ```
	if trimmed := strings.TrimSpace(text); strings.HasSuffix(trimmed, "```") {
		text = strings.TrimSuffix(trimmed, "```")
	}
	return strings.TrimSpace(text)
}

// ParseCandidates 解析模型返回的候选列表。
//
// 对应 parse_candidates。五道过滤（顺序即实现顺序）：
//  1. 去掉代码围栏
//  2. 只取第一个 `[` 到最后一个 `]` 之间的内容——模型常在前言后语里
//     夹着解释，JSON 解析器见到那些会失败
//  3. JSON 解析失败 → 返回空列表（不报错：模型输出不可靠是常态）
//  4. 逐项校验：slot 必须合法、key 与 value 非空
//  5. 长度与置信度夹取，取够 maxItems 就停
func ParseCandidates(raw string, maxItems int) []Candidate {
	if maxItems <= 0 {
		maxItems = DistillMaxItems
	}

	text := stripFences(raw)
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start < 0 || end <= start {
		return []Candidate{}
	}

	var payload []any
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		slog.Info("提炼输出不是合法 JSON，跳过")
		return []Candidate{}
	}

	out := make([]Candidate, 0, maxItems)
	for _, item := range payload {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}

		slot := strings.ToLower(strings.TrimSpace(fmt.Sprint(object["slot"])))
		key := strings.TrimSpace(fmt.Sprint(object["key"]))
		value := strings.TrimSpace(fmt.Sprint(object["value"]))

		// slot 必须合法、key 与 value 非空
		if !IsValidSlot(slot) || key == "" || value == "" {
			continue
		}
		// "<nil>" 是 fmt.Sprint(nil) 的产物
		if key == "<nil>" || value == "<nil>" {
			continue
		}

		confidence := toInt64Value(object["confidence"])
		if confidence < 0 {
			confidence = 0
		}
		if confidence > MaxCandidateConfidence {
			confidence = MaxCandidateConfidence
		}

		out = append(out, Candidate{
			Slot:       slot,
			Key:        truncateString(key, maxCandidateKeyLength),
			Value:      truncateString(value, maxCandidateValueLength),
			Confidence: int(confidence),
		})
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

// truncateString 按 rune 截断字符串。
func truncateString(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes])
}

// RenderTranscript 把消息列表渲染成提炼用的转录。
//
// 对应 render_transcript。**取尾部而不是头部**：
// 最近的对话才是这轮要提炼的对象，截掉头比截掉尾更合理。
// （摘要生成那边取的是尾部的前 12000 字符，两者方向不同——
// 摘要要看全貌，提炼只看最近说了什么。）
func RenderTranscript(messages []map[string]any, maxChars int) string {
	if maxChars <= 0 {
		maxChars = DistillTranscriptMaxChars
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
		return string(runes[len(runes)-maxChars:])
	}
	return text
}

// DistillOptions 是提炼调用的参数。
type DistillOptions struct {
	Chat      ChatFunc
	Model     string
	MaxItems  int
	MaxTokens int
}

// DistillResult 是一次提炼的结果。
type DistillResult struct {
	Candidates   []Candidate
	InputTokens  int64
	OutputTokens int64
}

// DistillCandidates 调用 LLM 提炼候选记忆。
//
// 对应 distill_candidates。**所有失败路径都返回空候选与零 token**，
// 不返回错误：提炼是「顺便做的事」，它失败不该影响主对话的回复。
func DistillCandidates(ctx context.Context, transcript string, opts DistillOptions) DistillResult {
	empty := DistillResult{Candidates: []Candidate{}}

	if opts.Chat == nil || strings.TrimSpace(transcript) == "" {
		return empty
	}

	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = DistillMaxItems
	}
	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DistillMaxTokens
	}

	// 转录再截一次：render 用的是 4000，这里放宽到 6000，
	// 但调用方也可能直接传更长的文本进来
	input := truncateString(strings.TrimSpace(transcript), distillChatTranscriptMaxChars)

	response, err := opts.Chat(ctx, ChatRequest{
		Messages: []map[string]string{
			{"role": "system", "content": DistillSystemPrompt},
			{"role": "user", "content": input},
		},
		Model:     opts.Model,
		MaxTokens: maxTokens,
	})
	if err != nil {
		slog.Info("提炼调用失败", "err", truncateString(err.Error(), 160))
		return empty
	}

	return DistillResult{
		Candidates:   ParseCandidates(response.Content, maxItems),
		InputTokens:  response.InputTokens,
		OutputTokens: response.OutputTokens,
	}
}
