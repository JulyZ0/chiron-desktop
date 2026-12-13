package llm

import (
	"context"
	"errors"
	"strings"
	"testing"

	ctxcondense "github.com/JulyZ0/chiron-desktop/internal/context"
)

// historyMessages 造一段足够长的历史。
func historyMessages(count int) []map[string]any {
	messages := make([]map[string]any, 0, count)
	for i := 0; i < count; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages = append(messages, map[string]any{
			"role":    role,
			"content": strings.Repeat("内容"+string(rune('a'+i%26)), 10),
		})
	}
	return messages
}

func TestContextCompactorSkipsShortHistory(t *testing.T) {
	compactor := ContextCompactor(nil, ContextCompactorOptions{})
	result := compactor.Compact(context.Background(), historyMessages(2))
	if result.Changed {
		t.Fatalf("历史太短不该压缩：%+v", result)
	}
}

func TestContextCompactorExtractive(t *testing.T) {
	// 没有摘要函数 → 抽取式压缩仍然要生效（否则历史会无限膨胀）。
	compactor := ContextCompactor(nil, ContextCompactorOptions{KeepTail: 2, MaxTokens: 1})
	original := historyMessages(10)
	result := compactor.Compact(context.Background(), original)
	if !result.Changed {
		t.Fatalf("应当压缩：%+v", result)
	}
	if len(result.Messages) >= len(original) {
		t.Fatalf("压缩后应当更短：%d → %d", len(original), len(result.Messages))
	}
	// 第一条应当是摘要（system 角色）。
	if role := result.Messages[0]["role"]; role != "system" {
		t.Fatalf("摘要应当是 system 角色：%v", role)
	}
	content, _ := result.Messages[0]["content"].(string)
	if !strings.Contains(content, "摘要") {
		t.Fatalf("第一条应当是摘要：%q", content)
	}
	// 尾部原文保留（最后一条仍是原文）。
	last := result.Messages[len(result.Messages)-1]
	if last["content"] != original[len(original)-1]["content"] {
		t.Fatalf("尾部最后一条应当是原文：%+v", last)
	}
	if result.Detail == "" {
		t.Fatal("应当有描述")
	}
}

func TestContextCompactorUsesSummarizer(t *testing.T) {
	called := 0
	summarize := func(systemPrompt, userPrompt string) (string, ctxcondense.CondenseUsage, error) {
		called++
		return "- 用户要迁移\n- 已完成第一步", ctxcondense.CondenseUsage{PromptTokens: 10, CompletionTokens: 20}, nil
	}
	compactor := ContextCompactor(summarize, ContextCompactorOptions{KeepTail: 2, MaxTokens: 1})
	result := compactor.Compact(context.Background(), historyMessages(8))
	if called != 1 {
		t.Fatalf("摘要函数应当被调用一次：%d", called)
	}
	if !result.Changed {
		t.Fatal("应当压缩")
	}
	content, _ := result.Messages[0]["content"].(string)
	if !strings.Contains(content, "已完成第一步") {
		t.Fatalf("摘要内容没进去：%q", content)
	}
	if strings.Contains(result.Detail, "degraded") {
		t.Fatalf("摘要成功时不该标记降级：%s", result.Detail)
	}
}

func TestContextCompactorDegradesOnSummarizerError(t *testing.T) {
	summarize := func(systemPrompt, userPrompt string) (string, ctxcondense.CondenseUsage, error) {
		return "", ctxcondense.CondenseUsage{}, errors.New("provider down")
	}
	compactor := ContextCompactor(summarize, ContextCompactorOptions{KeepTail: 2, MaxTokens: 1})
	result := compactor.Compact(context.Background(), historyMessages(8))
	// 摘要失败 → 退化到抽取式，**不能**让压缩整体失败。
	if !result.Changed {
		t.Fatal("摘要失败时仍应压缩（抽取式）")
	}
	if !strings.Contains(result.Detail, "degraded") {
		t.Fatalf("应当标记退化：%s", result.Detail)
	}
}

func TestContextCompactorRespectsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	compactor := ContextCompactor(nil, ContextCompactorOptions{MaxTokens: 1})
	if result := compactor.Compact(ctx, historyMessages(10)); result.Changed {
		t.Fatal("已取消时不该再压缩（压缩可能调模型）")
	}
}

func TestMessageContentShapes(t *testing.T) {
	if got := messageContent(map[string]any{"content": "  hi  "}); got != "hi" {
		t.Fatalf("字符串应当 trim：%q", got)
	}
	parts := map[string]any{"content": []any{
		"第一段",
		map[string]any{"text": "第二段"},
	}}
	if got := messageContent(parts); !strings.Contains(got, "第一段") || !strings.Contains(got, "第二段") {
		t.Fatalf("数组内容应当拼接：%q", got)
	}
	if got := messageContent(map[string]any{}); got != "" {
		t.Fatalf("无内容应当空串：%q", got)
	}
}

