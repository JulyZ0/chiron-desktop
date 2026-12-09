package gateway

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// wrapErr 造一个带状态的网关错误。
func wrapErr(status int, code, body string) *Error {
	return &Error{Message: "provider call failed", Status: status, Code: code, Body: body}
}

func TestStatusOf(t *testing.T) {
	if got := StatusOf(wrapErr(429, "", "")); got != 429 {
		t.Fatalf("应取到 429，实际 %d", got)
	}
	if got := StatusOf(errors.New("plain error")); got != 0 {
		t.Fatalf("普通错误应返回 0，实际 %d", got)
	}
	if got := StatusOf(nil); got != 0 {
		t.Fatalf("nil 应返回 0，实际 %d", got)
	}
	// 包装过的错误也能取到
	wrapped := fmt.Errorf("outer: %w", wrapErr(503, "", ""))
	if got := StatusOf(wrapped); got != 503 {
		t.Fatalf("包装后应取到 503，实际 %d", got)
	}
}

func TestIsContextOverflow(t *testing.T) {
	yes := []string{
		"context_length_exceeded",
		"This model's maximum context length is 8192 tokens",
		"prompt is too long",
		"too many tokens in request",
		"Please reduce the length of the messages",
		"input is too long for this model",
		"exceeds the context window",
	}
	for _, text := range yes {
		if !IsContextOverflow(errors.New(text)) {
			t.Errorf("%q 应判定为上下文溢出", text)
		}
	}
	no := []string{"rate limit exceeded", "invalid api key", ""}
	for _, text := range no {
		if IsContextOverflow(errors.New(text)) {
			t.Errorf("%q 不该判定为上下文溢出", text)
		}
	}
	// 大小写不敏感
	if !IsContextOverflow(errors.New("CONTEXT_LENGTH_EXCEEDED")) {
		t.Error("应大小写不敏感")
	}
}

func TestIsQuotaExhausted(t *testing.T) {
	// 402 直接判定，不看文本
	if !IsQuotaExhausted(wrapErr(402, "", "")) {
		t.Fatal("402 应判定为配额耗尽")
	}
	yes := []string{
		"insufficient_quota",
		"you exceeded your current quota",
		"billing_hard_limit_reached",
		"Your credit balance is too low",
		"insufficient_balance",
		"account_deactivated",
		"额度不足",
		"余额不足",
	}
	for _, text := range yes {
		if !IsQuotaExhausted(errors.New(text)) {
			t.Errorf("%q 应判定为配额耗尽", text)
		}
	}
	if IsQuotaExhausted(wrapErr(500, "", "internal error")) {
		t.Fatal("500 不该判定为配额耗尽")
	}
}

func TestIsModelUnavailable(t *testing.T) {
	// 状态码在 400/403/404/422 且文本命中
	cases := []struct {
		err  error
		want bool
	}{
		{wrapErr(404, "model_not_found", ""), true},
		{wrapErr(400, "", "this model isn't included in your plan"), true},
		{wrapErr(403, "", "model is not available in your region"), true},
		{wrapErr(422, "", "no such model"), true},
		// 状态码不在白名单时直接否，不看文本
		{wrapErr(500, "model_not_found", ""), false},
		{wrapErr(502, "", "model not found"), false},
		// 无状态码时纯文本判断
		{errors.New("model does not exist"), true},
		{errors.New("invalid api key"), false},
	}
	for _, c := range cases {
		if got := IsModelUnavailable(c.err); got != c.want {
			t.Errorf("IsModelUnavailable(%v) = %v，期望 %v", c.err, got, c.want)
		}
	}
}

func TestIsDeterministicClientError(t *testing.T) {
	// 400/404/405/413/422 是确定性的
	for _, status := range []int{400, 404, 405, 413, 422} {
		if !IsDeterministicClientError(wrapErr(status, "", "")) {
			t.Errorf("%d 应判定为确定性错误", status)
		}
	}
	// 429 是**可重试**的，不能算确定性
	if IsDeterministicClientError(wrapErr(429, "", "rate limit")) {
		t.Fatal("429 不该判定为确定性错误（限流可重试）")
	}
	// 401/403 需要刷新凭据，走另一条路径
	if IsDeterministicClientError(wrapErr(401, "", "")) {
		t.Fatal("401 不该判定为确定性错误")
	}
	// 模型不可用也算确定性
	if !IsDeterministicClientError(wrapErr(404, "model_not_found", "")) {
		t.Fatal("模型不可用应判定为确定性错误")
	}
}

func TestFlattenErrorReachesCause(t *testing.T) {
	inner := wrapErr(400, "", "context_length_exceeded")
	outer := fmt.Errorf("retry failed: %w", inner)
	if !IsContextOverflow(outer) {
		t.Fatal("原始错误藏在 cause 链里时也应被识别")
	}
}

