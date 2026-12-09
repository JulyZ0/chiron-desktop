// Package gateway 是 python-engine/app/gateway 的 Go 对等实现。
//
// 按「不依赖 SCC-5」的原则逐块推进。已覆盖的模块见各文件头注释。
package gateway

import (
	"errors"
	"fmt"
	"strings"
)

// Error 携带网关调用失败的结构化信息。
//
// Python 侧靠 getattr(exc, "status_code") 读属性，Go 用类型承载：
// 上游（provider 客户端）把状态码、响应体、错误码填进来，分类函数据此判断。
type Error struct {
	// Message 是主错误信息。
	Message string
	// Status 是 HTTP 状态码，0 表示未知。
	Status int
	// Body 是原始响应体（常含 provider 的错误码与细节）。
	Body string
	// Code 是 provider 给的错误码字符串（如 "context_length_exceeded"）。
	Code string
	// Cause 是被包装的底层错误。
	Cause error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	parts := []string{e.Message}
	if e.Code != "" {
		parts = append(parts, "code="+e.Code)
	}
	if e.Status != 0 {
		parts = append(parts, fmt.Sprintf("status=%d", e.Status))
	}
	// 响应体要带上（截断）：上游的真实原因几乎总在 body 里，
	// 只报状态码的话会看到一堆「500」却不知道为什么。
	if e.Body != "" {
		body := e.Body
		if len(body) > 200 {
			body = body[:200] + "…"
		}
		parts = append(parts, "body="+body)
	}
	if e.Cause != nil {
		parts = append(parts, "cause="+e.Cause.Error())
	}
	return strings.Join(parts, " ")
}

func (e *Error) Unwrap() error { return e.Cause }

// StatusOf 提取错误里的 HTTP 状态码。
//
// 对应 errors.py:68 的 status_of。0 表示拿不到。
func StatusOf(err error) int {
	var gwErr *Error
	if errors.As(err, &gwErr) && gwErr.Status != 0 {
		return gwErr.Status
	}
	return 0
}

// FlattenError 把错误链压成一段可搜索的文本。
//
// 对应 errors.py:92 的 _flatten。分类函数全靠它：provider 的错误信息可能藏在
// 主消息、响应体、错误码或 wrap 的底层错误里，逐个字段检查不如压平后统一匹配。
func FlattenError(err error) string {
	if err == nil {
		return ""
	}
	var parts []string
	seen := 0
	for current := err; current != nil && seen < 16; current = errors.Unwrap(current) {
		seen++
		parts = append(parts, current.Error())

		var gwErr *Error
		if errors.As(current, &gwErr) {
			for _, field := range []string{gwErr.Message, gwErr.Body, gwErr.Code} {
				if field != "" {
					parts = append(parts, field)
				}
			}
			if gwErr.Status != 0 {
				parts = append(parts, fmt.Sprintf("%d", gwErr.Status))
			}
			// errors.As 已经处理了 Unwrap，这里手动推进到 Cause 以避免重复。
			if gwErr.Cause != nil && !errors.Is(current, gwErr.Cause) {
				parts = append(parts, FlattenError(gwErr.Cause))
			}
			break
		}
	}
	return strings.Join(parts, " ")
}

// 上下文溢出的标记。对应 errors.py:3 的 _OVERFLOW_MARKERS。
var overflowMarkers = []string{
	"context_length_exceeded",
	"maximum context length",
	"context window",
	"prompt is too long",
	"too many tokens",
	"reduce the length",
	"input is too long",
}

// IsContextOverflow 判断错误是否为「上下文超长」。
//
// 对应 errors.py:13。这类错误重试无用，必须压缩历史或换更大窗口的模型。
func IsContextOverflow(err error) bool {
	text := strings.ToLower(FlattenError(err))
	for _, marker := range overflowMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// 配额耗尽的标记。对应 errors.py:19 的 _QUOTA_MARKERS。
var quotaMarkers = []string{
	"insufficient_quota",
	"exceeded your current quota",
	"billing_hard_limit_reached",
	"billing hard limit",
	"credit balance is too low",
	"insufficient_balance",
	"insufficient balance",
	"account_deactivated",
	"account is deactivated",
	"额度不足",
	"余额不足",
	"配额已用尽",
}

// IsQuotaExhausted 判断错误是否为「配额/余额不足」。
//
// 对应 errors.py:34。402 直接判定，不看文本——那个状态码本身就只表示这一件事。
func IsQuotaExhausted(err error) bool {
	if StatusOf(err) == 402 {
		return true
	}
	text := strings.ToLower(FlattenError(err))
	for _, marker := range quotaMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// 「套餐不含该模型」的标记。对应 errors.py:43 的 _NOT_INCLUDED_MARKERS。
var notIncludedMarkers = []string{
	"isn't included in",
	"is not included in",
	"not included in",
	"isn't available in",
	"is not available in",
	"not available in your plan",
	"not available on your plan",
	"isn't supported by this plan",
}

// 「模型不存在」的标记。对应 errors.py:54 的 _MODEL_NOT_FOUND_MARKERS。
var modelNotFoundMarkers = []string{
	"model_not_found",
	"model not found",
	"no such model",
	"unknown model",
	"invalid model",
	"unsupported model",
	"model does not exist",
	"model not supported",
	"model is not supported",
	"does not exist or you do not have access",
}

// IsModelUnavailable 判断错误是否为「模型不可用」。
//
// 对应 errors.py:74。两层判据：
//   - 状态码必须在 400/403/404/422 里（0 表示未知，放行到文本判断）
//   - 文本命中「套餐不含」或「模型不存在」
//
// 状态码那一层的意义：500/502/503 也可能带 "model not found" 字样（上游转发时），
// 但那是服务端故障该重试，不是「这个模型你不能用」。
func IsModelUnavailable(err error) bool {
	if status := StatusOf(err); status != 0 {
		switch status {
		case 400, 403, 404, 422:
			// 允许继续看文本
		default:
			return false
		}
	}

	text := strings.ToLower(FlattenError(err))
	for _, marker := range notIncludedMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	for _, marker := range modelNotFoundMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// 确定性客户端错误的状态码。对应 errors.py:86 的 _DETERMINISTIC_STATUS。
var deterministicStatuses = map[int]struct{}{
	400: {},
	404: {},
	405: {},
	413: {},
	422: {},
}

// IsDeterministicClientError 判断错误是否为「重试也没用」的客户端错误。
//
// 对应 errors.py:89。注意 429 不在里面：限流是**可重试**的，
// 把它算成确定性错误会让所有限流场景直接失败。401/403 也不在：那需要刷新凭据，
// 属于另一条路径。
func IsDeterministicClientError(err error) bool {
	if IsModelUnavailable(err) {
		return true
	}
	_, ok := deterministicStatuses[StatusOf(err)]
	return ok
}

// NewError 是构造 Error 的便捷函数。
func NewError(message string, status int, code string, cause error) *Error {
	return &Error{Message: message, Status: status, Code: code, Cause: cause}
}
