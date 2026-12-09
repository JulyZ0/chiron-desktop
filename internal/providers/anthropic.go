package providers

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// AnthropicMaxOutputTokens 是未指定 max_tokens 时的默认值。
//
// 对应 anthropic.py:16 的 ANTHROPIC_MAX_OUTPUT_TOKENS。Anthropic 的
// max_tokens 是**必填**字段（不像 OpenAI 可以省略），所以必须有默认值。
const AnthropicMaxOutputTokens = 64000

// truncatedInputPreview 是占位符里保留的原始字符数。
const truncatedInputPreview = 2000

// warnedTruncatedLimit 是「已警告过的调用 ID」缓存上限。
//
// 对应 _WARNED_TRUNCATED_LIMIT。256：够覆盖一次会话里的历史回放，
// 再大就是纯占内存。
const warnedTruncatedLimit = 256

var (
	warnedMu        sync.Mutex
	warnedTruncated = map[string]struct{}{}
)

// warnOnceFor 判断这个调用 ID 是否还没警告过。
//
// 对应 _warn_once_for。到上限时整体清空而不是 LRU 淘汰：
// 这个缓存只用于抑制重复日志，清空后最坏是多打几条。
func warnOnceFor(callID string) bool {
	if callID == "" {
		return false
	}
	warnedMu.Lock()
	defer warnedMu.Unlock()

	if _, seen := warnedTruncated[callID]; seen {
		return false
	}
	if len(warnedTruncated) >= warnedTruncatedLimit {
		warnedTruncated = map[string]struct{}{}
	}
	warnedTruncated[callID] = struct{}{}
	return true
}

// ResetTruncatedWarnings 清空警告缓存。测试用。
func ResetTruncatedWarnings() {
	warnedMu.Lock()
	warnedTruncated = map[string]struct{}{}
	warnedMu.Unlock()
}

// truncatedToolInput 为无法解析的工具参数造一个占位符。
//
// 对应 _truncated_tool_input。**不报错**是关键：历史记录里的参数可能是
// 上次被 max_tokens 截断的半截 JSON。让整个请求失败等于用户永远无法继续
// 这段对话；用占位符回放，模型能看到「那次调用没执行」并重新发起。
func truncatedToolInput(raw, callID string) map[string]any {
	if warnOnceFor(callID) {
		slog.Warn("Anthropic 历史里有非 JSON 的工具参数，用占位符回放而不是让请求失败",
			"call", callID, "chars", len(raw))
	}
	preview := raw
	if len(preview) > truncatedInputPreview {
		preview = preview[:truncatedInputPreview]
	}
	return map[string]any{
		"_raw": preview,
		"_note": "arguments were not valid JSON (truncated by max_tokens or repaired); " +
			"this call was not executed",
	}
}

// ToolArgumentsToInput 把工具的 arguments 转成 Anthropic 的 input 对象。
//
// 对应 _tool_arguments_to_input。Anthropic 要的是**已解析的对象**，
// 而 OpenAI 协议里 arguments 是 JSON 字符串。
func ToolArgumentsToInput(raw any, callID string) map[string]any {
	switch typed := raw.(type) {
	case nil:
		return map[string]any{}
	case map[string]any:
		return typed
	case string:
		if strings.TrimSpace(typed) == "" {
			return map[string]any{}
		}
		var parsed any
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			return truncatedToolInput(typed, callID)
		}
		if obj, ok := parsed.(map[string]any); ok {
			return obj
		}
		preview := typed
		if len(preview) > truncatedInputPreview {
			preview = preview[:truncatedInputPreview]
		}
		return map[string]any{"_raw": preview}
	default:
		text := fmt.Sprint(raw)
		var parsed any
		if err := json.Unmarshal([]byte(text), &parsed); err == nil {
			if obj, ok := parsed.(map[string]any); ok {
				return obj
			}
		}
		return truncatedToolInput(text, callID)
	}
}

// SchemaToInputSchema 把工具的 parameters 归一化成 input_schema。
//
// 对应 _schema_to_input_schema。解析失败时返回**宽松 schema** 而不是报错：
// 工具定义写错不该让整个请求发不出去，模型看到空 schema 仍能调用，
// 只是参数校验会松一些。
func SchemaToInputSchema(raw any, toolName string) map[string]any {
	switch typed := raw.(type) {
	case nil:
		return map[string]any{"type": "object", "properties": map[string]any{}}
	case map[string]any:
		return typed
	case string:
		if strings.TrimSpace(typed) == "" {
			return map[string]any{"type": "object", "properties": map[string]any{}}
		}
		var parsed any
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			name := toolName
			if name == "" {
				name = "<unnamed>"
			}
			slog.Warn("工具的参数 schema 不是 JSON，回落到宽松 schema", "tool", name)
			return map[string]any{"type": "object", "properties": map[string]any{}}
		}
		if obj, ok := parsed.(map[string]any); ok {
			return obj
		}
		return map[string]any{"type": "object", "properties": map[string]any{}}
	default:
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
}