// ---------- model_compat ----------

func TestModelFamily(t *testing.T) {
	cases := map[string]string{
		"claude-3-5-sonnet":      "anthropic",
		"gemini-2.0-flash":       "google",
		"gemma-2-9b":             "google",
		"deepseek-chat":          "deepseek",
		"gpt-4o":                 "openai",
		"o1-preview":             "openai",
		"o3-mini":                "openai",
		"text-embedding-3-small": "openai",
		"kimi-k2":                "moonshot",
		"glm-4":                  "zhipu",
		"qwen-max":               "dashscope",
		"qwq-32b":                "dashscope",
		"minimax-abab6":          "minimax",
		"grok-2":                 "xai",
		"unknown-model":          "",
		"":                       "",
	}
	for model, want := range cases {
		if got := ModelFamily(model); got != want {
			t.Errorf("ModelFamily(%q) = %q，期望 %q", model, got, want)
		}
	}
}

func TestPlanAllowlistDefaults(t *testing.T) {
	allow := PlanAllowlist("opencode-go", nil, nil)
	if len(allow) == 0 {
		t.Fatal("内置套餐应有 allowlist")
	}
	// anthropic 变体与主套餐共用
	alt := PlanAllowlist("opencode-go-anthropic", nil, nil)
	if len(alt) != len(allow) {
		t.Fatalf("anthropic 变体应与主套餐同长：%d vs %d", len(alt), len(allow))
	}
	// 未知 provider 返回 nil（不限制）
	if got := PlanAllowlist("unknown", nil, nil); got != nil {
		t.Fatalf("未知 provider 应返回 nil，实际 %v", got)
	}
}

func TestPlanAllowlistPrecedence(t *testing.T) {
	preset := map[string]any{"model_allowlist": "alpha,beta"}
	lookup := func(name, provider string) []string {
		return []string{"from-settings"}
	}

	// preset 优先于 settings
	got := PlanAllowlist("opencode-go", preset, lookup)
	if len(got) != 2 || got[0] != "alpha" {
		t.Fatalf("preset 应优先，实际 %v", got)
	}

	// 无 preset 时用 settings
	got = PlanAllowlist("opencode-go", nil, lookup)
	if len(got) != 1 || got[0] != "from-settings" {
		t.Fatalf("应走 settings，实际 %v", got)
	}

	// 都无时用内置
	got = PlanAllowlist("opencode-go", nil, nil)
	if len(got) == 0 {
		t.Fatal("应回落到内置默认")
	}
}

// 空切片与 nil 语义不同：空切片表示「一个都不许」。
func TestPlanAllowlistEmptyVsNil(t *testing.T) {
	preset := map[string]any{"model_allowlist": ""}
	got := PlanAllowlist("opencode-go", preset, nil)
	if got == nil {
		t.Fatal("空配置应返回空切片而不是 nil")
	}
	if len(got) != 0 {
		t.Fatalf("应返回空切片，实际 %v", got)
	}
}

func TestProviderSupportsModel(t *testing.T) {
	// 内置套餐允许 glm
	if !ProviderSupportsModel("opencode-go", nil, "glm-4", nil) {
		t.Fatal("glm-4 应在内置 allowlist 里")
	}
	// 不在 allowlist 里的拒绝
	if ProviderSupportsModel("opencode-go", nil, "claude-3-opus", nil) {
		t.Fatal("claude 不在 opencode-go 的 allowlist 里")
	}
	// 空模型名放行（由上层选默认）
	if !ProviderSupportsModel("opencode-go", nil, "", nil) {
		t.Fatal("空模型名应放行")
	}
	// deny 优先于 allow
	preset := map[string]any{"model_deny_prefixes": "glm"}
	if ProviderSupportsModel("opencode-go", preset, "glm-4", nil) {
		t.Fatal("deny 前缀应覆盖 allow")
	}
	// 未知 provider 不限制
	if !ProviderSupportsModel("unknown", nil, "anything", nil) {
		t.Fatal("未知 provider 应放行")
	}
}

func TestIncompatibleMessageActionable(t *testing.T) {
	msg := IncompatibleMessage("claude-3-opus", "opencode-go", []string{"openai"}, []string{"openai"}, nil, nil)

	// 必须说明是哪个模型、哪个 provider 不支持
	if !contains(msg, "claude-3-opus") || !contains(msg, "opencode-go") {
		t.Fatalf("消息应含模型与 provider：%s", msg)
	}
	// 必须指出需要 anthropic
	if !contains(msg, "anthropic") {
		t.Fatalf("消息应指出需要 anthropic：%s", msg)
	}
	// 未配置时要给可执行处置
	if !contains(msg, "管理后台") {
		t.Fatalf("消息应给出处置步骤：%s", msg)
	}
}