// ---------- 消息单元 / 工具调用链 ----------

func toolChainHistory() []map[string]any {
	return []map[string]any{
		{"role": "system", "content": "行为规则"},
		{"role": "user", "content": "第一问"},
		{"role": "user", "content": "第二问"},
		{"role": "user", "content": "第三问"},
		{"role": "assistant", "content": "", "tool_calls": []any{
			map[string]any{
				"id":   "call_1",
				"type": "function",
				"function": map[string]any{
					"name":      "read_file",
					"arguments": `{"path":"a.go"}`,
				},
			},
		}},
		{"role": "tool", "tool_call_id": "call_1", "content": "package a"},
		{"role": "assistant", "content": "读完了"},
		{"role": "user", "content": "继续"},
	}
}

func TestContextCompactorPreservesToolCallChain(t *testing.T) {
	compactor := ContextCompactor(nil, ContextCompactorOptions{KeepTail: 4, MaxTokens: 1})
	result := compactor.Compact(context.Background(), toolChainHistory())
	if !result.Changed {
		t.Fatal("应当压缩")
	}

	// system 前缀原样保留在首位。
	if result.Messages[0]["role"] != "system" || result.Messages[0]["content"] != "行为规则" {
		t.Fatalf("system 前缀必须保留：%+v", result.Messages[0])
	}

	var callIndex = -1
	for i, message := range result.Messages {
		if _, ok := message["tool_calls"]; ok {
			callIndex = i
		}
	}
	if callIndex < 0 {
		t.Fatal("尾部工具调用链应当保留 assistant.tool_calls")
	}
	if callIndex+1 >= len(result.Messages) {
		t.Fatal("tool_calls 后面必须紧跟 tool 结果")
	}
	tool := result.Messages[callIndex+1]
	if tool["role"] != "tool" || tool["tool_call_id"] != "call_1" {
		t.Fatalf("tool 结果必须保留 tool_call_id：%+v", tool)
	}
	// 压缩后不允许出现孤立 tool 消息。
	for i, message := range result.Messages {
		if message["role"] == "tool" && (i == 0 || result.Messages[i-1]["role"] != "assistant") {
			t.Fatalf("tool 消息前必须是 assistant：%+v", result.Messages)
		}
	}
}

func TestContextCompactorDropsOrphanToolMessages(t *testing.T) {
	history := []map[string]any{
		{"role": "user", "content": "a"},
		{"role": "user", "content": "b"},
		{"role": "user", "content": "c"},
		{"role": "user", "content": "d"},
		{"role": "tool", "tool_call_id": "missing", "content": "孤儿结果"},
		{"role": "user", "content": "e"},
	}
	compactor := ContextCompactor(nil, ContextCompactorOptions{KeepTail: 1, MaxTokens: 1})
	result := compactor.Compact(context.Background(), history)
	if !result.Changed {
		t.Fatal("应当压缩")
	}
	for _, message := range result.Messages {
		if message["role"] == "tool" {
			t.Fatalf("孤立 tool 消息必须被丢弃：%+v", result.Messages)
		}
	}
	if !strings.Contains(result.Detail, "dropped_orphan_tool=1") {
		t.Fatalf("丢弃数量应当进描述：%s", result.Detail)
	}
}

func TestContextCompactorTokenTrigger(t *testing.T) {
	// 默认 KeepTail=4 会保留 4 条，头至少要有 3 条才值得压缩，
	// 所以用 10 条历史（这也是真实触发压缩的典型长度）。
	history := historyMessages(10)
	// 阈值远大于历史 → 不压。
	loose := ContextCompactor(nil, ContextCompactorOptions{MaxTokens: 1_000_000})
	if result := loose.Compact(context.Background(), history); result.Changed {
		t.Fatalf("token 未超限时不该压缩：%s", result.Detail)
	}
	// 阈值很小 → 压。
	tight := ContextCompactor(nil, ContextCompactorOptions{MaxTokens: 1})
	if result := tight.Compact(context.Background(), history); !result.Changed {
		t.Fatal("token 超限时应当压缩")
	}
}

func TestEstimateHistoryTokens(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 400)},
		{"role": "assistant", "content": strings.Repeat("中", 100)},
	}
	got := EstimateHistoryTokens(messages)
	// 400 ASCII ≈ 100 tokens + 100 汉字 ≈ 100 tokens + 两条开销。
	if got < 200 || got > 260 {
		t.Fatalf("估算量级不对：%d", got)
	}
}
