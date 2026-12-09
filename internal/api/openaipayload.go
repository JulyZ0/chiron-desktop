package api

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// OpenAI 兼容接口的常量。对应 api/openai_compat.py:18-22。
const (
	// OpenAIMaxTotalChars 是请求消息总字符数的上限。
	//
	// **2000000**：这个接口收的是原始消息文本，没有工具调用的
	// 参数结构化。两百万字符已经远超任何模型的上下文窗口，
	// 而上限的意义是防住「一次上传整个代码库」这类误用。
	OpenAIMaxTotalChars = 2_000_000
	// OpenAIMaxOutputTokens 是输出 token 的上限。
	OpenAIMaxOutputTokens = 8192
	// OpenAICompletionIDPrefix 是补全 ID 的前缀。
	OpenAICompletionIDPrefix = "chatcmpl-"
	// OpenAISessionPrefix 是派生会话 ID 的前缀。
	OpenAISessionPrefix = "compat-"
	// OpenAISessionDigestChars 是派生会话 ID 的摘要长度。
	//
	// **16 个十六进制字符 = 64 位**：会话 ID 只需要在单个部署里
	// 不碰撞，64 位足够。它还要短到能放进 URL 与日志。
	OpenAISessionDigestChars = 16
	// OpenAISessionFirstUserChars 参与摘要的首条用户消息长度。
	//
	// **2000**：这是个刻意的截断。一个很长的首条消息（比如一篇
	// 文章）微改一个字不该让会话分裂成两个——用户会看到两段
	// 独立的历史。
	OpenAISessionFirstUserChars = 2000
)

// OpenAIAllowedFinishReasons 是合法的 finish_reason。
var OpenAIAllowedFinishReasons = map[string]struct{}{
	"stop": {}, "length": {}, "content_filter": {}, "tool_calls": {},
}

// ---------- ID 与归一 ----------

// NewOpenAICompletionID 生成一个补全 ID。
//
// 对应 `_completion_id`。**`chatcmpl-` + 32 位十六进制**：
// 这个格式与 OpenAI 官方一致，客户端可能靠前缀识别它。
func NewOpenAICompletionID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("openai compat: 生成补全 ID: %w", err)
	}
	return OpenAICompletionIDPrefix + hex.EncodeToString(buffer), nil
}

// NormalizeOpenAIFinishReason 归一 finish_reason。
//
// 对应 `_finish_reason`。**未知值一律当 `stop`**：
//
//	空串            → stop
//	在四个合法值里  → 原样
//	**其他**        → stop
//
// 兜底成 `stop` 而不是报错：客户端看到 `stop` 会认为生成正常
// 完成，而一个 500 会让它重试——重试一个已经成功生成的请求
// 只是浪费。
//
// 四个合法值是 OpenAI 协议里客户端会理解的：`stop`（自然结束）、
// `length`（达到长度上限）、`content_filter`（被过滤）、
// `tool_calls`（要调工具）。
func NormalizeOpenAIFinishReason(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "stop"
	}
	if _, allowed := OpenAIAllowedFinishReasons[value]; allowed {
		return value
	}
	return "stop"
}

// ---------- 用量块 ----------

// BuildOpenAIUsageBlock 构造一个用量块。
//
// 对应 `_usage_block`。**四个字段，一处容易误解**：
//
//	`total_tokens` = input + output，**不含 cached**
//
// `prompt_tokens_details.cached_tokens` 是 `prompt_tokens` 的
// **细分**而不是额外加项——cached 的 token 已经算在 input 里了。
// 把 cached 再加一遍会让总量偏大，而用户按 total 计费。
func BuildOpenAIUsageBlock(inputTokens, outputTokens, cachedTokens int) map[string]any {
	return map[string]any{
		"prompt_tokens":     inputTokens,
		"completion_tokens": outputTokens,
		"total_tokens":      inputTokens + outputTokens,
		"prompt_tokens_details": map[string]any{
			"cached_tokens": cachedTokens,
		},
	}
}

// ---------- 请求转换 ----------

// OpenAIChatMessageIn 是一条输入消息。
type OpenAIChatMessageIn struct {
	Role    string
	Content string
}