// anthropicImageTypes 是 Anthropic 支持的图片 MIME。
var anthropicImageTypes = map[string]struct{}{
	"image/png": {}, "image/jpeg": {}, "image/gif": {}, "image/webp": {},
}

// AnthropicContent 把 OpenAI 风格的内容转成 Anthropic 的内容块。
//
// 对应 _anthropic_content。两边的多模态表示完全不同：
//   - OpenAI：`{"type":"image_url","image_url":{"url":"data:image/png;base64,..."}}`
//   - Anthropic：`{"type":"image","source":{"type":"base64","media_type":...,"data":...}}`
//
// 不支持的块类型直接丢弃而不是报错：前端可能带上来一些扩展块，
// 为它们让整个请求失败不值得。
func AnthropicContent(content any) any {
	text, isText := content.(string)
	if isText {
		return text
	}

	parts, ok := content.([]map[string]any)
	if !ok {
		if list, ok := content.([]any); ok {
			for _, item := range list {
				if block, ok := item.(map[string]any); ok {
					parts = append(parts, block)
				}
			}
		}
	}

	var blocks []map[string]any
	for _, part := range parts {
		switch part["type"] {
		case "text":
			blocks = append(blocks, map[string]any{
				"type": "text",
				"text": fmt.Sprint(part["text"]),
			})
		case "image_url":
			imageURL, _ := part["image_url"].(map[string]any)
			url := fmt.Sprint(imageURL["url"])
			mediaType, data := parseDataURL(url)
			if mediaType == "" || data == "" {
				continue
			}
			blocks = append(blocks, map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": mediaType,
					"data":       data,
				},
			})
		}
	}
	if len(blocks) == 0 {
		return ""
	}
	return blocks
}

// parseDataURL 拆解 `data:image/png;base64,<payload>`。
func parseDataURL(url string) (mediaType, data string) {
	if !strings.HasPrefix(url, "data:") {
		return "", ""
	}
	header, payload, found := strings.Cut(url, ",")
	if !found || payload == "" {
		return "", ""
	}

	// header 形如 "data:image/png;base64"
	spec := strings.TrimPrefix(header, "data:")
	mediaType, _, _ = strings.Cut(spec, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))

	if _, allowed := anthropicImageTypes[mediaType]; !allowed {
		return "", ""
	}
	return mediaType, payload
}

// SystemText 从内容里提取纯文本，用于拼 system 参数。
//
// 对应 _system_text。Anthropic 的 system 是**单个字段**，
// 多条 system 消息要合并成一段。
func SystemText(content any) string {
	if text, ok := content.(string); ok {
		return text
	}
	var parts []string
	if list, ok := content.([]any); ok {
		for _, item := range list {
			if block, ok := item.(map[string]any); ok && block["type"] == "text" {
				parts = append(parts, fmt.Sprint(block["text"]))
			}
		}
	}
	if list, ok := content.([]map[string]any); ok {
		for _, block := range list {
			if block["type"] == "text" {
				parts = append(parts, fmt.Sprint(block["text"]))
			}
		}
	}
	return strings.Join(parts, "\n")
}

// ConvertAnthropicMessages 把统一消息格式转成 Anthropic 的 system + messages。
//
// 对应 _convert_messages。四处协议差异：
//  1. system 是**单独参数**，不是 messages 里的一个角色
//  2. tool 结果包成 `user` + `tool_result` 块（Anthropic 没有 tool 角色）
//  3. assistant 的工具调用是 `tool_use` 块，不是 `tool_calls` 字段
//  4. cache_breakpoint 转成 `cache_control: {type: ephemeral}`
//
// 返回的 system 是 string（无 cache breakpoint）或 []map（有 breakpoint）。
func ConvertAnthropicMessages(messages []gateway.ChatMessage) (any, []map[string]any) {
	var systemParts []gateway.ChatMessage
	result := make([]map[string]any, 0, len(messages))

	for _, message := range messages {
		switch {
		case message.Role == "system":
			if message.Content != nil && message.Content != "" {
				systemParts = append(systemParts, message)
			}

		case message.Role == "tool":
			result = append(result, map[string]any{
				"role": "user",
				"content": []map[string]any{{
					"type":        "tool_result",
					"tool_use_id": message.ToolCallID,
					"content":     message.Content,
				}},
			})

		case message.Role == "assistant" && len(message.ToolCalls) > 0:
			var content []map[string]any
			if text, ok := message.Content.(string); ok && text != "" {
				content = append(content, map[string]any{"type": "text", "text": text})
			}
			for _, call := range message.ToolCalls {
				content = append(content, map[string]any{
					"type":  "tool_use",
					"id":    call.ID,
					"name":  call.Name,
					"input": ToolArgumentsToInput(call.Arguments, call.ID),
				})
			}
			result = append(result, map[string]any{"role": "assistant", "content": content})

		default:
			result = append(result, map[string]any{
				"role":    message.Role,
				"content": AnthropicContent(message.Content),
			})
		}
	}

	if len(systemParts) == 0 {
		return "", result
	}

	// 有任何一条标了 cache breakpoint，就把 system 转成块数组，
	// 让 breakpoint 能附着在具体的块上。
	hasBreakpoint := false
	for _, part := range systemParts {
		if part.CacheBreakpoint {
			hasBreakpoint = true
			break
		}
	}

	if hasBreakpoint {
		blocks := make([]map[string]any, 0, len(systemParts))
		for _, part := range systemParts {
			block := map[string]any{"type": "text", "text": SystemText(part.Content)}
			if part.CacheBreakpoint {
				block["cache_control"] = map[string]any{"type": "ephemeral"}
			}
			blocks = append(blocks, block)
		}
		return blocks, result
	}

	texts := make([]string, 0, len(systemParts))
	for _, part := range systemParts {
		texts = append(texts, SystemText(part.Content))
	}
	return strings.Join(texts, "\n\n"), result
}