func TestIncompatibleMessageNoProvider(t *testing.T) {
	msg := IncompatibleMessage("weird-model", "opencode-go", nil, nil, nil, nil)
	if !contains(msg, "没有") {
		t.Fatalf("无可用 provider 时应明确说明：%s", msg)
	}
}

// ---------- circuit_breaker ----------

func TestCircuitBreakerTripsAfterThreshold(t *testing.T) {
	cb := NewCircuitBreaker("p", "chat", nil)
	if !cb.Allow() {
		t.Fatal("初始应放行")
	}
	for i := 0; i < 5; i++ {
		cb.RecordFailure()
	}
	if cb.State() != CircuitOpen {
		t.Fatalf("5 次失败后应 OPEN，实际 %s", cb.State())
	}
	if cb.Allow() {
		t.Fatal("OPEN 时应拒绝")
	}
}

func TestCircuitBreakerHalfOpenProbe(t *testing.T) {
	cb := NewCircuitBreaker("p", "chat", nil)
	cb.RecoveryTimeout = 10 * time.Millisecond
	for i := 0; i < 5; i++ {
		cb.RecordFailure()
	}
	if cb.State() != CircuitOpen {
		t.Fatal("应先进入 OPEN")
	}

	time.Sleep(15 * time.Millisecond)
	if !cb.Allow() {
		t.Fatal("恢复期过后应放行探针")
	}
	if cb.State() != CircuitHalfOpen {
		t.Fatalf("应转为 HALF_OPEN，实际 %s", cb.State())
	}
	// 同一个探针还在飞：第二个请求应被拒
	if cb.Allow() {
		t.Fatal("探针在飞时不该再放行")
	}

	cb.RecordSuccess()
	if cb.State() != CircuitClosed {
		t.Fatalf("探针成功后应 CLOSED，实际 %s", cb.State())
	}
	if !cb.Allow() {
		t.Fatal("恢复后应放行")
	}
}

// 探针挂死不回报时必须能重发：否则熔断器永远卡在 HALF_OPEN。
func TestCircuitBreakerStalledProbeReissued(t *testing.T) {
	cb := NewCircuitBreaker("p", "chat", nil)
	cb.RecoveryTimeout = 10 * time.Millisecond
	for i := 0; i < 5; i++ {
		cb.RecordFailure()
	}
	time.Sleep(15 * time.Millisecond)
	if !cb.Allow() {
		t.Fatal("首次探针应放行")
	}
	// 不回报，等超过恢复期
	time.Sleep(15 * time.Millisecond)
	if !cb.Allow() {
		t.Fatal("探针超时后应重发")
	}
}

func TestCircuitBreakerRecordFailureResetsProbe(t *testing.T) {
	cb := NewCircuitBreaker("p", "chat", nil)
	cb.RecoveryTimeout = 10 * time.Millisecond
	for i := 0; i < 5; i++ {
		cb.RecordFailure()
	}
	time.Sleep(15 * time.Millisecond)
	_ = cb.Allow() // 探针放行

	cb.RecordFailure() // 探针失败
	if cb.State() != CircuitOpen {
		t.Fatalf("探针失败后应回到 OPEN，实际 %s", cb.State())
	}
}

func TestCircuitBreakerReset(t *testing.T) {
	cb := NewCircuitBreaker("p", "chat", nil)
	for i := 0; i < 5; i++ {
		cb.RecordFailure()
	}
	cb.Reset()
	if cb.State() != CircuitClosed {
		t.Fatalf("Reset 后应 CLOSED，实际 %s", cb.State())
	}
	if cb.FailureCount() != 0 {
		t.Fatalf("Reset 后计数应清零，实际 %d", cb.FailureCount())
	}
}

func TestCircuitBreakerOnChangeHook(t *testing.T) {
	changes := make(chan CircuitState, 8)
	cb := NewCircuitBreaker("p", "chat", func(provider, kind string, state CircuitState) {
		changes <- state
	})
	for i := 0; i < 5; i++ {
		cb.RecordFailure()
	}
	// 构造时会异步发一次 closed，跳过它等 open。
	deadline := time.After(time.Second)
	for {
		select {
		case state := <-changes:
			if state == CircuitOpen {
				return // 通过
			}
		case <-deadline:
			t.Fatal("状态变化应触发钩子并收到 OPEN")
		}
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (haystack == needle ||
		len(needle) == 0 ||
		func() bool {
			for i := 0; i+len(needle) <= len(haystack); i++ {
				if haystack[i:i+len(needle)] == needle {
					return true
				}
			}
			return false
		}())
}