// BuildOpenAIMessages 把请求消息转成内部格式。
//
// 对应 `_to_messages`。**两处归一**：
//
//	role    → 原样（不校验，让下游报错）
//	content → **nil 变空串**
//
// content 的 nil 变空串：OpenAI 协议允许 assistant 消息只有
// `tool_calls` 而没有 content。把它转成空串让下游的字符串处理
// 不必到处判空。
func BuildOpenAIMessages(messages []OpenAIChatMessageIn) []map[string]any {
	out := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		out = append(out, map[string]any{
			"role":    message.Role,
			"content": message.Content,
		})
	}
	return out
}

// CountOpenAITotalChars 统计请求的总字符数。
//
// 对应日志里的 `sum(len(m.content or "") for m in body.messages)`。
// **按字符而不是字节**：中文一个字符三字节，按字节算会让同样
// 长度的中文请求看起来很可疑。
func CountOpenAITotalChars(messages []OpenAIChatMessageIn) int {
	total := 0
	for _, message := range messages {
		total += len([]rune(message.Content))
	}
	return total
}

// ExceedsOpenAITotalChars 判断请求是否超出字符上限。
func ExceedsOpenAITotalChars(messages []OpenAIChatMessageIn) bool {
	return CountOpenAITotalChars(messages) > OpenAIMaxTotalChars
}

// ---------- 会话派生 ----------

// DeriveOpenAISessionID 从消息与模型派生一个会话 ID。
//
// 对应 `_session_id_for`。**四步**：
//
//  1. 找**第一条 `role == "user"`** 消息的 content
//  2. 没有就返回空串（**不生成会话**）
//  3. `SHA1(model + "\n" + firstUser[:2000])`
//  4. 取前 16 个十六进制字符，加 `compat-` 前缀
//
// 这个接口是**无状态**的（客户端每次发完整历史），但下游需要
// 会话 ID 才能把记忆与审计归到一起。用「模型 + 首条用户消息」
// 派生是唯一稳定的锚点：后续轮次的历史会变，首条不会。
//
// **`[:2000]` 的截断是刻意的**：一个很长的首条消息微改一个字
// 不该让会话分裂。而那 2000 字符已经足够区分不同的对话。
//
// **没有 user 消息 → 空串**而不是随便生成一个：无锚点的会话
// 聚合没有意义，它会把所有无 user 消息的请求混成一个。
func DeriveOpenAISessionID(messages []OpenAIChatMessageIn, model string) string {
	firstUser := ""
	for _, message := range messages {
		if message.Role != "user" {
			continue
		}
		firstUser = message.Content
		break
	}
	if firstUser == "" {
		return ""
	}

	runes := []rune(firstUser)
	if len(runes) > OpenAISessionFirstUserChars {
		firstUser = string(runes[:OpenAISessionFirstUserChars])
	}

	digest := sha1.Sum([]byte(model + "\n" + firstUser))
	encoded := hex.EncodeToString(digest[:])
	return OpenAISessionPrefix + encoded[:OpenAISessionDigestChars]
}

// ---------- SSE 帧 ----------

// EncodeOpenAISSE 把一个载荷编码成 SSE 帧。
//
// 对应 `_sse`。**格式是 `data: ` + JSON + `\n\n`**：
//
//   - `data: ` 前缀是 SSE 协议的字段名
//   - **结尾两个换行**是事件分隔符。少一个会让客户端卡在
//     「等这一帧结束」的状态，直到连接超时
//
// JSON 编码**不转义非 ASCII**（对应 `ensure_ascii=False`）：
// 中文按 UTF-8 原样发送，让帧更短也让调试时能直接读。
func EncodeOpenAISSE(payload map[string]any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("openai compat: 编码 SSE 帧: %w", err)
	}
	out := make([]byte, 0, len(encoded)+8)
	out = append(out, "data: "...)
	out = append(out, encoded...)
	out = append(out, "\n\n"...)
	return out, nil
}

// EncodeOpenAISSEDone 返回流的结束标记。
//
// OpenAI 的流以一个 `data: [DONE]` 帧结束。**它不是 JSON**——
// 客户端用字面量比较来识别。
func EncodeOpenAISSEDone() []byte {
	return []byte("data: [DONE]\n\n")
}

