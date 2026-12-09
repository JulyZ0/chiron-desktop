package providers

import (
	"context"
	"strings"
	"testing"
)

func TestResolveContractLongestPrefix(t *testing.T) {
	cases := []struct {
		provider, model, wantStyle string
	}{
		{"openai", "", StyleTopLevel},
		{"", "o1-preview", StyleTopLevel},
		{"", "gpt-5-turbo", StyleTopLevel},
		// 更长的前缀应胜出
		{"openai-responses", "", StyleNested},
		{"responses", "", StyleNested},
		{"anthropic", "", StyleNested},
		{"", "claude-3-opus", StyleNested},
		{"deepseek", "", StyleNone},
		{"", "deepseek-chat", StyleNone},
		// 无匹配
		{"google", "", ""},
		{"", "", ""},
		{"unknown", "unknown-model", ""},
	}
	for _, c := range cases {
		contract := ResolveContract(c.provider, c.model)
		got := ""
		if contract != nil {
			got = contract.Style
		}
		if got != c.wantStyle {
			t.Errorf("ResolveContract(%q,%q) = %q，期望 %q", c.provider, c.model, got, c.wantStyle)
		}
	}
}

func TestResolveReasoningParamsTopLevel(t *testing.T) {
	got := ResolveReasoningParams("high", "openai", "gpt-4o")
	if got == nil {
		t.Fatal("应生成参数")
	}
	if got["reasoning_effort"] != "high" {
		t.Fatalf("顶层字段不对：%v", got)
	}
}

func TestResolveReasoningParamsNested(t *testing.T) {
	// OpenAI Responses：reasoning.effort
	got := ResolveReasoningParams("low", "responses", "")
	nested, ok := got["reasoning"].(map[string]any)
	if !ok {
		t.Fatalf("应为嵌套对象：%v", got)
	}
	if nested["effort"] != "low" {
		t.Fatalf("嵌套字段不对：%v", nested)
	}

	// Anthropic：thinking.type
	got = ResolveReasoningParams("medium", "anthropic", "")
	thinking, ok := got["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("应为嵌套对象：%v", got)
	}
	if thinking["type"] != "enabled" {
		t.Fatalf("Anthropic 应映射为 enabled：%v", thinking)
	}
}

// DeepSeek 没有档位参数：发任何字段都可能被拒。
func TestResolveReasoningParamsNone(t *testing.T) {
	if got := ResolveReasoningParams("high", "deepseek", "deepseek-chat"); got != nil {
		t.Fatalf("DeepSeek 不该生成参数，实际 %v", got)
	}
}

// Anthropic 只认 low/medium/high；minimal 没有对应值，静默不发。
func TestResolveReasoningParamsAnthropicRejectsMinimal(t *testing.T) {
	if got := ResolveReasoningParams("minimal", "anthropic", ""); got != nil {
		t.Fatalf("Anthropic 不支持 minimal，应返回 nil，实际 %v", got)
	}
	// 但 low 可以
	if got := ResolveReasoningParams("low", "anthropic", ""); got == nil {
		t.Fatal("Anthropic 应支持 low")
	}
}

func TestResolveReasoningParamsOffMeansNoParams(t *testing.T) {
	for _, raw := range []any{"off", "disabled", "none", "", nil} {
		if got := ResolveReasoningParams(raw, "openai", "gpt-4o"); got != nil {
			t.Errorf("%v 应返回 nil，实际 %v", raw, got)
		}
	}
}

func TestResolveReasoningParamsUnknownProvider(t *testing.T) {
	if got := ResolveReasoningParams("high", "unknown", "unknown"); got != nil {
		t.Fatalf("无契约时不该生成参数，实际 %v", got)
	}
}

func TestDescribeReasoningContracts(t *testing.T) {
	contracts := DescribeReasoningContracts()
	if len(contracts) != 4 {
		t.Fatalf("应有 4 份契约，实际 %d", len(contracts))
	}
	for _, contract := range contracts {
		if len(contract.Prefixes) == 0 {
			t.Errorf("应至少有 1 个前缀：%+v", contract)
		}
		if contract.Style != StyleNone && contract.Field == "" {
			t.Errorf("非 none 风格应有 field：%+v", contract)
		}
		// none 风格不该暴露 field
		if contract.Style == StyleNone && contract.Field != "" {
			t.Errorf("none 风格不该有 field：%+v", contract)
		}
		if contract.Notes == "" {
			t.Errorf("每份契约都应有说明：%+v", contract)
		}
	}
	// 返回的是副本，改它不该影响内部
	contracts[0].Prefixes[0] = "MUTATED"
	if reasoningContracts[0].Prefixes[0] == "MUTATED" {
		t.Fatal("应返回副本")
	}
}

