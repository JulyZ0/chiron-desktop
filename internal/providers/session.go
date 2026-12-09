package providers

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
)

// sessionKey 是会话 ID 在 context 里的键。
type sessionKey struct{}

// effortKey 是推理档位在 context 里的键。
type effortKey struct{}

// processSession 是进程级会话标识，进程启动时生成一次。
//
// 对应 session_context.py:12 的 _PROCESS_SESSION。没有请求级会话时兜底，
// 让上游仍能按「同一进程」聚合调用。
var processSession = newProcessSession()

func newProcessSession() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return "chiron-unknown"
	}
	return "chiron-" + hex.EncodeToString(buf)
}

// WithLLMSessionID 把会话 ID 放进 context。
//
// 对应 set_llm_session_id。Go 用 context 而不是 ContextVar：
// 显式传递比隐式继承更适合跨 goroutine 的边界。
func WithLLMSessionID(ctx context.Context, value string) context.Context {
	return context.WithValue(ctx, sessionKey{}, value)
}

// LLMSessionIDA 读取会话 ID，没有时返回空串。
func LLMSessionID(ctx context.Context) string {
	if value, ok := ctx.Value(sessionKey{}).(string); ok {
		return value
	}
	return ""
}

// OpencodeSessionID 返回 OpenCode 系列的会话标识。
//
// 对应 opencode_session_id。三级：显式会话 → 追踪 ID → 进程会话。
// 前两级是「这次请求」的标识，第三级是「这个进程」的标识——
// 前两级都没有时不该编造，用进程级比空串更有利于上游聚合。
func OpencodeSessionID(ctx context.Context, traceID string) string {
	if explicit := LLMSessionID(ctx); explicit != "" {
		return explicit
	}
	if trimmed := trimSpace(traceID); trimmed != "" {
		return trimmed
	}
	return processSession
}

// StableKey 返回输入值的稳定短标识。
//
// 对应 stable_key。用 sha1 而不是更强的哈希：这是给上游做去重/分组用的键，
// 不承担安全职责，短一点省带宽。
func StableKey(value string) string {
	sum := sha1.Sum([]byte(value))
	return hex.EncodeToString(sum[:])[:16]
}

// WithLLMEffort 把推理档位放进 context。
func WithLLMEffort(ctx context.Context, value string) context.Context {
	return context.WithValue(ctx, effortKey{}, value)
}

// LLMEffort 读取推理档位，没有时返回空串。
func LLMEffort(ctx context.Context) string {
	if value, ok := ctx.Value(effortKey{}).(string); ok {
		return value
	}
	return ""
}

// SessionScope 生成一个会话作用域的 context。
//
// 对应 llm_session_scope。已经设过会话 ID 时原样返回——嵌套作用域不该
// 覆盖外层的标识，否则内层调用会把外层的聚合关系打断。
func SessionScope(ctx context.Context, scope, key, traceID string) (context.Context, func()) {
	if LLMSessionID(ctx) != "" {
		return ctx, func() {}
	}

	seed := scope
	if key != "" {
		seed = scope + ":" + key
	}
	tail := traceID
	if trimSpace(tail) == "" {
		tail = processSession
	}
	value := seed + ":" + tail
	if len(value) > 128 {
		value = value[:128]
	}

	scoped := WithLLMSessionID(ctx, value)
	return scoped, func() {}
}

func trimSpace(value string) string {
	start, end := 0, len(value)
	for start < end && isSpace(value[start]) {
		start++
	}
	for end > start && isSpace(value[end-1]) {
		end--
	}
	return value[start:end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
