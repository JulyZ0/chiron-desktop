package gateway

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// DefaultKeyRetryMax 是默认的换 key 重试次数。对应 key_retry.py:14。
//
// 1 次：换一把 key 再试一次。再多次的话，如果问题不在 key 上（比如上游整个挂了），
// 只会成倍放大失败请求。
const DefaultKeyRetryMax = 1

// RetryableStatus 是值得重试的状态码。对应 key_retry.py:16。
//
// 401/403/429 是 key 级问题（换一把可能好）；
// 408/409 是请求级问题（重发可能好）。5xx 另行判断。
var RetryableStatus = map[int]struct{}{
	401: {},
	403: {},
	408: {},
	409: {},
	429: {},
}

// KeyScopedStatus 是「换 key 有用」的状态码。对应 key_retry.py:18。
//
// 比 RetryableStatus 少了 408/409：那两个是请求本身的时序问题，
// 换 key 重发同一个请求不会变好，而且会把新 key 也打进冷却。
var KeyScopedStatus = map[int]struct{}{
	401: {},
	403: {},
	429: {},
}

// transportHints 是传输层错误的特征词。对应 key_retry.py:20。
//
// 这类错误没有 HTTP 状态码，只能靠错误类型名判断。
var transportHints = []string{"timeout", "connection", "connecterror", "transport", "remoteprotocol"}

// KeyRetryCounter 是重试结果的观测钩子。对应 key_retry.py 里的 LLM_KEY_RETRY。
//
// outcome 取值为 retried / ok / skipped / non_key_error。
type KeyRetryCounter func(provider, outcome string)

// IsRetryableKeyError 判断错误是否值得重试。
//
// 对应 is_retryable_key_error。配额耗尽**不重试**：那是账户级问题，
// 换 key 或重发都只会再失败一次。
func IsRetryableKeyError(err error) bool {
	if err == nil {
		return false
	}
	if IsQuotaExhausted(err) {
		return false
	}
	if status := StatusOf(err); status != 0 {
		if _, ok := RetryableStatus[status]; ok {
			return true
		}
		return status >= 500 && status < 600
	}
	return hasTransportHint(err)
}

// IsKeyScopedFailure 判断失败是否与具体 key 相关（换 key 可能解决）。
//
// 对应 is_key_scoped_failure。配额耗尽同样排除：余额不足是账户的事，
// 换用同一账户里的另一把 key 也一样。
func IsKeyScopedFailure(err error) bool {
	if err == nil {
		return false
	}
	if IsQuotaExhausted(err) {
		return false
	}
	_, ok := KeyScopedStatus[StatusOf(err)]
	return ok
}

func hasTransportHint(err error) bool {
	// 检查错误链上每一层的类型名与消息。
	seen := 0
	for current := err; current != nil && seen < 8; current = errors.Unwrap(current) {
		seen++
		name := strings.ToLower(typeName(current))
		for _, hint := range transportHints {
			if strings.Contains(name, hint) {
				return true
			}
		}
		text := strings.ToLower(current.Error())
		for _, hint := range transportHints {
			if strings.Contains(text, hint) {
				return true
			}
		}
	}
	return false
}

// typeName 返回错误的动态类型名（去掉包前缀）。对应 Python 的 type(exc).__name__。
func typeName(err error) string {
	if err == nil {
		return ""
	}
	full := strings.TrimPrefix(strings.TrimPrefix(
		// %T 给出 *pkg.Type 或 pkg.Type 形式。
		formatType(err), "*"), "")
	if idx := strings.LastIndex(full, "."); idx >= 0 {
		return full[idx+1:]
	}
	return full
}

// formatType 是 %T 的包装，单独抽出来便于测试。
func formatType(err error) string {
	return fmt.Sprintf("%T", err)
}

// KeyRetryOptions 是 CallWithKeyRetry 的参数。
type KeyRetryOptions[T any] struct {
	Provider string
	// MaxRetries 是换 key 重试次数。0 表示只试一次。
	MaxRetries int
	// Resolve 取一个客户端与它的标识（标识会传给 ReportFailure）。
	Resolve func() (client any, item any, err error)
	// Call 用给定客户端执行一次请求。
	Call func(client any) (T, error)
	// ReportFailure 报告某个 key 失败（通常是 KeyRing.ReportFailure）。
	ReportFailure func(item any) error
	// Count 是可选的观测钩子。
	Count KeyRetryCounter
}

// CallWithKeyRetry 执行请求，key 级失败时换一把 key 重试。
//
// 对应 call_with_key_retry。三条路径：
//  1. Resolve 失败且此前有过 firstError → 抛 firstError（保留原始原因）
//  2. Call 失败且不是 key 级问题 → 直接抛（non_key_error）
//  3. Call 失败且是 key 级问题 → 报告失败、换 key 重试；无 key 可换则抛
//
// 第 1 条容易被忽略：第一把 key 失败后换 key，但池子空了（NoUsableKeyError）。
// 此时真正该告诉用户的是「第一把 key 为什么失败」，而不是「没有可用 key」——
// 后者是前者造成的结果。
func CallWithKeyRetry[T any](opts KeyRetryOptions[T]) (T, error) {
	var zero T

	attempts := opts.MaxRetries + 1
	if attempts < 1 {
		attempts = 1
	}
	count := opts.Count
	if count == nil {
		count = func(string, string) {}
	}

	var firstError error
	for attempt := 0; attempt < attempts; attempt++ {
		client, item, resolveErr := opts.Resolve()
		if resolveErr != nil {
			if firstError != nil {
				return zero, firstError
			}
			return zero, resolveErr
		}

		result, callErr := opts.Call(client)
		if callErr == nil {
			if attempt > 0 {
				count(opts.Provider, "ok")
			}
			return result, nil
		}

		if firstError == nil {
			firstError = callErr
		}

		if !IsKeyScopedFailure(callErr) {
			count(opts.Provider, "non_key_error")
			return zero, callErr
		}

		if opts.ReportFailure != nil {
			if reportErr := opts.ReportFailure(item); reportErr != nil {
				// 报告失败不该打断重试流程：账记不上是次要问题，
				// 把请求做成功才是主要的。
				slog.Warn("key retry: report_failure failed",
					"provider", opts.Provider, "err", reportErr)
			}
		}

		canRetry := item != nil && attempt+1 < attempts
		if !canRetry {
			count(opts.Provider, "skipped")
			return zero, callErr
		}

		slog.Warn("key retry: 换 key 重试",
			"provider", opts.Provider,
			"attempt", attempt+1,
			"status", StatusOf(callErr),
			"err", typeName(callErr))
		count(opts.Provider, "retried")
	}

	return zero, errors.New("key retry: unreachable")
}
