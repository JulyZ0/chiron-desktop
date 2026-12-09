package tools

import (
	"fmt"
	"strings"
)

// 工具结果读取的常量。对应 tool_result.py:12-13。
const (
	// DefaultToolResultLimit 是默认返回字符数。
	//
	// 8000：与 StepReadMaxChars 一致——一次读取不该超过一步的量。
	DefaultToolResultLimit = 8000
	// MaxToolResultLimit 是返回字符数上限。
	//
	// 32000：与继承上下文的预算一致——再大的单次读取会挤掉
	// 其他所有上下文。
	MaxToolResultLimit = 32000
	// ToolResultTTLHours 是工具结果的保留时长。
	//
	// 2 小时：过期后只能重跑原操作。这是成本与可用性的折中。
	ToolResultTTLHours = 2
)

// ToolResultNote 是读取结果的提示。
//
// **告诉调用方怎么翻页**：只返回片段而不说明「后面还有」
// 会让模型以为这就是全部。
const ToolResultNote = "这是原文片段；若还要后面的内容，增大 offset 继续取。"

// ToolResultExpiredMessage 是结果过期/未找到的消息。
func ToolResultExpiredMessage(ref string) string {
	return fmt.Sprintf("result not found or expired: %s"+
		"（工具结果只保存 %d 小时；过期后需要重新执行原操作）", ref, ToolResultTTLHours)
}

// ClampToolResultSpan 把读取长度夹到 1..32000。
//
// 对应 `span = max(1, min(span, MAX_LIMIT))`。
// **下限是 1 而不是默认值**：请求 0 个字符没有意义，
// 但返回 1 个至少能让调用方知道读取成功了。
func ClampToolResultSpan(span int) int {
	if span <= 0 {
		return DefaultToolResultLimit
	}
	if span < 1 {
		return 1
	}
	if span > MaxToolResultLimit {
		return MaxToolResultLimit
	}
	return span
}

// ToolResultReadResult 是一次读取的结果。
type ToolResultReadResult struct {
	ResultRef     string
	Offset        int
	Limit         int
	ReturnedChars int
	Content       string
	// ErrMsg 表示读取失败（未找到或过期）。
	ErrMsg string
}

// Dict 转成对外字典。
func (r ToolResultReadResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		return map[string]any{"error": r.ErrMsg}
	}
	return map[string]any{
		"result_ref":     r.ResultRef,
		"offset":         r.Offset,
		"limit":          r.Limit,
		"returned_chars": r.ReturnedChars,
		"content":        r.Content,
		"note":           ToolResultNote,
	}
}

// ValidateToolResultArgs 校验读取参数。
//
// 对应 read_tool_result 的前半段。返回 (归一后的 ref, offset, span, 错误)。
//
// **offset 与 limit 的转换可能失败**：字符串参数 `"abc"` 转 int
// 失败时返回明确错误，而不是静默用默认值——静默会让调用方
// 以为读到自己想要的位置。
func ValidateToolResultArgs(resultRef string, offset, limit any) (string, int, int, string) {
	ref := strings.TrimSpace(resultRef)
	if ref == "" {
		return "", 0, 0, "result_ref is required"
	}

	start, ok := toResultInt(offset)
	if !ok {
		return "", 0, 0, "offset/limit must be integers"
	}
	if start < 0 {
		start = 0
	}

	spanValue, ok := toResultInt(limit)
	if !ok {
		return "", 0, 0, "offset/limit must be integers"
	}

	return ref, start, ClampToolResultSpan(spanValue), ""
}

// toResultInt 把值转成整数。
//
// **nil 与空串按 0 处理**（走默认值路径），其余无法转换的返回失败。
func toResultInt(value any) (int, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, true
	case bool:
		return 0, false
	case int:
		return typed, true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	case float32:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, true
		}
		var parsed int
		if _, err := fmt.Sscanf(trimmed, "%d", &parsed); err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// BuildToolResultRead 构造读取成功的结果。
//
// 对应读取成功后返回的字典。**ReturnedChars 用 rune 数**：
// 调用方关心的是「拿到多少字符」，不是「多少字节」。
func BuildToolResultRead(ref string, offset, span int, text string) ToolResultReadResult {
	return ToolResultReadResult{
		ResultRef:     ref,
		Offset:        offset,
		Limit:         span,
		ReturnedChars: len([]rune(text)),
		Content:       text,
	}
}

// BuildToolResultMissing 构造「未找到/过期」的结果。
func BuildToolResultMissing(ref string) ToolResultReadResult {
	return ToolResultReadResult{ErrMsg: ToolResultExpiredMessage(ref)}
}

// DescribeToolResultRead 返回一行描述（便于日志）。
func DescribeToolResultRead(result ToolResultReadResult) string {
	if result.ErrMsg != "" {
		return "tool result error: " + result.ErrMsg
	}
	return fmt.Sprintf("read result_ref=%s offset=%d chars=%d",
		result.ResultRef, result.Offset, result.ReturnedChars)
}

// SliceResultText 从全文里切出请求的片段。
//
// 对应 result_store.load 的 offset/limit 语义。**按 rune 切**：
// 按字节切会把中文切成乱码。
//
// 越界时返回空串而不是报错：读到末尾是正常的翻页终点。
func SliceResultText(fullText string, offset, span int) string {
	runes := []rune(fullText)
	if offset < 0 {
		offset = 0
	}
	if offset >= len(runes) {
		return ""
	}

	end := offset + span
	if end > len(runes) {
		end = len(runes)
	}
	return string(runes[offset:end])
}

// HasMoreResult 判断后面还有内容。
func HasMoreResult(fullText string, offset, span int) bool {
	total := len([]rune(fullText))
	return offset+span < total
}