// ConvertAnthropicTools 把工具定义转成 Anthropic 的格式。
//
// 对应 _convert_tools。输入可能是裸 function 定义，也可能带 type 包装。
func ConvertAnthropicTools(tools []map[string]any) []map[string]any {
	converted := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		// 输入可能是裸 function 定义，也可能带 {"type":"function","function":{...}} 包装。
		def := tool
		if inner, ok := tool["function"].(map[string]any); ok {
			def = inner
		}

		schema := def["parameters"]
		if schema == nil {
			schema = def["parameters_json"]
		}

		name := fmt.Sprint(def["name"])
		converted = append(converted, map[string]any{
			"name":         name,
			"description":  fmt.Sprint(def["description"]),
			"input_schema": SchemaToInputSchema(schema, name),
		})
	}
	return converted
}

// ApplyAnthropicMaxTokens 写入 max_tokens，未指定时用默认值。
//
// 对应 _apply_max_tokens。Anthropic 的 max_tokens 必填，不能省略。
func ApplyAnthropicMaxTokens(body map[string]any, maxTokens int) {
	if maxTokens > 0 {
		body["max_tokens"] = maxTokens
		return
	}
	body["max_tokens"] = AnthropicMaxOutputTokens
}

// AnthropicUsage 从 usage 对象里算出总输入与缓存命中。
//
// 对应 _anthropic_usage。Anthropic 把输入拆成三段：
//   - input_tokens：没走缓存的普通输入
//   - cache_creation_input_tokens：写入缓存的输入
//   - cache_read_input_tokens：从缓存读到的输入
//
// **三者都要计入总输入**：只算 input_tokens 会让开通了 prompt cache 的
// 请求看起来「几乎没消耗 token」，账单完全对不上。
//
// 返回 (总输入, 缓存命中)。
func AnthropicUsage(usage map[string]any) (totalInput, cached int) {
	if usage == nil {
		return 0, 0
	}

	readFrom := func(key string) int {
		if value, ok := positiveInt(usage[key]); ok {
			return value
		}
		return 0
	}

	plain := readFrom("input_tokens")
	created := readFrom("cache_creation_input_tokens")
	read := readFrom("cache_read_input_tokens")

	if read == 0 {
		// 兼容 OpenAI 风格的嵌套字段
		read = gateway.CachedTokensFromUsage(usage)
	}
	return plain + created + read, read
}

// AnthropicCacheWrite 返回写入缓存的 token 数。
//
// 对应 _anthropic_cache_write。与「命中」区分开：写入是花钱的，
// 命中是省钱的，混在一起就看不到缓存的真实收益。
func AnthropicCacheWrite(usage map[string]any) int {
	if usage == nil {
		return 0
	}
	if value, ok := positiveInt(usage["cache_creation_input_tokens"]); ok {
		return value
	}
	return 0
}

// positiveInt 只接受正整数值。
//
// 与 gateway 包里的同名函数语义一致，但那边未导出，这里需要自己一份。
// 0 与负数都当作「没有」，让调用方能回落到下一个候选字段。
func positiveInt(raw any) (int, bool) {
	switch typed := raw.(type) {
	case int:
		if typed > 0 {
			return typed, true
		}
	case int64:
		if typed > 0 {
			return int(typed), true
		}
	case float64:
		if typed > 0 {
			return int(typed), true
		}
	}
	return 0, false
}
