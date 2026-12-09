package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// MessageRoles 是合法的消息角色。对应 ROLES。
var MessageRoles = []string{"system", "user", "assistant", "tool"}

// IsValidRole 判断角色是否合法。
func IsValidRole(role string) bool {
	for _, known := range MessageRoles {
		if role == known {
			return true
		}
	}
	return false
}

// ToolCallDict 是中性的工具调用形态。
type ToolCallDict struct {
	ID        string
	Name      string
	Arguments string
}

// MessageDict 是中性的消息形态。
//
// 用结构体而不是 map：四种协议来回转换时，字段名拼错是主要 bug 来源，
// 结构体让编译器帮忙查。
type MessageDict struct {
	Role       string
	Content    string
	ToolCallID string
	ToolCalls  []ToolCallDict
	// Extra 保存附加字段（不含 reasoning_content）。
	Extra map[string]any
}

// MakeMessage 构造一条中性消息。
//
// 对应 make_message。三处规则：
//   - role 必须合法
//   - tool_call_id 只在 role=tool 时保留（其他角色的该字段无意义）
//   - **reasoning_content 总是丢弃**：它是思维链，不该进对话历史
//
// tool_calls 的两种输入形态（嵌套 function / 扁平）都接受。
func MakeMessage(role, content, toolCallID string, toolCalls []map[string]any, extra map[string]any) (MessageDict, error) {
	if !IsValidRole(role) {
		return MessageDict{}, fmt.Errorf("agent: 未知角色 %q", role)
	}

	message := MessageDict{
		Role:    role,
		Content: content,
	}

	if toolCallID != "" && role == "tool" {
		message.ToolCallID = toolCallID
	}

	if len(toolCalls) > 0 {
		normalized := make([]ToolCallDict, 0, len(toolCalls))
		for _, call := range toolCalls {
			normalized = append(normalized, normalizeToolCall(call))
		}
		message.ToolCalls = normalized
	}

	// reasoning_content 总是丢弃：它是思维链，不该进对话历史
	if len(extra) > 0 {
		cleaned := make(map[string]any, len(extra))
		for key, value := range extra {
			if key == "reasoning_content" {
				continue
			}
			cleaned[key] = value
		}
		if len(cleaned) > 0 {
			message.Extra = cleaned
		}
	}

	return message, nil
}

// normalizeToolCall 把两种工具调用形态统一成中性的。
//
// 源实现里有个显式分支处理嵌套的 `function`，其实两个分支的
// 取值逻辑相同——嵌套时从 `function` 里取，扁平时从顶层取。
func normalizeToolCall(call map[string]any) ToolCallDict {
	if fn, ok := call["function"].(map[string]any); ok {
		return ToolCallDict{
			ID:        fmt.Sprint(call["id"]),
			Name:      fmt.Sprint(fn["name"]),
			Arguments: fmt.Sprint(fn["arguments"]),
		}
	}
	return ToolCallDict{
		ID:        fmt.Sprint(call["id"]),
		Name:      fmt.Sprint(call["name"]),
		Arguments: fmt.Sprint(call["arguments"]),
	}
}

// asDictSlice 把可能是 []any 或 []map[string]any 的值统一成后者。
//
// Go 的 []any 与 []map[string]any 是不同类型，直接断言会失败。
// 构造出来的值多是 []map[string]any，从 JSON 解码来的多是 []any，
// 两种都要能处理。
func asDictSlice(value any) []map[string]any {
	switch typed := value.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if entry, ok := item.(map[string]any); ok {
				out = append(out, entry)
			}
		}
		return out
	default:
		return nil
	}
}