// OpenAIDeltaInput 是一个增量帧的输入。
type OpenAIDeltaInput struct {
	CompletionID string
	Created      int64
	Model        string
	Delta        map[string]any
	// FinishReason 为空表示流未结束。
	FinishReason string
	// Usage 非 nil 时**该帧不带 choices**。
	Usage map[string]any
}

// BuildOpenAIStreamFrame 构造一个流式帧的载荷。
//
// 对应 `_stream` 里的 `_frame`。**一处分支是关键**：
//
//	Usage 非 nil → `choices: []`（**空数组**）
//	否则         → 一个 delta 条目
//
// 这是 OpenAI 的用量上报约定：**最后一个帧只带 usage，choices
// 为空**。把 delta 也塞进去会让客户端把 usage 帧当成一次内容
// 更新，多渲染一个空块。
//
// `logprobs` 固定为 nil：协议里有这个字段但本实现不产出。
// 省略字段比显式 null 更容易被某些客户端拒绝，所以写上。
func BuildOpenAIStreamFrame(input OpenAIDeltaInput) map[string]any {
	model := input.Model

	var choices []any
	if input.Usage != nil {
		choices = []any{}
	} else {
		finish := input.FinishReason
		var finishValue any
		if finish != "" {
			finishValue = NormalizeOpenAIFinishReason(finish)
		}
		choices = []any{map[string]any{
			"index":         0,
			"delta":         input.Delta,
			"finish_reason": finishValue,
			"logprobs":      nil,
		}}
	}

	payload := map[string]any{
		"id":      input.CompletionID,
		"object":  "chat.completion.chunk",
		"created": input.Created,
		"model":   model,
		"choices": choices,
	}
	if input.Usage != nil {
		payload["usage"] = input.Usage
	}
	return payload
}

// BuildOpenAICompletionBody 构造非流式的完整响应体。
//
// 对应 `_complete` 里构造的响应。**五个顶层字段**。
func BuildOpenAICompletionBody(completionID string, created int64, model,
	content, finishReason string, usage map[string]any) map[string]any {

	finished := NormalizeOpenAIFinishReason(finishReason)
	body := map[string]any{
		"id":      completionID,
		"object":  "chat.completion",
		"created": created,
		"model":   model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": finished,
			"logprobs":      nil,
		}},
	}
	if usage != nil {
		body["usage"] = usage
	}
	return body
}

// BuildOpenAIErrorBody 构造一个错误响应体。
//
// 对应 `_error`。**三维错误**：`message` 给人看，`type` 给
// SDK 分类，`code` 给程序判断。三者缺一都会让客户端的错误
// 处理退化。
func BuildOpenAIErrorBody(message, errType, code string) map[string]any {
	return map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    errType,
			"code":    code,
		},
	}
}

// OpenAICreatedNow 返回当前的 Unix 秒。
//
// 对应 `int(time.time())`。单独抽出来是为了让测试能固定它。
func OpenAICreatedNow() int64 {
	return time.Now().Unix()
}

// ---------- 描述 ----------

// DescribeOpenAIStreamFrame 返回流式帧的一行描述。
func DescribeOpenAIStreamFrame(payload map[string]any) string {
	choices, _ := payload["choices"].([]any)
	object, _ := payload["object"].(string)
	suffix := ""
	if usage, exists := payload["usage"]; exists && usage != nil {
		suffix = " (usage)"
	}
	return fmt.Sprintf("openai frame: %s, %d choice(s)%s", object, len(choices), suffix)
}

// DescribeOpenAIMessages 返回消息列表的一行描述。
//
// **不含内容**：消息里是用户的对话。
func DescribeOpenAIMessages(messages []OpenAIChatMessageIn) string {
	if len(messages) == 0 {
		return "openai messages: none"
	}
	roles := make([]string, 0, len(messages))
	for _, message := range messages {
		if message.Role == "" {
			roles = append(roles, "<empty>")
			continue
		}
		roles = append(roles, message.Role)
	}
	return fmt.Sprintf("openai messages: %d total, %d chars [%s]",
		len(messages), CountOpenAITotalChars(messages), strings.Join(roles, ", "))
}