// ---------- session ----------

func TestProcessSessionFormat(t *testing.T) {
	if !strings.HasPrefix(processSession, "chiron-") {
		t.Fatalf("进程会话应有 chiron- 前缀：%q", processSession)
	}
	if len(processSession) != len("chiron-")+12 {
		t.Fatalf("进程会话应为 12 位 hex：%q", processSession)
	}
}

func TestWithLLMSessionID(t *testing.T) {
	ctx := context.Background()
	if got := LLMSessionID(ctx); got != "" {
		t.Fatalf("初始应为空，实际 %q", got)
	}

	ctx = WithLLMSessionID(ctx, "sess-1")
	if got := LLMSessionID(ctx); got != "sess-1" {
		t.Fatalf("应读到会话 ID，实际 %q", got)
	}
}

func TestOpencodeSessionIDPrecedence(t *testing.T) {
	ctx := context.Background()

	// 显式会话最高
	withSession := WithLLMSessionID(ctx, "explicit")
	if got := OpencodeSessionID(withSession, "trace-1"); got != "explicit" {
		t.Fatalf("显式应最高，实际 %q", got)
	}

	// 其次追踪 ID
	if got := OpencodeSessionID(ctx, "trace-1"); got != "trace-1" {
		t.Fatalf("应使用追踪 ID，实际 %q", got)
	}

	// 都没有时用进程会话
	if got := OpencodeSessionID(ctx, ""); got != processSession {
		t.Fatalf("应回落到进程会话，实际 %q", got)
	}
	// 空白追踪 ID 也回落
	if got := OpencodeSessionID(ctx, "   "); got != processSession {
		t.Fatalf("空白追踪 ID 应回落，实际 %q", got)
	}
}

func TestStableKey(t *testing.T) {
	key := StableKey("some-value")
	if len(key) != 16 {
		t.Fatalf("应为 16 字符，实际 %d", len(key))
	}
	if key != StableKey("some-value") {
		t.Fatal("同输入应同键")
	}
	if key == StableKey("other-value") {
		t.Fatal("不同输入应不同键")
	}
}

func TestLLMEffort(t *testing.T) {
	ctx := context.Background()
	if got := LLMEffort(ctx); got != "" {
		t.Fatalf("初始应为空，实际 %q", got)
	}
	ctx = WithLLMEffort(ctx, "high")
	if got := LLMEffort(ctx); got != "high" {
		t.Fatalf("应读到档位，实际 %q", got)
	}
}

// 嵌套作用域不该覆盖外层标识，否则内层调用会打断外层的聚合关系。
func TestSessionScopeDoesNotOverride(t *testing.T) {
	ctx := WithLLMSessionID(context.Background(), "outer")
	scoped, _ := SessionScope(ctx, "inner", "key", "trace")
	if got := LLMSessionID(scoped); got != "outer" {
		t.Fatalf("不该覆盖外层，实际 %q", got)
	}
}

func TestSessionScopeBuilds(t *testing.T) {
	ctx := context.Background()

	// 无 key 无 trace
	scoped, _ := SessionScope(ctx, "scope", "", "")
	value := LLMSessionID(scoped)
	if !strings.HasPrefix(value, "scope:") {
		t.Fatalf("应含 scope，实际 %q", value)
	}
	if !strings.Contains(value, processSession) {
		t.Fatalf("无 trace 时应带进程会话，实际 %q", value)
	}

	// 有 key 有 trace
	scoped, _ = SessionScope(ctx, "scope", "k1", "trace-9")
	value = LLMSessionID(scoped)
	if !strings.HasPrefix(value, "scope:k1:") {
		t.Fatalf("应含 scope:key，实际 %q", value)
	}
	if !strings.HasSuffix(value, "trace-9") {
		t.Fatalf("应含 trace，实际 %q", value)
	}
}

func TestSessionScopeTruncates(t *testing.T) {
	ctx := context.Background()
	long := strings.Repeat("x", 300)
	scoped, _ := SessionScope(ctx, long, long, long)
	if got := len(LLMSessionID(scoped)); got != 128 {
		t.Fatalf("应截断到 128，实际 %d", got)
	}
}