// asAnySlice 把可能是 []any 或 []map[string]any 的值统一成 []any。
func asAnySlice(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

// sanitizeNilString 把 fmt.Sprint(nil) 的 "<nil>" 换成空串。
func sanitizeNilString(value string) string {
	if value == "<nil>" {
		return ""
	}
	return value
}

// Dict 转回 map 形态。
func (m MessageDict) Dict() map[string]any {
	out := map[string]any{
		"role":    m.Role,
		"content": m.Content,
	}
	if m.ToolCallID != "" {
		out["tool_call_id"] = m.ToolCallID
	}
	if len(m.ToolCalls) > 0 {
		calls := make([]map[string]any, 0, len(m.ToolCalls))
		for _, call := range m.ToolCalls {
			calls = append(calls, map[string]any{
				"id":        call.ID,
				"name":      call.Name,
				"arguments": call.Arguments,
			})
		}
		out["tool_calls"] = calls
	}
	for key, value := range m.Extra {
		out[key] = value
	}
	return out
}

// IsNeutral 判断消息列表是否为中性格式。
//
// 对应 is_neutral。判据是「没有任何工具调用用了嵌套的 function 形态」——
// 那说明它还没被转成某个厂商的格式。
func IsNeutral(messages []map[string]any) bool {
	for _, message := range messages {
		for _, call := range asDictSlice(message["tool_calls"]) {
			if _, nested := call["function"]; nested {
				return false
			}
		}
	}
	return true
}

// ---------- 格式检测 ----------

// 协议格式名。对应 detect_format 的返回值。
const (
	// FormatOpenAI 是 OpenAI 的消息格式。
	FormatOpenAI = "openai"
	// FormatAnthropic 是 Anthropic 的内容块格式。
	FormatAnthropic = "anthropic"
	// FormatGemini 是 Gemini 的 parts 格式。
	FormatGemini = "gemini"
	// FormatNeutral 是中性格式。
	FormatNeutral = "neutral"
	// FormatUnknown 是无法识别。
	FormatUnknown = "unknown"
)

// DetectFormat 判断消息列表用的是哪种协议格式。
//
// 对应 detect_format。判定顺序很重要：
//  1. 有嵌套 function 的 tool_calls → openai（最明确的信号）
//  2. role == "model" → gemini（只有 Gemini 用这个角色名）
//  3. content 是数组且含 tool_use/tool_result → anthropic
//  4. content 是数组且含 functionCall/functionResponse → gemini
//  5. 中性 → neutral
//  6. 其余 → unknown
func DetectFormat(messages []map[string]any) string {
	for _, message := range messages {
		role, _ := message["role"].(string)

		for _, call := range asDictSlice(message["tool_calls"]) {
			if _, nested := call["function"]; nested {
				return FormatOpenAI
			}
		}

		if role == "model" {
			return FormatGemini
		}

		if blocks := asDictSlice(message["content"]); blocks != nil {
			types := make(map[string]struct{}, len(blocks))
			for _, block := range blocks {
				if blockType, ok := block["type"].(string); ok {
					types[blockType] = struct{}{}
				}
			}

			if _, ok := types["tool_use"]; ok {
				return FormatAnthropic
			}
			if _, ok := types["tool_result"]; ok {
				return FormatAnthropic
			}
			if _, ok := types["functionCall"]; ok {
				return FormatGemini
			}
			if _, ok := types["functionResponse"]; ok {
				return FormatGemini
			}
		}
	}

	if IsNeutral(messages) {
		return FormatNeutral
	}
	return FormatUnknown
}

// AutoNormalize 自动识别格式并归一化。
//
// 对应 auto_normalize。unknown 格式走「尽力而为」的通用转换——
// 拿不准格式时不要丢消息，能提取多少算多少。
func AutoNormalize(messages []map[string]any) []MessageDict {
	if len(messages) == 0 {
		return []MessageDict{}
	}

	switch DetectFormat(messages) {
	case FormatOpenAI:
		return FromOpenAI(messages)
	case FormatAnthropic:
		return FromAnthropic(messages)
	case FormatGemini:
		return FromGemini(messages)
	case FormatNeutral:
		return fromNeutral(messages)
	default:
		return fromUnknown(messages)
	}
}

// fromNeutral 把中性 map 转成结构体。
func fromNeutral(messages []map[string]any) []MessageDict {
	out := make([]MessageDict, 0, len(messages))
	for _, message := range messages {
		role, _ := message["role"].(string)
		content, _ := message["content"].(string)
		toolCallID, _ := message["tool_call_id"].(string)

		calls := asDictSlice(message["tool_calls"])

		built, err := MakeMessage(role, content, toolCallID, calls, nil)
		if err != nil {
			continue
		}
		out = append(out, built)
	}
	return out
}

// fromUnknown 尽力转换：内容不是字符串时用空串。
func fromUnknown(messages []map[string]any) []MessageDict {
	out := make([]MessageDict, 0, len(messages))
	for _, message := range messages {
		role, _ := message["role"].(string)
		content, _ := message["content"].(string)
		toolCallID, _ := message["tool_call_id"].(string)

		built, err := MakeMessage(role, content, toolCallID, nil, nil)
		if err != nil {
			continue
		}
		out = append(out, built)
	}
	return out
}

// ---------- OpenAI ----------

// ToOpenAI 把中性消息转成 OpenAI 格式。
//
// 对应 to_openai。一处细节：**有 tool_calls 时 content 可以是 null**。
// OpenAI 要求「只调工具不说话」的消息 content 为 null 而不是空串，
// 空串会被当成「说了但说的空」。
func ToOpenAI(messages []MessageDict) []map[string]any {
	out := make([]map[string]any, 0, len(messages))

	for _, message := range messages {
		entry := map[string]any{"role": message.Role}

		if message.Content != "" {
			entry["content"] = message.Content
		} else if len(message.ToolCalls) > 0 {
			entry["content"] = nil // 只有工具调用，没有说话
		} else {
			entry["content"] = ""
		}

		if message.ToolCallID != "" && message.Role == "tool" {
			entry["tool_call_id"] = message.ToolCallID
		}

		if len(message.ToolCalls) > 0 {
			calls := make([]map[string]any, 0, len(message.ToolCalls))
			for _, call := range message.ToolCalls {
				calls = append(calls, map[string]any{
					"id":   call.ID,
					"type": "function",
					"function": map[string]any{
						"name":      call.Name,
						"arguments": call.Arguments,
					},
				})
			}
			entry["tool_calls"] = calls
		}
		out = append(out, entry)
	}
	return out
}

// FromOpenAI 把 OpenAI 格式转成中性。
func FromOpenAI(messages []map[string]any) []MessageDict {
	out := make([]MessageDict, 0, len(messages))

	for _, message := range messages {
		role, _ := message["role"].(string)
		content, _ := message["content"].(string)
		toolCallID, _ := message["tool_call_id"].(string)

		calls := asDictSlice(message["tool_calls"])

		built, err := MakeMessage(role, content, toolCallID, calls, nil)
		if err != nil {
			continue
		}
		out = append(out, built)
	}
	return out
}

// ---------- Anthropic ----------

// FromAnthropic 把 Anthropic 的内容块格式转成中性。
//
// 对应 from_anthropic。三处关键：
//   - text 块用换行拼接
//   - tool_use 块的 input 对象序列化成 JSON 字符串当 arguments
//   - **tool_result 块会拆成独立的 tool 消息**（源实现也是这个行为）
//
// 最后一条是格式差异的本质：Anthropic 把工具结果放在 user 消息的
// content 数组里，而 OpenAI 系把它独立成 role=tool 的消息。
func FromAnthropic(messages []map[string]any) []MessageDict {
	out := make([]MessageDict, 0, len(messages))

	for _, message := range messages {
		role, _ := message["role"].(string)
		if role == "" {
			role = "user"
		}

		blocks := asDictSlice(message["content"])
		if blocks == nil {
			// content 不是数组：当作纯文本
			content, _ := message["content"].(string)
			built, err := MakeMessage(role, content, "", nil, nil)
			if err == nil {
				out = append(out, built)
			}
			continue
		}

		var textParts []string
		var toolCalls []map[string]any
		type toolResult struct{ callID, content string }
		var results []toolResult

		for _, block := range blocks {
			switch blockType, _ := block["type"].(string); blockType {
			case "text":
				textParts = append(textParts, fmt.Sprint(block["text"]))
			case "tool_use":
				calls := map[string]any{
					"id":        fmt.Sprint(block["id"]),
					"name":      fmt.Sprint(block["name"]),
					"arguments": jsonString(block["input"]),
				}
				toolCalls = append(toolCalls, calls)
			case "tool_result":
				results = append(results, toolResult{
					callID:  fmt.Sprint(block["tool_use_id"]),
					content: contentAsString(block["content"]),
				})
			}
		}

		// 有三个分支，顺序不能换：有工具调用时角色强制是 assistant
		switch {
		case len(toolCalls) > 0:
			built, err := MakeMessage("assistant", strings.Join(textParts, "\n"), "", toolCalls, nil)
			if err == nil {
				out = append(out, built)
			}
		case len(textParts) > 0:
			built, err := MakeMessage(role, strings.Join(textParts, "\n"), "", nil, nil)
			if err == nil {
				out = append(out, built)
			}
		}

		// 工具结果拆成独立消息
		for _, result := range results {
			built, err := MakeMessage("tool", result.content, result.callID, nil, nil)
			if err == nil {
				out = append(out, built)
			}
		}
	}
	return out
}

// jsonString 把值序列化成 JSON 字符串，失败时用空对象。
func jsonString(value any) string {
	if value == nil {
		return "{}"
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// contentAsString 把工具结果内容转成字符串。
//
// 字符串原样返回，其他类型序列化成 JSON。
func contentAsString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if value == nil {
		return ""
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(encoded)
}

// ---------- Gemini ----------

// FromGemini 把 Gemini 的 parts 格式转成中性。
//
// 对应 from_gemini。两处差异：
//   - role=model 要映射成 assistant
//   - content 可能是数组，也可能是独立的 parts 字段
//
// functionResponse 立即产出 tool 消息（与 Anthropic 的 tool_result 同理）。
func FromGemini(messages []map[string]any) []MessageDict {
	out := make([]MessageDict, 0, len(messages))

	for _, message := range messages {
		role, _ := message["role"].(string)
		if role == "model" {
			role = "assistant"
		}
		if role == "" {
			role = "user"
		}

		// content 是数组时用它，否则用 parts 字段
		parts := asAnySlice(message["content"])
		if parts == nil {
			parts = asAnySlice(message["parts"])
		}

		var textParts []string
		var toolCalls []map[string]any

		for _, raw := range parts {
			part, ok := raw.(map[string]any)
			if !ok {
				continue
			}

			if text, exists := part["text"]; exists {
				textParts = append(textParts, fmt.Sprint(text))
				continue
			}

			if rawCall, exists := part["functionCall"]; exists {
				call, _ := rawCall.(map[string]any)
				toolCalls = append(toolCalls, map[string]any{
					"id":        fmt.Sprint(call["id"]),
					"name":      fmt.Sprint(call["name"]),
					"arguments": jsonString(call["args"]),
				})
				continue
			}

			if rawResponse, exists := part["functionResponse"]; exists {
				response, _ := rawResponse.(map[string]any)
				built, err := MakeMessage(
					"tool",
					jsonString(response["response"]),
					fmt.Sprint(response["id"]),
					nil, nil,
				)
				if err == nil {
					out = append(out, built)
				}
			}
		}

		switch {
		case len(toolCalls) > 0:
			built, err := MakeMessage("assistant", strings.Join(textParts, "\n"), "", toolCalls, nil)
			if err == nil {
				out = append(out, built)
			}
		case len(textParts) > 0:
			built, err := MakeMessage(role, strings.Join(textParts, "\n"), "", nil, nil)
			if err == nil {
				out = append(out, built)
			}
		}
	}
	return out
}

// ToChatMessages 转成 gateway 的 ChatMessage。
//
// 对应 to_chat_messages。这是最后一步：内部消息终于变成
// 可以交给 provider 的形状。
func ToChatMessages(messages []MessageDict) []gateway.ChatMessage {
	out := make([]gateway.ChatMessage, 0, len(messages))

	for _, message := range messages {
		converted := gateway.ChatMessage{
			Role:       message.Role,
			Content:    message.Content,
			ToolCallID: message.ToolCallID,
		}
		if len(message.ToolCalls) > 0 {
			calls := make([]gateway.ToolCall, 0, len(message.ToolCalls))
			for _, call := range message.ToolCalls {
				calls = append(calls, gateway.ToolCall{
					ID:        call.ID,
					Name:      call.Name,
					Arguments: call.Arguments,
				})
			}
			converted.ToolCalls = calls
		}
		out = append(out, converted)
	}
	return out
}

// ChatMessagesToDicts 把 gateway 的 ChatMessage 转回中性 map。
//
// 反向转换：某些路径需要把已转换的消息再交给按 map 处理的代码。
func ChatMessagesToDicts(messages []gateway.ChatMessage) []map[string]any {
	out := make([]map[string]any, 0, len(messages))

	for _, message := range messages {
		entry := map[string]any{
			"role":    message.Role,
			"content": message.Content,
		}
		if message.ToolCallID != "" {
			entry["tool_call_id"] = message.ToolCallID
		}
		if len(message.ToolCalls) > 0 {
			calls := make([]map[string]any, 0, len(message.ToolCalls))
			for _, call := range message.ToolCalls {
				calls = append(calls, map[string]any{
					"id":        call.ID,
					"name":      call.Name,
					"arguments": call.Arguments,
				})
			}
			entry["tool_calls"] = calls
		}
		out = append(out, entry)
	}
	return out
}
